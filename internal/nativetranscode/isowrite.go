package nativetranscode

import (
	"image"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func words(v ...uint32) []byte {
	b := make([]byte, len(v)*4)
	for i, n := range v {
		be.PutUint32(b[4*i:], n)
	}
	return b
}

func atom(tag string, parts ...[]byte) []byte {
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 8, n)
	be.PutUint32(b, uint32(n))
	copy(b[4:], tag)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

var identity = words(65536, 0, 0, 0, 65536, 0, 0, 0, 1<<30)
var localData = atom("dref", words(0, 1), atom("url ", words(1)))

func videoEntry(format media.Format, w, h int, level byte) []byte {
	e := make([]byte, 78)
	be.PutUint16(e[6:], 1)
	be.PutUint16(e[24:], uint16(w))
	be.PutUint16(e[26:], uint16(h))
	be.PutUint32(e[28:], 72<<16)
	be.PutUint32(e[32:], 72<<16)
	be.PutUint16(e[40:], 1)
	be.PutUint16(e[74:], 24)
	be.PutUint16(e[76:], 0xffff)
	if format == media.MOV {
		return atom("jpeg", e)
	}
	return atom("avc1", e, atom("avcC", avcConfig(w, h, level)))
}

func (c *clip) audioEntry(format media.Format) []byte {
	e := make([]byte, 28)
	be.PutUint16(e[6:], 1)
	be.PutUint16(e[16:], uint16(c.Channels))
	be.PutUint16(e[18:], 16)
	be.PutUint16(e[24:], uint16(c.Rate))
	if format == media.MOV {
		return atom("sowt", e)
	}
	return atom("ipcm", e, atom("pcmC", words(0), []byte{1, 16}))
}

// One contiguous chunk per track, with a sample for each video frame or PCM
// sample frame. Media timescales preserve the original integer durations.
func track(format media.Format, id, scale, duration, movieTicks, offset, count, fixed uint32, w, h int, entry, timing, sizes []byte) []byte {
	handler := make([]byte, 25)
	var dataHandler []byte
	if format == media.MOV {
		copy(handler[4:], "mhlr")
		dataHandler = atom("hdlr", words(0), []byte("dhlrurl "), make([]byte, 13))
	}
	var header []byte
	var volume uint32
	if w == 0 {
		copy(handler[8:], "soun")
		header = atom("smhd", words(0, 0))
		volume = 1 << 24
	} else {
		copy(handler[8:], "vide")
		header = atom("vmhd", words(1, 0, 0))
	}
	tkhd := atom("tkhd", words(3, 0, 0, id, 0, movieTicks, 0, 0, 0, volume), identity, words(uint32(w)<<16, uint32(h)<<16))
	mdhd := atom("mdhd", words(0, 0, 0, scale, duration, 0x55c40000))
	stbl := atom("stbl",
		atom("stsd", words(0, 1), entry),
		atom("stts", words(0, uint32(len(timing)/8)), timing),
		atom("stsc", words(0, 1, 1, count, 1)),
		atom("stsz", words(0, fixed, count), sizes),
		atom("stco", words(0, 1, offset)))
	minf := atom("minf", header, dataHandler, atom("dinf", localData), stbl)
	return atom("trak", tkhd, atom("mdia", mdhd, atom("hdlr", handler), minf))
}

func movieTime(n, scale, movieScale uint32) uint32 {
	return uint32((uint64(n)*uint64(movieScale) + uint64(scale) - 1) / uint64(scale))
}

func (c *clip) writeISO(out *outputFile, w, h int, format media.Format) error {
	ftyp := atom("ftyp", []byte("isom"), words(512), []byte("isomiso2avc1mp41"))
	if format == media.MOV {
		ftyp = atom("ftyp", []byte("qt  "), words(512), []byte("qt  "))
	}
	if _, err := out.Write(ftyp); err != nil {
		return err
	}
	if _, err := out.Write(atom("mdat")); err != nil {
		return err
	}
	start := uint32(out.pos)
	var timing, sizes []byte
	var level byte
	err := c.frames(w, h, func(img *image.RGBA, ticks uint32) error {
		var data []byte
		var err error
		if format == media.MOV {
			data, err = motionJPEG(img)
		} else {
			data, err = encodeAVC(img, len(sizes)/4)
			if err == nil {
				var required byte
				required, err = levelFor(w, h, len(data), c.scale, ticks)
				level = max(level, required)
			}
		}
		if err != nil {
			return err
		}
		if _, err = out.Write(data); err != nil {
			return err
		}
		sizes = be.AppendUint32(sizes, uint32(len(data)))
		if len(timing) > 0 && be.Uint32(timing[len(timing)-4:]) == ticks {
			p := timing[len(timing)-8:]
			be.PutUint32(p, be.Uint32(p)+1)
		} else {
			timing = append(timing, words(1, ticks)...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	movieScale := c.scale
	if c.Rate != 0 {
		movieScale = 10000
	}
	duration := movieTime(c.duration, c.scale, movieScale)
	video := track(format, 1, c.scale, c.duration, duration, start, uint32(c.Frames), 0, w, h,
		videoEntry(format, w, h, level), timing, sizes)
	next := uint32(2)
	var audio []byte
	if c.Rate != 0 {
		count := uint32(c.audioBytes) / uint32(2*c.Channels)
		length := movieTime(count, uint32(c.Rate), movieScale)
		audio = track(format, 2, uint32(c.Rate), count, length, uint32(out.pos), count, uint32(2*c.Channels),
			0, 0, c.audioEntry(format), words(count, 1), nil)
		if err := c.writePCM(out); err != nil {
			return err
		}
		duration = max(duration, length)
		next++
	}
	if _, err := out.WriteAt(words(uint32(out.pos)-start+8), int64(len(ftyp))); err != nil {
		return err
	}
	mvhd := atom("mvhd", words(0, 0, 0, movieScale, duration, 65536, 1<<24, 0, 0), identity, make([]byte, 24), words(next))
	_, err = out.Write(atom("moov", mvhd, video, audio))
	return err
}
