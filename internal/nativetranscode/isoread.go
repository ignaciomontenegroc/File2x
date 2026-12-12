package nativetranscode

import (
	"bytes"
	"cmp"
	"errors"
	"slices"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type boxes map[string][]byte

// Metadata is bounded separately from media. Accept exactly one instance of
// each box, except for the two possible tracks at the movie level.
func split(b []byte, tracks *[][]byte) (boxes, error) {
	m := boxes{}
	for count := 0; len(b) > 0; count++ {
		if count >= 128 || len(b) < 8 {
			return nil, errInvalid
		}
		n := int(be.Uint32(b))
		if n < 8 || n > len(b) {
			return nil, errInvalid
		}
		tag, data := string(b[4:8]), b[8:n:n]
		b = b[n:]
		switch {
		case tracks != nil && tag == "trak":
			if len(*tracks) >= 2 {
				return nil, errors.New("additional movie tracks are unsupported")
			}
			*tracks = append(*tracks, data)
		case tag == "free" || tag == "skip":
		case m[tag] != nil:
			return nil, errInvalid
		default:
			m[tag] = data
		}
	}
	return m, nil
}

func (c *clip) readISO(format media.Format) error {
	var moov []byte
	var start, end int64
	for off, count := int64(0), 0; off < c.size; count++ {
		b, err := c.read(off, 8)
		if err != nil {
			return err
		}
		tag, n := string(b[4:]), int64(be.Uint32(b))
		if count >= 512 || n < 8 || n > c.size-off || (off == 0 && tag != "ftyp") {
			return errInvalid
		}
		switch tag {
		case "ftyp":
			if off != 0 || n < 16 || n > 4096 || n%4 != 0 {
				return errInvalid
			}
			brand, err := c.read(8, 4)
			if err != nil {
				return err
			}
			switch string(brand) {
			case "qt  ":
				if format != media.MOV {
					return errInvalid
				}
			case "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "M4V ":
				if format != media.MP4 {
					return errInvalid
				}
			default:
				return errInvalid
			}
		case "moov":
			if moov != nil || n > maxMetadata {
				return errInvalid
			}
			moov, err = c.read(off+8, int(n-8))
			if err != nil {
				return err
			}
		case "mdat":
			if start != 0 || n == 8 {
				return errInvalid
			}
			start, end = off+8, off+n
		case "free", "skip", "wide":
		default:
			return errInvalid
		}
		off += n
	}
	var tracks [][]byte
	movie, err := split(moov, &tracks)
	if err != nil {
		return err
	}
	header := movie["mvhd"]
	if start == 0 || len(header) != 100 || header[0] != 0 || movie["mvex"] != nil ||
		!bytes.Equal(header[36:72], identity) {
		return errInvalid
	}
	scale, duration := be.Uint32(header[12:]), be.Uint32(header[16:])
	if scale == 0 || duration == 0 {
		return errInvalid
	}
	var longest uint32
	var ids []uint32
	for _, raw := range tracks {
		tr, err := split(raw, nil)
		if err != nil {
			return err
		}
		tk := tr["tkhd"]
		if len(tk) != 84 || tk[0] != 0 || tk[3]&1 == 0 || tr["tref"] != nil || !bytes.Equal(tk[40:76], identity) {
			return errors.New("requires enabled, untransformed movie tracks")
		}
		id, ticks := be.Uint32(tk[12:]), be.Uint32(tk[20:])
		if id == 0 || slices.Contains(ids, id) || ticks == 0 {
			return errInvalid
		}
		ids = append(ids, id)
		longest = max(longest, ticks)
		if edit := tr["edts"]; edit != nil && !bytes.Equal(edit, atom("elst", words(0, 1, ticks, 0, 65536))) {
			return errors.New("track edits or shifted media are unsupported")
		}
		if err := c.readTrack(tr["mdia"], tk, scale, ticks); err != nil {
			return err
		}
	}
	if longest != duration || len(c.video) == 0 {
		return errInvalid
	}
	// Preserve the decode order from the sample tables while checking for
	// overlaps, out-of-file references and references to container metadata.
	all := slices.Concat(c.video, c.audio)
	slices.SortFunc(all, func(a, b sample) int { return cmp.Compare(a.offset, b.offset) })
	for _, s := range all {
		if s.offset < start || s.size <= 0 || int64(s.size) > end-s.offset {
			return errInvalid
		}
		start = s.offset + int64(s.size)
	}
	return nil
}

func (c *clip) readTrack(raw, tk []byte, movieScale, movieTicks uint32) error {
	md, err := split(raw, nil)
	if err != nil {
		return err
	}
	header, handler := md["mdhd"], md["hdlr"]
	if len(header) != 24 || header[0] != 0 || len(handler) < 24 {
		return errInvalid
	}
	scale, duration := be.Uint32(header[12:]), be.Uint32(header[16:])
	if scale == 0 || duration == 0 {
		return errInvalid
	}
	// Movie time is normally rounded up to an integer movie tick.
	actual, want := uint64(movieTicks)*uint64(scale), uint64(duration)*uint64(movieScale)
	if max(actual, want)-min(actual, want) >= uint64(scale) {
		return errInvalid
	}
	mi, err := split(md["minf"], nil)
	if err != nil || !bytes.Equal(mi["dinf"], localData) {
		return errInvalid
	}
	st, err := split(mi["stbl"], nil)
	if err != nil {
		return err
	}
	for tag := range st {
		switch tag {
		case "stsd", "stsz", "stsc", "stts", "stco", "co64", "stss":
		default:
			return errors.New("unsupported edit, encryption or timing table")
		}
	}
	desc := st["stsd"]
	if len(desc) < 24 || be.Uint32(desc) != 0 || be.Uint32(desc[4:]) != 1 ||
		int(be.Uint32(desc[8:])) != len(desc)-8 || be.Uint16(desc[22:]) != 1 {
		return errInvalid
	}
	codec, entry := string(desc[12:16]), desc[16:]
	switch string(handler[8:12]) {
	case "vide":
		if len(c.video) != 0 || len(mi["vmhd"]) != 12 || len(entry) < 78 {
			return errInvalid
		}
		c.Width, c.Height = int(be.Uint16(entry[24:])), int(be.Uint16(entry[26:]))
		if !validDimensions(c.Width, c.Height, 1) || be.Uint32(tk[76:]) != uint32(c.Width)<<16 ||
			be.Uint32(tk[80:]) != uint32(c.Height)<<16 || be.Uint16(entry[40:]) != 1 {
			return errInvalid
		}
		ex, err := split(entry[78:], nil)
		if err != nil || ex["sinf"] != nil || ex["clap"] != nil {
			return errInvalid
		}
		if p := ex["pasp"]; p != nil && (len(p) != 8 || be.Uint32(p) == 0 || be.Uint32(p) != be.Uint32(p[4:])) {
			return errInvalid
		}
		if f := ex["fiel"]; f != nil && !bytes.Equal(f, []byte{1, 0}) {
			return errInvalid
		}
		switch {
		case codec == "jpeg" || codec == "mp4v" && jpegDescriptor(ex["esds"]):
			c.Codec = "mjpeg"
		case codec == "avc1":
			cfg := ex["avcC"]
			if len(cfg) < 4 || !bytes.Equal(cfg, avcConfig(c.Width, c.Height, cfg[3])) {
				return errors.New("H.264 frame decoding requires the File2X I_PCM profile")
			}
			c.Codec = "h264"
		default:
			return errors.New("requires Motion JPEG or File2X I_PCM video")
		}
		c.scale = scale
		return c.samples(st, duration, false)
	case "soun":
		if c.Rate != 0 || len(mi["smhd"]) != 8 || len(entry) < 28 || be.Uint16(entry[8:]) != 0 ||
			be.Uint16(entry[18:]) != 16 || be.Uint32(entry[24:])&65535 != 0 {
			return errAudio
		}
		c.Channels, c.Rate = int(be.Uint16(entry[16:])), int(be.Uint16(entry[24:]))
		ex, err := split(entry[28:], nil)
		if err != nil || ex["sinf"] != nil || c.Channels < 1 || c.Channels > 2 || uint32(c.Rate) != scale {
			return errAudio
		}
		if codec != "sowt" && !(codec == "ipcm" && bytes.Equal(ex["pcmC"], []byte{0, 0, 0, 0, 1, 16})) {
			return errAudio
		}
		return c.samples(st, duration, true)
	default:
		return errors.New("additional non-video/non-PCM tracks are unsupported")
	}
}

// MP4 stores Motion JPEG in an mp4v entry with JPEG object type 0x6c.
// Never infer it from the mp4v tag alone (also used by MPEG-4 Part 2).
func jpegDescriptor(b []byte) bool {
	descriptor := func(b []byte, tag byte) []byte {
		if len(b) < 2 || b[0] != tag {
			return nil
		}
		size := 0
		for i := 1; i <= 4 && i < len(b); i++ {
			size = size*128 + int(b[i]&127)
			if b[i]&128 == 0 {
				if size > len(b)-i-1 {
					return nil
				}
				return b[i+1 : i+1+size]
			}
		}
		return nil
	}
	if len(b) < 4 {
		return false
	}
	es := descriptor(b[4:], 3)
	if len(es) < 3 || es[2]&0xe0 != 0 {
		return false
	}
	cfg := descriptor(es[3:], 4)
	return len(cfg) >= 13 && cfg[0] == 0x6c && cfg[1]>>2 == 4
}

func table(b []byte, stride int) bool {
	return len(b) >= 8 && be.Uint32(b) == 0 && (len(b)-8)%stride == 0 &&
		int(be.Uint32(b[4:])) == (len(b)-8)/stride
}

func (c *clip) samples(st boxes, duration uint32, audio bool) error {
	sizes, timing, runs, offsets := st["stsz"], st["stts"], st["stsc"], st["stco"]
	stride := 4
	if st["co64"] != nil {
		if offsets != nil {
			return errInvalid
		}
		offsets, stride = st["co64"], 8
	}
	if len(sizes) < 12 || be.Uint32(sizes) != 0 || !table(timing, 8) || !table(offsets, stride) ||
		!table(runs, 12) || len(runs) < 20 || be.Uint32(runs[8:]) != 1 {
		return errInvalid
	}
	fixed, n := int(be.Uint32(sizes[4:])), int(be.Uint32(sizes[8:]))
	if n <= 0 || n > maxFile || fixed > maxFrameBytes || (fixed == 0 && len(sizes) != 12+4*n) || (fixed != 0 && len(sizes) != 12) {
		return errInvalid
	}
	if sync := st["stss"]; sync != nil {
		if !table(sync, 4) || int(be.Uint32(sync[4:])) != n {
			return errInvalid
		}
		for i := range n {
			if int(be.Uint32(sync[8+4*i:])) != i+1 {
				return errInvalid
			}
		}
	}
	if audio {
		if fixed != 2*c.Channels || n != int(duration) || !bytes.Equal(timing, words(0, 1, duration, 1)) {
			return errAudio
		}
	} else {
		if !validDimensions(c.Width, c.Height, n) {
			return errLimit
		}
		c.video = make([]sample, n)
		var sum uint64
		index := 0
		for i := 8; i < len(timing); i += 8 {
			count, ticks := int(be.Uint32(timing[i:])), be.Uint32(timing[i+4:])
			if count <= 0 || count > n-index || ticks == 0 {
				return errInvalid
			}
			sum += uint64(count) * uint64(ticks)
			for range count {
				c.video[index].ticks = ticks
				index++
			}
		}
		if sum != uint64(duration) || index != n {
			return errInvalid
		}
	}
	chunks := (len(offsets) - 8) / stride
	if chunks == 0 || chunks > 200000 {
		return errLimit
	}
	index := 0
	for k := 8; k < len(runs); k += 12 {
		first, count := int(be.Uint32(runs[k:])), int(be.Uint32(runs[k+4:]))
		next := chunks + 1
		if k+12 < len(runs) {
			next = int(be.Uint32(runs[k+12:]))
		}
		if next <= first || next > chunks+1 || count <= 0 || be.Uint32(runs[k+8:]) != 1 {
			return errInvalid
		}
		for chunk := first; chunk < next; chunk++ {
			if count > n-index {
				return errInvalid
			}
			p := offsets[8+(chunk-1)*stride:]
			off := int64(be.Uint32(p))
			if stride == 8 {
				off = int64(be.Uint64(p))
			}
			if off < 0 || off >= c.size {
				return errInvalid
			}
			if audio {
				size := count * fixed
				c.audio = append(c.audio, sample{offset: off, size: size})
				c.audioBytes += int64(size)
				index += count
				continue
			}
			for range count {
				size := fixed
				if size == 0 {
					size = int(be.Uint32(sizes[12+4*index:]))
				}
				if size <= 0 || size > maxFrameBytes {
					return errInvalid
				}
				c.video[index].offset, c.video[index].size = off, size
				off += int64(size)
				index++
			}
		}
	}
	if index != n {
		return errInvalid
	}
	return nil
}
