package nativevideo

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// Only the movie metadata is buffered. Reject fragments, external media,
// ambiguous tables and offset-bearing extensions we cannot relocate.
type boxes map[string][]byte

func splitBoxes(b []byte, allowTracks bool) (boxes, [][]byte, error) {
	m := boxes{}
	var tracks [][]byte
	for count := 0; len(b) > 0; count++ {
		if len(b) < 8 || count >= 256 {
			return nil, nil, errInvalid
		}
		n := int(be.Uint32(b))
		if n < 8 || n > len(b) {
			return nil, nil, errInvalid
		}
		name := string(b[4:8])
		body := b[8:n:n]
		switch {
		case allowTracks && name == "trak":
			if len(tracks) >= maxTracks {
				return nil, nil, errInvalid
			}
			tracks = append(tracks, body)
		case name == "free" || name == "skip":
		case m[name] != nil:
			return nil, nil, errInvalid
		default:
			m[name] = body
		}
		b = b[n:]
	}
	return m, tracks, nil
}

func children(b []byte) (boxes, error) {
	m, _, err := splitBoxes(b, false)
	return m, err
}

func atom(name string, parts ...[]byte) []byte {
	b := make([]byte, 8)
	copy(b[4:], name)
	for _, p := range parts {
		b = append(b, p...)
	}
	be.PutUint32(b, uint32(len(b)))
	return b
}

func (m boxes) optional(name string) []byte {
	if m[name] == nil {
		return nil
	}
	return atom(name, m[name])
}

type isoTrack struct {
	Stream
	id                             uint32
	duration                       uint64
	tkhd, edts, mdhd, stsd, header []byte
	samples                        boxes
}

type chunk struct {
	start, length int64
	offset        []byte
	keep          bool
}

func (t isoTrack) keep(to media.Format) bool {
	return t.Type == "audio" || (t.Type == "video" && to != media.M4A)
}

func (s *source) movie(from media.Format) ([]byte, int64, int64, error) {
	var moov []byte
	var start, end int64
	for pos, count := int64(0), 0; pos < s.size; count++ {
		h, err := s.read(pos, 8, 8)
		if err != nil {
			return nil, 0, 0, err
		}
		name := string(h[4:])
		n, header := int64(be.Uint32(h)), int64(8)
		if n == 1 {
			ext, err := s.read(pos+8, 8, 8)
			if err != nil {
				return nil, 0, 0, err
			}
			n, header = int64(be.Uint64(ext)), 16
		} else if n == 0 {
			n = s.size - pos
		}
		if n < header || n > s.size-pos || count >= 4096 || (pos == 0 && name != "ftyp") {
			return nil, 0, 0, errInvalid
		}
		switch name {
		case "ftyp":
			b, err := s.read(pos+header, n-header, 4096)
			if err != nil || pos != 0 || len(b) < 8 || len(b)%4 != 0 {
				return nil, 0, 0, errInvalid
			}
			brand := string(b[:4])
			switch from {
			case media.MOV:
				if brand != "qt  " {
					return nil, 0, 0, errInvalid
				}
			case media.M4A:
				if brand != "M4A " {
					return nil, 0, 0, errInvalid
				}
			case media.MP4:
				switch brand {
				case "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "M4V ":
				default:
					return nil, 0, 0, errInvalid
				}
			}
		case "mdat":
			if start != 0 || n == header {
				return nil, 0, 0, errInvalid
			}
			start, end = pos+header, pos+n
		case "moov":
			if moov != nil {
				return nil, 0, 0, errInvalid
			}
			moov, err = s.read(pos+header, n-header, maxMetadata)
			if err != nil {
				return nil, 0, 0, err
			}
		case "free", "wide", "skip":
		default:
			return nil, 0, 0, fmt.Errorf("unsupported top-level box %q", name)
		}
		pos += n
	}
	if moov == nil || start == 0 {
		return nil, 0, 0, errInvalid
	}
	return moov, start, end, nil
}

// mvhd and mdhd use the same version-dependent time fields.
func timing(b []byte, minSize int) (uint32, uint64, error) {
	if len(b) < minSize {
		return 0, 0, errInvalid
	}
	var scale uint32
	var d uint64
	switch b[0] {
	case 0:
		scale = be.Uint32(b[12:])
		d = uint64(be.Uint32(b[16:]))
	case 1:
		if len(b) < minSize+12 {
			return 0, 0, errInvalid
		}
		scale = be.Uint32(b[20:])
		d = be.Uint64(b[24:])
	default:
		return 0, 0, errInvalid
	}
	if scale == 0 || d == 0 || d > uint64(scale)*maxDuration {
		return 0, 0, errInvalid
	}
	return scale, d, nil
}

func (s *source) iso(from, to media.Format) (Info, error) {
	b, start, end, err := s.movie(from)
	if err != nil {
		return Info{}, err
	}
	movie, entries, err := splitBoxes(b, true)
	if err != nil || movie["mvex"] != nil || len(entries) == 0 {
		return Info{}, errInvalid
	}
	mvhd := movie["mvhd"]
	scale, duration, err := timing(mvhd, 100)
	if err != nil {
		return Info{}, err
	}
	info := Info{Duration: float64(duration) / float64(scale)}
	var tracks []isoTrack
	var chunks []chunk
	var audio, video int
	for _, entry := range entries {
		if err := s.ctx.Err(); err != nil {
			return Info{}, err
		}
		t, err := parseTrack(entry, from, to)
		if err != nil {
			return Info{}, err
		}
		for _, old := range tracks {
			if old.id == t.id {
				return Info{}, errInvalid
			}
		}
		if t.duration > uint64(scale)*maxDuration {
			return Info{}, errInvalid
		}
		// Validate every chunk, including those omitted from the output.
		if err := t.chunks(&chunks, t.keep(to)); err != nil {
			return Info{}, fmt.Errorf("sample table: %w", err)
		}
		tracks = append(tracks, t)
		if t.Type == "metadata" {
			info.TimedMetadataTracks++
			continue
		}
		if t.Type == "audio" {
			audio++
		} else {
			video++
		}
		info.Streams = append(info.Streams, t.Stream)
	}
	if (from == media.M4A && (video != 0 || audio != 1)) || (from != media.M4A && video == 0) {
		return Info{}, errInvalid
	}
	if to == media.M4A && audio != 1 {
		return Info{}, errors.New("M4A extraction requires one AAC track")
	}
	slices.SortFunc(chunks, func(a, b chunk) int { return cmp.Compare(a.start, b.start) })
	var total int64
	for _, c := range chunks {
		if c.start < start || c.length > end-c.start {
			return Info{}, errors.New("overlapping or out-of-range media chunk")
		}
		start = c.start + c.length
		if c.keep {
			total += c.length
		}
	}
	if s.out == nil {
		return info, nil
	}
	ftyp := atom("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41"))
	if to == media.MOV {
		ftyp = atom("ftyp", []byte("qt  \x00\x00\x02\x00qt  "))
	}
	if to == media.M4A {
		ftyp = atom("ftyp", []byte("M4A \x00\x00\x02\x00M4A isommp42"))
	}
	mdat := atom("mdat")
	if total > 0xffffffff-8 {
		be.PutUint32(mdat, 1)
		mdat = be.AppendUint64(mdat, uint64(total)+16)
	} else {
		be.PutUint32(mdat, uint32(total+8))
	}
	if err := write(s.out, ftyp, mdat); err != nil {
		return Info{}, err
	}
	pos := int64(len(ftyp) + len(mdat))
	buf := make([]byte, 256<<10)
	for _, c := range chunks {
		if !c.keep {
			continue
		}
		if len(c.offset) == 8 {
			be.PutUint64(c.offset, uint64(pos))
		} else {
			if pos > 0xffffffff {
				return Info{}, errors.New("relocated chunk needs a 64-bit offset")
			}
			be.PutUint32(c.offset, uint32(pos))
		}
		for c.length > 0 {
			if err := s.ctx.Err(); err != nil {
				return Info{}, err
			}
			p := buf[:min(int64(len(buf)), c.length)]
			if _, err := s.in.ReadAt(p, c.start); err != nil {
				return Info{}, err
			}
			if err := write(s.out, p); err != nil {
				return Info{}, err
			}
			c.start += int64(len(p))
			c.length -= int64(len(p))
			pos += int64(len(p))
			s.report(c.start)
		}
	}
	var body bytes.Buffer
	for _, t := range tracks {
		if !t.keep(to) {
			continue
		}
		if to == media.M4A {
			if mvhd[0] == 1 {
				be.PutUint64(mvhd[24:], t.duration)
			} else {
				if t.duration > 0xffffffff {
					return Info{}, errInvalid
				}
				be.PutUint32(mvhd[16:], uint32(t.duration))
			}
		}
		body.Write(t.encode(to))
	}
	return info, write(s.out, atom("moov", atom("mvhd", mvhd), body.Bytes()))
}

func parseTrack(b []byte, from, to media.Format) (isoTrack, error) {
	var t isoTrack
	tr, err := children(b)
	if err != nil {
		return t, errInvalid
	}
	t.tkhd = tr["tkhd"]
	switch {
	case len(t.tkhd) >= 84 && t.tkhd[0] == 0:
		t.id = be.Uint32(t.tkhd[12:])
		t.duration = uint64(be.Uint32(t.tkhd[20:]))
	case len(t.tkhd) >= 96 && t.tkhd[0] == 1:
		t.id = be.Uint32(t.tkhd[20:])
		t.duration = be.Uint64(t.tkhd[28:])
	default:
		return t, errInvalid
	}
	if t.id == 0 || t.duration == 0 {
		return t, errInvalid
	}
	if tr["edts"] != nil {
		edits, err := children(tr["edts"])
		el := edits["elst"]
		if err != nil || len(el) < 8 || el[0] > 1 || !table(el, 12+8*int(el[0])) {
			return t, errInvalid
		}
		t.edts = atom("edts", atom("elst", el))
	}
	md, err := children(tr["mdia"])
	if err != nil || len(md["hdlr"]) < 24 {
		return t, errInvalid
	}
	t.mdhd = md["mdhd"]
	if _, _, err := timing(t.mdhd, 24); err != nil {
		return t, err
	}
	mi, err := children(md["minf"])
	if err != nil {
		return t, err
	}
	di, err := children(mi["dinf"])
	if err != nil || !selfContained(di["dref"], from) {
		return t, errors.New("requires self-contained media")
	}
	st, err := children(mi["stbl"])
	if err != nil {
		return t, err
	}
	t.samples = st
	for name := range st {
		switch name {
		case "stsd", "stco", "co64", "stts", "ctts", "stsc", "stsz", "stss", "sdtp", "sgpd", "sbgp", "cslg":
		default:
			return t, fmt.Errorf("unsupported sample table %q", name)
		}
	}
	switch string(md["hdlr"][8:12]) {
	case "vide":
		if len(mi["vmhd"]) != 12 {
			return t, errInvalid
		}
		t.Type = "video"
		t.header = mi.optional("vmhd")
	case "soun":
		if len(mi["smhd"]) != 8 {
			return t, errInvalid
		}
		t.Type = "audio"
		t.header = mi.optional("smhd")
	case "meta":
		if from != media.MOV {
			return t, errors.New("unsupported track type")
		}
		t.Type = "metadata"
	default:
		return t, errors.New("unsupported track type")
	}
	// QuickTime timed metadata may refer to the track it describes. Those
	// references are discarded with the metadata, never copied or resolved.
	if tr["tref"] != nil && t.Type != "metadata" {
		return t, errInvalid
	}
	err = t.description(st["stsd"], from, to)
	return t, err
}

func selfContained(dref []byte, from media.Format) bool {
	if bytes.Equal(dref, localReference("url ")) {
		return true
	}
	// QuickTime also uses an empty alias with the self-contained flag.
	// Require the exact single entry, excluding any external alias payload.
	return from == media.MOV && bytes.Equal(dref, localReference("alis"))
}

func localReference(kind string) []byte {
	return append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, atom(kind, []byte{0, 0, 0, 1})...)
}

func (t isoTrack) encode(to media.Format) []byte {
	h := make([]byte, 25)
	copy(h[8:], "vide")
	if t.Type == "audio" {
		copy(h[8:], "soun")
	}
	var dataHandler []byte
	if to == media.MOV {
		copy(h[4:], "mhlr")
		dataHandler = atom("hdlr", make([]byte, 4), []byte("dhlrurl "), make([]byte, 13))
	}
	var tables bytes.Buffer
	for _, name := range []string{"stts", "stss", "ctts", "cslg", "stsc", "stsz", "stco", "co64", "sdtp", "sgpd", "sbgp"} {
		tables.Write(t.samples.optional(name))
	}
	stbl := atom("stbl", t.stsd, tables.Bytes())
	minf := atom("minf", t.header, dataHandler, atom("dinf", atom("dref", localReference("url "))), stbl)
	return atom("trak", atom("tkhd", t.tkhd), t.edts, atom("mdia", atom("mdhd", t.mdhd), atom("hdlr", h), minf))
}
