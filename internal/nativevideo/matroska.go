package nativevideo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

const (
	ebmlID     = 0x1a45dfa3
	segmentID  = 0x18538067
	infoID     = 0x1549a966
	tracksID   = 0x1654ae6b
	clusterID  = 0x1f43b675
	cuesID     = 0x1c53bb6b
	seekHeadID = 0x114d9b74
)

func docType(f media.Format) string {
	if f == media.WebM {
		return "webm"
	}
	return "matroska"
}

func fileHeader(to media.Format) []byte {
	return element(ebmlID, element(0x4286, integer(1)), element(0x42f7, integer(1)),
		element(0x42f2, integer(4)), element(0x42f3, integer(8)), element(0x4282, []byte(docType(to))),
		element(0x4287, integer(4)), element(0x4285, integer(2)))
}

// Use fixed-width SeekPosition fields so replacing the placeholder never
// shifts any cluster or invalidates a previously recorded cue.
func seekHead(info, tracks, cues uint64) []byte {
	seek := func(id, pos uint64) []byte {
		return element(0x4dbb, element(0x53ab, integer(id)), element(0x53ac, be.AppendUint64(nil, pos)))
	}
	return element(seekHeadID, seek(infoID, info), seek(tracksID, tracks), seek(cuesID, cues))
}

type segment struct {
	Info
	tracks map[uint64]Stream
	seen   map[uint64]bool
	video  uint64
	scale  uint64
	cues   []byte
	blocks int
}

func (s *source) matroska(from, to media.Format) (Info, error) {
	id, start, end, err := s.elementAt(0)
	if err != nil || id != ebmlID {
		return Info{}, errInvalid
	}
	b, err := s.read(start, end-start, 4096)
	if err != nil {
		return Info{}, err
	}
	h, err := unique(b)
	if err != nil || string(h[0x4282]) != docType(from) || uintValue(h[0x42f7]) > 1 || uintValue(h[0x4285]) > 4 {
		return Info{}, errInvalid
	}
	id, start, end, err = s.elementAt(end)
	if err != nil || id != segmentID || end != s.size {
		return Info{}, errInvalid
	}
	m := segment{tracks: map[uint64]Stream{}, seen: map[uint64]bool{}}
	var base, pos, infoPos, tracksPos uint64
	if s.out != nil {
		header := fileHeader(to)
		placeholder := seekHead(0, 0, 0)
		base = uint64(len(header)) + 12
		pos = uint64(len(placeholder))
		if err := write(s.out, header, integer(segmentID), make([]byte, 8), placeholder); err != nil {
			return Info{}, err
		}
	}
	for count := 0; start < end; count++ {
		if count >= 200000 {
			return Info{}, errInvalid
		}
		id, p, next, err := s.elementAt(start)
		if err != nil {
			return Info{}, err
		}
		start = next
		var data []byte
		switch id {
		case infoID, tracksID:
			b, err := s.read(p, next-p, maxMetadata)
			if err != nil {
				return Info{}, err
			}
			if id == infoID {
				if m.Duration != 0 {
					return Info{}, errInvalid
				}
				infoPos = pos
				data, err = m.parseInfo(b)
			} else {
				if len(m.tracks) != 0 {
					return Info{}, errInvalid
				}
				tracksPos = pos
				data, err = m.parseTracks(b)
			}
			if err != nil {
				return Info{}, err
			}
		case clusterID:
			if m.Duration == 0 || m.video == 0 {
				return Info{}, errInvalid
			}
			b, err := s.read(p, next-p, 64<<20)
			if err != nil {
				return Info{}, err
			}
			data, err = m.cluster(b, pos, s.out != nil)
			if err != nil {
				return Info{}, err
			}
		case seekHeadID, cuesID, 0x1254c367, 0xec, 0xbf: // Discard stale indexes, tags, padding and CRC.
			continue
		default:
			return Info{}, fmt.Errorf("unsupported segment element %#x", id)
		}
		if s.out != nil {
			tag, size := integer(id), ebmlSize(len(data), 1)
			if err := write(s.out, tag, size, data); err != nil {
				return Info{}, err
			}
			pos += uint64(len(tag) + len(size) + len(data))
			s.report(start)
		}
	}
	if len(m.seen) != len(m.tracks) || m.video == 0 || m.blocks == 0 {
		return Info{}, errInvalid
	}
	if s.out != nil {
		if len(m.cues) == 0 {
			return Info{}, errors.New("video has no indexed keyframes")
		}
		cues := element(cuesID, m.cues)
		size := pos + uint64(len(cues))
		if size >= 1<<56-1 {
			return Info{}, errInvalid
		}
		if err := write(s.out, cues); err != nil {
			return Info{}, err
		}
		if _, err := s.out.Seek(int64(base)-8, io.SeekStart); err != nil {
			return Info{}, err
		}
		if err := write(s.out, be.AppendUint64(nil, size|1<<56), seekHead(infoPos, tracksPos, pos)); err != nil {
			return Info{}, err
		}
	}
	return m.Info, nil
}

func (m *segment) parseInfo(b []byte) ([]byte, error) {
	f, err := unique(b)
	if err != nil {
		return nil, err
	}
	for _, id := range []uint64{0x3cb923, 0x3eb923, 0x4444, 0x6924} {
		if f[id] != nil {
			return nil, errors.New("linked segments are unsupported")
		}
	}
	m.scale = 1000000
	if f[0x2ad7b1] != nil {
		m.scale = uintValue(f[0x2ad7b1])
	}
	m.Duration = floatValue(f[0x4489]) * float64(m.scale) / 1e9
	if !(m.Duration > 0 && m.Duration <= maxDuration) {
		return nil, errInvalid
	}
	data := element(0x2ad7b1, integer(m.scale))
	data = put(data, 0x4489, f[0x4489])
	data = put(data, 0x4d80, []byte("File2x"))
	return put(data, 0x5741, []byte("File2x")), nil
}

func (m *segment) parseTracks(b []byte) ([]byte, error) {
	var data []byte
	err := elements(b, func(id uint64, p []byte) error {
		if id != 0xae || len(m.tracks) >= maxTracks {
			return errInvalid
		}
		f, err := unique(p)
		if err != nil {
			return err
		}
		num := uintValue(f[0xd7])
		if num == 0 || num >= 1<<56 || uintValue(f[0x73c5]) == 0 || m.tracks[num].Type != "" {
			return errInvalid
		}
		stream, err := webStream(f)
		if err != nil {
			return err
		}
		if stream.Type == "video" {
			if m.video != 0 {
				return errors.New("multiple WebM video tracks are unsupported")
			}
			m.video = num
		}
		m.tracks[num] = stream
		m.Streams = append(m.Streams, stream)
		// Rebuild each entry with only supported attributes, rejecting features
		// such as ContentEncodings that could alter packet interpretation.
		var entry []byte
		err = elements(p, func(id uint64, payload []byte) error {
			switch id {
			case 0xd7, 0x73c5, 0x83, 0xb9, 0x88, 0x55aa, 0x9c, 0x23e383, 0x536e, 0x22b59c, 0x22b59d,
				0x86, 0x63a2, 0x258688, 0x56aa, 0x56bb, 0xe0, 0xe1, 0x55ab, 0x55ac, 0x55ad, 0x55ae, 0x55af:
				entry = put(entry, id, payload)
			case 0x55ee:
				if uintValue(payload) != 0 {
					return errInvalid
				}
			default:
				return fmt.Errorf("unsupported track element %#x", id)
			}
			return nil
		})
		if err != nil {
			return err
		}
		data = put(data, 0xae, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m.video == 0 {
		return nil, errInvalid
	}
	return data, nil
}

func webStream(f fields) (Stream, error) {
	var t Stream
	codec := strings.TrimRight(string(f[0x86]), "\x00")
	private := f[0x63a2]
	switch uintValue(f[0x83]) {
	case 1:
		v, err := unique(f[0xe0])
		w, h := uintValue(v[0xb0]), uintValue(v[0xba])
		if err != nil || f[0xe1] != nil || w == 0 || h == 0 || w > 65535 || h > 65535 {
			return t, errInvalid
		}
		t.Type = "video"
		t.Width = int(w)
		t.Height = int(h)
		switch codec {
		case "V_VP8":
			t.Codec = "vp8"
		case "V_VP9":
			t.Codec = "vp9"
		case "V_AV1":
			if len(private) < 4 || private[0] != 0x81 {
				return t, errInvalid
			}
			t.Codec = "av1"
		default:
			return t, fmt.Errorf("unsupported WebM video codec %.40q", codec)
		}
	case 2:
		a, err := unique(f[0xe1])
		rate := floatValue(a[0xb5])
		channels := uintValue(a[0x9f])
		if a[0x9f] == nil {
			channels = 1
		}
		if err != nil || f[0xe0] != nil || !(rate >= 1 && rate <= 768000 && rate == math.Trunc(rate)) || channels < 1 || channels > 255 {
			return t, errInvalid
		}
		t.Type = "audio"
		t.Rate = int(rate)
		t.Channels = int(channels)
		switch codec {
		case "A_OPUS":
			if len(private) < 19 || string(private[:8]) != "OpusHead" || private[8] != 1 || int(private[9]) != t.Channels ||
				(private[18] == 0 && channels > 2) || (private[18] != 0 && len(private) < 21+t.Channels) {
				return t, errInvalid
			}
			t.Codec = "opus"
		case "A_VORBIS":
			if !vorbisHeaders(private, t) {
				return t, errInvalid
			}
			t.Codec = "vorbis"
		default:
			return t, fmt.Errorf("unsupported WebM audio codec %.40q", codec)
		}
	default:
		return t, errors.New("unsupported Matroska track type")
	}
	return t, nil
}

func vorbisHeaders(p []byte, t Stream) bool {
	if len(p) < 3 || p[0] != 2 {
		return false
	}
	p = p[1:]
	var sizes [2]int
	for i := range sizes {
		for {
			if len(p) == 0 {
				return false
			}
			n := p[0]
			p = p[1:]
			sizes[i] += int(n)
			if n < 255 {
				break
			}
		}
	}
	if sizes[0] != 30 || sizes[1] < 7 || len(p) < sizes[0]+sizes[1]+7 {
		return false
	}
	return bytes.HasPrefix(p, []byte("\x01vorbis")) && int(p[11]) == t.Channels &&
		int(binary.LittleEndian.Uint32(p[12:])) == t.Rate &&
		bytes.HasPrefix(p[sizes[0]:], []byte("\x03vorbis")) &&
		bytes.HasPrefix(p[sizes[0]+sizes[1]:], []byte("\x05vorbis"))
}

func (m *segment) cluster(b []byte, pos uint64, emit bool) ([]byte, error) {
	var data []byte
	if emit {
		data = make([]byte, 0, len(b))
	}
	stamp := int64(-1)
	before := m.blocks
	err := elements(b, func(id uint64, p []byte) error {
		var block []byte
		var key bool
		switch id {
		case 0xe7:
			if stamp >= 0 || len(p) == 0 || len(p) > 8 || uintValue(p) > maxDuration*1e9 {
				return errInvalid
			}
			stamp = int64(uintValue(p))
		case 0xa3:
			block = p
		case 0xa0:
			f, err := unique(p)
			if err != nil || len(f[0xa1]) == 0 {
				return errInvalid
			}
			for id := range f {
				switch id {
				case 0xa1, 0x9b, 0xfb, 0x75a2:
				default:
					return fmt.Errorf("unsupported block group element %#x", id)
				}
			}
			block = f[0xa1]
			key = f[0xfb] == nil
		case 0xa7, 0xab:
			return nil // Position and PrevSize belong to the source.
		default:
			return fmt.Errorf("unsupported cluster element %#x", id)
		}
		if block != nil {
			num, n := vint(block, false)
			if stamp < 0 || n == 0 || len(block) <= n+3 || m.tracks[num].Type == "" || m.blocks >= 16000000 {
				return errInvalid
			}
			flags := block[n+2]
			if flags&0x76 != 0 || (id == 0xa0 && flags&0x81 != 0) {
				return errors.New("laced or reserved block flags")
			}
			if id == 0xa3 {
				key = flags&0x80 != 0
			}
			timestamp := stamp + int64(int16(be.Uint16(block[n:])))
			if float64(timestamp)*float64(m.scale)/1e9 > m.Duration+1 {
				return errInvalid
			}
			m.blocks++
			m.seen[num] = true
			if emit && num == m.video && key && timestamp >= 0 {
				if len(m.cues) > maxMetadata-128 {
					return errInvalid
				}
				location := element(0xb7, element(0xf7, integer(num)), element(0xf1, integer(pos)), element(0xf0, integer(uint64(len(data)))))
				m.cues = append(m.cues, element(0xbb, element(0xb3, integer(uint64(timestamp))), location)...)
			}
		}
		if emit {
			data = put(data, id, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m.blocks == before {
		return nil, errInvalid
	}
	return data, nil
}
