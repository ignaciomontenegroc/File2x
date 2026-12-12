package nativeaac

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

var errInvalid = errors.New("invalid or unsupported M4A container")

type boxes map[string][]byte

// Walk only known container levels. Duplicate boxes (including a second
// trak or mp4a sample entry) would make selection ambiguous.
func unpack(data []byte) (boxes, error) {
	b := boxes{}
	for i := 0; len(data) > 0; i++ {
		if i >= 256 || len(data) < 8 {
			return nil, errInvalid
		}
		n := int(be.Uint32(data))
		if n < 8 || n > len(data) {
			return nil, errInvalid
		}
		name := string(data[4:8])
		if name != "free" && name != "skip" {
			if _, ok := b[name]; ok {
				return nil, errInvalid
			}
			b[name] = data[8:n:n]
		}
		data = data[n:]
	}
	return b, nil
}

// Keep the movie metadata bounded independently of the input file size.
func (s source) movie() (moov []byte, start, end int64, err error) {
	var h [8]byte
	var pos int64
	for i := 0; pos < s.size; i++ {
		if err := s.ctx.Err(); err != nil {
			return nil, 0, 0, err
		}
		if i >= 4096 || s.size-pos < 8 {
			return nil, 0, 0, errInvalid
		}
		if _, err := s.in.ReadAt(h[:], pos); err != nil {
			return nil, 0, 0, err
		}
		name := string(h[4:])
		size, header := int64(be.Uint32(h[:])), int64(8)
		if size == 1 {
			if _, err := s.in.ReadAt(h[:], pos+8); err != nil {
				return nil, 0, 0, err
			}
			size, header = int64(be.Uint64(h[:])), 16
		} else if size == 0 {
			size = s.size - pos
		}
		if size < header || size > s.size-pos || i == 0 && name != "ftyp" {
			return nil, 0, 0, errInvalid
		}
		switch name {
		case "ftyp":
			if i != 0 || size-header < 8 || size-header > 4096 || size%4 != 0 {
				return nil, 0, 0, errInvalid
			}
			if _, err := s.in.ReadAt(h[:], pos+header); err != nil {
				return nil, 0, 0, err
			}
			switch string(h[:4]) {
			case "M4A ", "M4B ", "isom", "mp41", "mp42", "iso2":
			default:
				return nil, 0, 0, errInvalid
			}
		case "moov":
			if moov != nil || size-header > 16<<20 {
				return nil, 0, 0, errInvalid
			}
			moov = make([]byte, size-header)
			if _, err := s.in.ReadAt(moov, pos+header); err != nil {
				return nil, 0, 0, err
			}
		case "mdat":
			if start != 0 || size == header {
				return nil, 0, 0, errInvalid
			}
			start, end = pos+header, pos+size
		case "free", "skip", "wide":
		default:
			return nil, 0, 0, errInvalid
		}
		pos += size
	}
	if len(moov) == 0 || start == 0 {
		return nil, 0, 0, errInvalid
	}
	return moov, start, end, nil
}

func descriptor(b []byte, tag byte) (body, rest []byte) {
	if len(b) < 2 || b[0] != tag {
		return nil, nil
	}
	size := 0
	for i := 1; i <= 4 && i < len(b); i++ {
		size = size*128 + int(b[i]&127)
		if b[i] < 128 {
			if size > len(b)-i-1 {
				return nil, nil
			}
			return b[i+1 : i+1+size], b[i+1+size:]
		}
	}
	return nil, nil
}

func description(stsd []byte) (config, error) {
	if len(stsd) < 44 || be.Uint32(stsd) != 0 || be.Uint32(stsd[4:]) != 1 ||
		int(be.Uint32(stsd[8:])) != len(stsd)-8 || string(stsd[12:16]) != "mp4a" || be.Uint16(stsd[22:]) != 1 {
		return config{}, errors.New("expected one local mp4a sample description")
	}
	header := 44 + 16*int(be.Uint16(stsd[24:]))
	if header > 60 || header > len(stsd) {
		return config{}, errInvalid
	}
	ex, err := unpack(stsd[header:])
	if err != nil || ex["sinf"] != nil {
		return config{}, errInvalid
	}
	if wave := ex["wave"]; wave != nil {
		if ex["esds"] != nil {
			return config{}, errInvalid
		}
		ex, err = unpack(wave)
		if err != nil || string(ex["frma"]) != "mp4a" || ex["sinf"] != nil {
			return config{}, errInvalid
		}
	}
	esds := ex["esds"]
	if len(esds) < 4 || be.Uint32(esds) != 0 {
		return config{}, errInvalid
	}
	es, rest := descriptor(esds[4:], 3)
	if len(es) < 3 || len(rest) != 0 || es[2]&0xe0 != 0 {
		return config{}, errInvalid
	}
	dc, rest := descriptor(es[3:], 4)
	if len(dc) < 13 || dc[0] != 0x40 || dc[1]>>2 != 5 {
		return config{}, errInvalid
	}
	if len(rest) > 0 {
		sl, extra := descriptor(rest, 6)
		if len(sl) == 0 || len(extra) != 0 {
			return config{}, errInvalid
		}
	}
	asc, rest := descriptor(dc[13:], 5)
	// Common encoders append a sync extension explicitly disabling SBR.
	if len(asc) < 2 || len(rest) != 0 || asc[0]>>3 != 2 || asc[1]&7 != 0 ||
		!(len(asc) == 2 || bytes.Equal(asc[2:], []byte{0x56, 0xe5, 0}) || bytes.Equal(asc[2:], []byte{0, 0, 0})) {
		return config{}, errors.New("expected AAC-LC with 1024 samples per frame")
	}
	c := config{byte(be.Uint16(asc)>>7) & 15, asc[1] >> 3 & 15}
	if !c.valid() {
		return config{}, errInvalid
	}
	return c, nil
}

func timing(b []byte, minSize int) (uint32, uint64) {
	if len(b) >= minSize && b[0] == 0 {
		return be.Uint32(b[12:]), uint64(be.Uint32(b[16:]))
	}
	if len(b) >= minSize+12 && b[0] == 1 {
		return be.Uint32(b[20:]), be.Uint64(b[24:])
	}
	return 0, 0
}

func (s source) m4a() (Info, error) {
	moov, start, end, err := s.movie()
	if err != nil {
		return Info{}, err
	}
	movie, err := unpack(moov)
	scale, duration := timing(movie["mvhd"], 100)
	if err != nil || movie["mvex"] != nil || scale == 0 || duration == 0 {
		return Info{}, errInvalid
	}
	track, err := unpack(movie["trak"])
	tkhd := track["tkhd"]
	if err != nil || len(tkhd) < 84 || tkhd[0] > 1 || len(tkhd) < 84+12*int(tkhd[0]) || be.Uint32(tkhd[12+8*int(tkhd[0]):]) == 0 {
		return Info{}, errors.New("missing or invalid M4A track")
	}
	md, err := unpack(track["mdia"])
	if err != nil || len(md["hdlr"]) < 24 || string(md["hdlr"][8:12]) != "soun" {
		return Info{}, errors.New("missing M4A audio stream")
	}
	minf, err := unpack(md["minf"])
	if err != nil || len(minf["smhd"]) != 8 {
		return Info{}, errInvalid
	}
	dinf, err := unpack(minf["dinf"])
	if err != nil || !bytes.Equal(dinf["dref"], localRef()) {
		return Info{}, errors.New("expected self-contained audio")
	}
	st, err := unpack(minf["stbl"])
	if err != nil || st["stz2"] != nil || st["senc"] != nil || st["saio"] != nil {
		return Info{}, errInvalid
	}
	c, err := description(st["stsd"])
	if err != nil {
		return Info{}, err
	}
	scale, duration = timing(md["mdhd"], 24)
	if scale != uint32(rates[c.index]) || duration == 0 {
		return Info{}, errInvalid
	}
	return s.samples(st, c, start, end, duration)
}

func table(b []byte, width int) bool {
	return len(b) >= 8+width && be.Uint32(b) == 0 && (len(b)-8)%width == 0 && int(be.Uint32(b[4:])) == (len(b)-8)/width
}

// A shortened final duration is common when the encoder pads the last
// access unit. Preserve every packet, including that complete last unit.
func validTiming(b []byte, count int, duration uint64) bool {
	if !table(b, 8) {
		return false
	}
	var total uint64
	for b = b[8:]; len(b) > 0; b = b[8:] {
		n, d := int(be.Uint32(b)), be.Uint32(b[4:])
		if n <= 0 || n > count || d == 0 || d > frameSamples || d != frameSamples && !(n == 1 && count == 1) {
			return false
		}
		total += uint64(n) * uint64(d)
		count -= n
	}
	return count == 0 && total == duration
}

func (s source) samples(st boxes, c config, start, end int64, duration uint64) (Info, error) {
	sizes, runs, offsets := st["stsz"], st["stsc"], st["stco"]
	width := 4
	if st["co64"] != nil {
		if offsets != nil {
			return Info{}, errInvalid
		}
		offsets, width = st["co64"], 8
	}
	if len(sizes) < 12 || be.Uint32(sizes) != 0 || !table(runs, 12) || be.Uint32(runs[8:]) != 1 || !table(offsets, width) {
		return Info{}, errInvalid
	}
	fixed, count := int(be.Uint32(sizes[4:])), int(be.Uint32(sizes[8:]))
	if count <= 0 || count > maxFrames || fixed < 0 || fixed > maxPacket || fixed == 0 && len(sizes) != 12+4*count || fixed != 0 && len(sizes) != 12 || !validTiming(st["stts"], count, duration) {
		return Info{}, errInvalid
	}
	chunks := (len(offsets) - 8) / width
	var reader *bufio.Reader
	var writer *bufio.Writer
	if s.out != nil {
		reader = bufio.NewReaderSize(io.NewSectionReader(s.in, start, end-start), 64<<10)
		writer = bufio.NewWriterSize(s.out, 64<<10)
	}
	var packet [maxPacket]byte
	sample := 0
	for runs = runs[8:]; len(runs) > 0; runs = runs[12:] {
		first, n := int(be.Uint32(runs)), int(be.Uint32(runs[4:]))
		next := chunks + 1
		if len(runs) > 12 {
			next = int(be.Uint32(runs[12:]))
		}
		if first < 1 || next <= first || next > chunks+1 || n <= 0 || be.Uint32(runs[8:]) != 1 {
			return Info{}, errInvalid
		}
		for j := first; j < next; j++ {
			if n > count-sample {
				return Info{}, errInvalid
			}
			p := offsets[8+(j-1)*width:]
			pos := int64(be.Uint32(p))
			if width == 8 {
				pos = int64(be.Uint64(p))
			}
			if pos < start || pos >= end {
				return Info{}, errors.New("overlapping or out-of-range audio chunk")
			}
			// Reuse prefetched bytes across short gaps between chunks. Resetting
			// for every small gap could read the same bytes thousands of times.
			if reader != nil && pos > start {
				if gap := pos - start; gap <= int64(reader.Buffered()) {
					if _, err := reader.Discard(int(gap)); err != nil {
						return Info{}, err
					}
				} else {
					reader.Reset(io.NewSectionReader(s.in, pos, end-pos))
				}
			}
			for range n {
				if err := s.ctx.Err(); err != nil {
					return Info{}, err
				}
				size := fixed
				if size == 0 {
					size = int(be.Uint32(sizes[12+4*sample:]))
				}
				if size <= 0 || size > maxPacket || int64(size) > end-pos {
					return Info{}, errors.New("invalid AAC packet size or offset")
				}
				if reader != nil {
					if _, err := io.ReadFull(reader, packet[:size]); err != nil {
						return Info{}, err
					}
					h := c.header(size)
					if _, err := writer.Write(h[:]); err != nil {
						return Info{}, err
					}
					if _, err := writer.Write(packet[:size]); err != nil {
						return Info{}, err
					}
				}
				pos += int64(size)
				sample++
				if sample%128 == 0 || sample == count {
					s.report(pos)
				}
			}
			start = pos
		}
	}
	if sample != count {
		return Info{}, errInvalid
	}
	if writer != nil {
		if err := writer.Flush(); err != nil {
			return Info{}, err
		}
	}
	return c.info(count), nil
}
