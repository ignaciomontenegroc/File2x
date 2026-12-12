package nativetranscode

import (
	"bytes"
	"errors"
	"image"
	"math"
)

// AVI uses a fixed frame period. Use a common tick and repeat frames when
// necessary, bounding the expanded timeline before writing anything.
func (c *clip) aviTiming(w, h int) (uint32, int, error) {
	var step uint32
	for _, s := range c.video {
		for a := s.ticks; a != 0; {
			step, a = a, step%a
		}
	}
	count := int(c.duration / step)
	if !validDimensions(w, h, count) || uint64(step)*1000000 < uint64(c.scale) ||
		uint64(step)*1000000 > math.MaxUint32*uint64(c.scale) {
		return 0, 0, errors.New("frame timing exceeds AVI limits")
	}
	return step, count, nil
}

func little(v ...uint32) []byte {
	b := make([]byte, 4*len(v))
	for i, n := range v {
		le.PutUint32(b[4*i:], n)
	}
	return b
}

func riff(tag string, pieces ...[]byte) []byte {
	b := append([]byte(tag), 0, 0, 0, 0)
	for _, p := range pieces {
		b = append(b, p...)
	}
	le.PutUint32(b[4:], uint32(len(b)-8))
	return b
}

func (c *clip) aviHeader(w, h, n int, step uint32, largest, body, total uint32) []byte {
	micros := uint32((1000000*uint64(step) + uint64(c.scale)/2) / uint64(c.scale))
	streams := uint32(1)
	var audio []byte
	if c.Rate != 0 {
		streams++
		align := uint32(2 * c.Channels)
		length := uint32(c.audioBytes) / align
		sh := riff("strh", []byte("auds"), little(1, 0, 0, 0, 1, uint32(c.Rate), 0, length, uint32(c.audioBytes), math.MaxUint32, align, 0, 0))
		sf := riff("strf", little(1|uint32(c.Channels)<<16, uint32(c.Rate), uint32(c.Rate)*align, align|16<<16))
		audio = riff("LIST", []byte("strl"), sh, sf)
	}
	main := riff("avih", little(micros, 0, 0, 0x10, uint32(n), 0, streams, largest, uint32(w), uint32(h), 0, 0, 0, 0))
	sh := riff("strh", []byte("vidsMJPG"), little(0, 0, 0, step, c.scale, 0, uint32(n), largest, math.MaxUint32, 0, 0, uint32(w|h<<16)))
	sf := riff("strf", little(40, uint32(w), uint32(h), 1|24<<16), []byte("MJPG"), little(uint32(w*h*3), 0, 0, 0, 0))
	headers := riff("LIST", []byte("hdrl"), main, riff("LIST", []byte("strl"), sh, sf), audio)
	b := riff("RIFF", []byte("AVI "), headers, []byte("LIST"), little(body+4), []byte("movi"))
	le.PutUint32(b[4:], total-8)
	return b
}

func (c *clip) writeAVI(out *outputFile, w, h int) error {
	step, n, err := c.aviTiming(w, h)
	if err != nil {
		return err
	}
	header := c.aviHeader(w, h, n, step, 0, 0, 8)
	if _, err = out.Write(header); err != nil {
		return err
	}
	start := out.pos
	var largest uint32
	index := make([]byte, 0, 16*(n+1))
	packet := func(id string, size uint32) error {
		index = append(index, id...)
		index = append(index, little(0x10, uint32(out.pos-start)+4, size)...)
		_, err := out.Write(append([]byte(id), little(size)...))
		return err
	}
	err = c.frames(w, h, func(img *image.RGBA, ticks uint32) error {
		data, err := motionJPEG(img)
		if err != nil {
			return err
		}
		size := uint32(len(data))
		if size%2 == 1 {
			data = append(data, 0)
		}
		largest = max(largest, size)
		for range ticks / step {
			if err = packet("00dc", size); err != nil {
				return err
			}
			if _, err = out.Write(data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if c.Rate != 0 {
		if err = packet("01wb", uint32(c.audioBytes)); err != nil {
			return err
		}
		if err = c.writePCM(out); err != nil {
			return err
		}
	}
	body := uint32(out.pos - start)
	if _, err = out.Write(riff("idx1", index)); err != nil {
		return err
	}
	_, err = out.WriteAt(c.aviHeader(w, h, n, step, largest, body, uint32(out.pos)), 0)
	return err
}

// RIFF chunk lengths exclude alignment padding. Permit only one RIFF segment
// and use physical packet order (no "must use index" files).
func (c *clip) walkRIFF(start, end int64, visit func(string, sample) error) error {
	for count := 0; start < end; count++ {
		if end-start < 8 || count >= 200000 {
			return errInvalid
		}
		b, err := c.read(start, 8)
		if err != nil {
			return err
		}
		id := string(b[:4])
		n := int64(le.Uint32(b[4:]))
		pos := start + 8
		start = pos + n + n%2
		if start > end {
			return errInvalid
		}
		if id == "LIST" {
			if n < 4 {
				return errInvalid
			}
			name, err := c.read(pos, 4)
			if err != nil {
				return err
			}
			id = "LIST" + string(name)
			pos += 4
			n -= 4
		}
		if err := visit(id, sample{offset: pos, size: int(n)}); err != nil {
			return err
		}
	}
	return nil
}

func (c *clip) readAVI() error {
	b, err := c.read(0, 12)
	if err != nil {
		return err
	}
	if string(b[:4]) != "RIFF" || string(b[8:]) != "AVI " || int64(le.Uint32(b[4:])) != c.size-8 {
		return errInvalid
	}
	var hd, movi sample
	err = c.walkRIFF(12, c.size, func(tag string, s sample) error {
		switch tag {
		case "LISThdrl":
			if hd.offset != 0 {
				return errInvalid
			}
			hd = s
		case "LISTmovi":
			if movi.offset != 0 {
				return errInvalid
			}
			movi = s
		case "LISTINFO", "idx1", "JUNK", "PAD ":
		default:
			return errInvalid
		}
		return nil
	})
	if err != nil {
		return err
	}
	if hd.size < 56 || hd.size > maxMetadata || movi.size == 0 {
		return errInvalid
	}
	var main []byte
	var streams int
	var videoID, audioID string
	var period, length, audioLength uint32
	err = c.walkRIFF(hd.offset, hd.offset+int64(hd.size), func(tag string, s sample) error {
		switch tag {
		case "avih":
			if main != nil || s.size != 56 {
				return errInvalid
			}
			main, err = c.read(s.offset, s.size)
			return err
		case "LISTstrl":
			if streams >= 2 {
				return errors.New("additional AVI tracks are unsupported")
			}
			id := []string{"00", "01"}[streams]
			streams++
			sh, sf, err := c.aviStream(s)
			if err != nil {
				return err
			}
			scale, rate, n := le.Uint32(sh[20:]), le.Uint32(sh[24:]), le.Uint32(sh[32:])
			if le.Uint32(sh[8:]) != 0 || le.Uint32(sh[16:]) != 0 || le.Uint32(sh[28:]) != 0 ||
				scale == 0 || rate == 0 || n == 0 {
				return errInvalid
			}
			switch string(sh[:4]) {
			case "vids":
				if videoID != "" || len(sf) < 40 || !bytes.EqualFold(sh[4:8], []byte("MJPG")) ||
					!bytes.EqualFold(sf[16:20], []byte("MJPG")) || le.Uint16(sf[12:]) != 1 ||
					le.Uint32(sh[44:]) != 0 {
					return errors.New("AVI requires a single Motion JPEG video stream")
				}
				c.Codec = "mjpeg"
				c.Width, c.Height = int(le.Uint32(sf[4:])), int(le.Uint32(sf[8:]))
				c.scale, period, videoID, length = rate, scale, id, n
			case "auds":
				if audioID != "" || len(sf) < 16 || le.Uint16(sf) != 1 || le.Uint16(sf[14:]) != 16 {
					return errAudio
				}
				c.Channels, c.Rate = int(le.Uint16(sf[2:])), int(le.Uint32(sf[4:]))
				if c.Channels < 1 || c.Channels > 2 || c.Rate <= 0 || c.Rate > 65535 ||
					int(le.Uint16(sf[12:])) != 2*c.Channels || int(le.Uint32(sf[8:])) != 2*c.Channels*c.Rate ||
					uint64(c.Rate)*uint64(scale) != uint64(rate) || int(le.Uint32(sh[44:])) != 2*c.Channels {
					return errAudio
				}
				audioID, audioLength = id, n
			default:
				return errors.New("unsupported AVI track type")
			}
		case "JUNK", "LISTodml":
		default:
			return errInvalid
		}
		return nil
	})
	if err != nil {
		return err
	}
	if videoID == "" || len(main) != 56 || le.Uint32(main[12:])&0x20 != 0 || le.Uint32(main[16:]) != length ||
		le.Uint32(main[24:]) != uint32(streams) || int(le.Uint32(main[32:])) != c.Width || int(le.Uint32(main[36:])) != c.Height ||
		!validDimensions(c.Width, c.Height, int(length)) {
		return errInvalid
	}
	err = c.walkRIFF(movi.offset, movi.offset+int64(movi.size), func(tag string, s sample) error {
		switch {
		case tag == videoID+"dc" || tag == videoID+"db":
			if len(c.video) >= int(length) {
				return errInvalid
			}
			s.ticks = period
			c.video = append(c.video, s)
		case audioID != "" && tag == audioID+"wb":
			if s.size%(2*c.Channels) != 0 {
				return errAudio
			}
			c.audio = append(c.audio, s)
			c.audioBytes += int64(s.size)
		case tag == "JUNK", tag == "PAD ":
		default:
			return errors.New("unexpected AVI packet")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(c.video) != int(length) || c.audioBytes != int64(audioLength)*int64(2*c.Channels) {
		return errInvalid
	}
	return nil
}

func (c *clip) aviStream(s sample) ([]byte, []byte, error) {
	fields := map[string][]byte{}
	err := c.walkRIFF(s.offset, s.offset+int64(s.size), func(tag string, p sample) error {
		switch tag {
		case "strh", "strf":
			if fields[tag] != nil || p.size > 4096 {
				return errInvalid
			}
			b, err := c.read(p.offset, p.size)
			fields[tag] = b
			return err
		case "JUNK", "strn", "indx", "vprp":
			return nil
		default:
			return errInvalid
		}
	})
	if err == nil && (len(fields["strh"]) != 56 || len(fields["strf"]) == 0) {
		err = errInvalid
	}
	return fields["strh"], fields["strf"], err
}
