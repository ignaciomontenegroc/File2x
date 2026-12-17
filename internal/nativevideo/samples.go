package nativevideo

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func table(b []byte, width int) bool {
	return len(b) >= 8 && (len(b)-8)%width == 0 && int(be.Uint32(b[4:])) == (len(b)-8)/width
}

func (t isoTrack) chunks(out *[]chunk, keep bool) error {
	st := t.samples
	sizes, runs, offsets := st["stsz"], st["stsc"], st["stco"]
	width := 4
	if st["co64"] != nil {
		if offsets != nil {
			return errInvalid
		}
		offsets = st["co64"]
		width = 8
	}
	if !table(offsets, width) || len(offsets) == 8 || !table(runs, 12) || len(runs) == 8 || len(sizes) < 12 {
		return errInvalid
	}
	count := int(be.Uint32(sizes[8:]))
	fixed := int64(be.Uint32(sizes[4:]))
	if count <= 0 || count > 16000000 || (fixed == 0 && len(sizes) != 12+4*count) || (fixed != 0 && len(sizes) != 12) {
		return errInvalid
	}
	for _, name := range []string{"stts", "ctts"} {
		b := st[name]
		if name == "ctts" && b == nil {
			continue
		}
		if !table(b, 8) || b[0] > 1 || (name == "stts" && b[0] != 0) {
			return errInvalid
		}
		remaining := count
		for i := 8; i < len(b); i += 8 {
			n := int(be.Uint32(b[i:]))
			if n <= 0 || n > remaining {
				return errInvalid
			}
			remaining -= n
		}
		if remaining != 0 {
			return errInvalid
		}
	}
	if ss := st["stss"]; ss != nil {
		if !table(ss, 4) {
			return errInvalid
		}
		prev := uint32(0)
		for i := 8; i < len(ss); i += 4 {
			n := be.Uint32(ss[i:])
			if n <= prev || n > uint32(count) {
				return errInvalid
			}
			prev = n
		}
	}
	nChunks := (len(offsets) - 8) / width
	if nChunks > 1000000-len(*out) || be.Uint32(runs[8:]) != 1 {
		return errInvalid
	}
	sample := 0
	for i := 8; i < len(runs); i += 12 {
		first, n := int(be.Uint32(runs[i:])), int(be.Uint32(runs[i+4:]))
		next := nChunks + 1
		if i+12 < len(runs) {
			next = int(be.Uint32(runs[i+12:]))
		}
		if first < 1 || next <= first || next > nChunks+1 || n <= 0 || be.Uint32(runs[i+8:]) != 1 {
			return errInvalid
		}
		for j := first; j < next; j++ {
			if n > count-sample {
				return errInvalid
			}
			length := fixed * int64(n)
			if fixed == 0 {
				for k := sample; k < sample+n; k++ {
					size := be.Uint32(sizes[12+k*4:])
					if size == 0 {
						return errInvalid
					}
					length += int64(size)
				}
			}
			sample += n
			p := 8 + (j-1)*width
			offset := offsets[p : p+width]
			start := int64(be.Uint32(offset))
			if width == 8 {
				start = int64(be.Uint64(offset))
			}
			*out = append(*out, chunk{start, length, offset, keep})
		}
	}
	if sample != count {
		return errInvalid
	}
	return nil
}

func (t *isoTrack) description(b []byte, from, to media.Format) error {
	if len(b) < 24 || be.Uint32(b) != 0 || be.Uint32(b[4:]) != 1 || int(be.Uint32(b[8:])) != len(b)-8 || be.Uint16(b[22:]) != 1 {
		return errInvalid
	}
	codec, entry := string(b[12:16]), b[16:]
	if t.Type == "metadata" {
		if codec != "mebx" {
			return fmt.Errorf("unsupported metadata sample entry %q", codec)
		}
		return nil
	}
	if t.Type == "video" {
		if len(entry) < 78 {
			return errInvalid
		}
		t.Width = int(be.Uint16(entry[24:]))
		t.Height = int(be.Uint16(entry[26:]))
		if t.Width == 0 || t.Height == 0 {
			return errInvalid
		}
		ex, err := children(entry[78:])
		// QuickTime image descriptions can end in a four-byte zero
		// terminator. Strip it only at a validated extension boundary.
		if err != nil && from == media.MOV && bytes.HasSuffix(entry[78:], []byte{0, 0, 0, 0}) {
			entry = entry[:len(entry)-4]
			ex, err = children(entry[78:])
			b = append(b[:8:8], atom(codec, entry)...)
		}
		if err != nil || ex["sinf"] != nil {
			return errInvalid
		}
		switch codec {
		case "avc1":
			if !validAVC(ex["avcC"]) {
				return errors.New("missing or invalid AVC configuration")
			}
			t.Codec = "h264"
		case "hvc1":
			if !validHEVC(ex["hvcC"]) {
				return errors.New("missing or invalid HEVC configuration")
			}
			t.Codec = "hevc"
		case "mp4v":
			if len(decoderConfig(ex["esds"], 0x20, 4)) == 0 {
				return errInvalid
			}
			t.Codec = "mpeg4"
		default:
			return fmt.Errorf("unsupported video sample entry %q", codec)
		}
		t.stsd = atom("stsd", b)
		return nil
	}
	if codec != "mp4a" || len(entry) < 28 {
		return errors.New("only AAC-LC audio is supported")
	}
	header := 28 + 16*int(be.Uint16(entry[8:]))
	if header > 44 || header > len(entry) {
		return errInvalid
	}
	ex, err := children(entry[header:])
	if err != nil || ex["sinf"] != nil {
		return errInvalid
	}
	esds := ex["esds"]
	if wave := ex["wave"]; wave != nil {
		w, err := children(wave)
		if err != nil || esds != nil || string(w["frma"]) != "mp4a" || w["sinf"] != nil {
			return errInvalid
		}
		esds = w["esds"]
	}
	// The sample entry often reports stereo for mono. AudioSpecificConfig
	// defines the channel configuration and actual sample rate.
	asc := decoderConfig(esds, 0x40, 5)
	if len(asc) < 2 || asc[0]>>3 != 2 {
		return errors.New("invalid or unsupported AAC profile")
	}
	index := int(be.Uint16(asc)>>7) & 15
	channels := int(asc[1]>>3) & 15
	rates := []int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	if index < 3 || index >= len(rates) || channels == 0 || channels > 7 {
		return errInvalid
	}
	if channels == 7 {
		channels = 8
	}
	t.Codec = "aac"
	t.Rate = rates[index]
	t.Channels = channels
	a := make([]byte, 28)
	be.PutUint16(a[6:], 1)
	be.PutUint16(a[16:], 2)
	be.PutUint16(a[18:], 16)
	be.PutUint16(a[24:], uint16(t.Rate))
	config := atom("esds", esds)
	if to == media.MOV {
		be.PutUint16(a[8:], 1)
		be.PutUint16(a[16:], uint16(channels))
		be.PutUint16(a[20:], 0xfffe)
		a = be.AppendUint32(a, 1024)
		a = append(a, make([]byte, 12)...)
		a[43] = 2
		config = atom("wave", atom("frma", []byte("mp4a")), atom("mp4a", make([]byte, 4)), config, atom("\x00\x00\x00\x00"))
	}
	t.stsd = atom("stsd", b[:8], atom("mp4a", a, config))
	return nil
}

func descriptor(b []byte, tag byte) []byte {
	if len(b) < 2 || b[0] != tag {
		return nil
	}
	n := 0
	for i := 1; i <= 4 && i < len(b); i++ {
		n = n*128 + int(b[i]&127)
		if b[i] < 128 {
			if n > len(b)-i-1 {
				return nil
			}
			return b[i+1 : i+1+n]
		}
	}
	return nil
}

func decoderConfig(esds []byte, object, kind byte) []byte {
	if len(esds) < 4 {
		return nil
	}
	es := descriptor(esds[4:], 3)
	if len(es) < 3 || es[2]&0xe0 != 0 {
		return nil
	}
	dc := descriptor(es[3:], 4)
	if len(dc) < 13 || dc[0] != object || dc[1]>>2 != kind {
		return nil
	}
	return descriptor(dc[13:], 5)
}

func validAVC(b []byte) bool {
	if len(b) < 7 || b[0] != 1 || b[4]&3 == 2 {
		return false
	}
	n := int(b[5] & 31)
	b = b[6:]
	for _, kind := range []byte{7, 8} {
		if kind == 8 {
			if len(b) == 0 {
				return false
			}
			n = int(b[0])
			b = b[1:]
		}
		if n == 0 {
			return false
		}
		for range n {
			if len(b) < 3 {
				return false
			}
			size := int(be.Uint16(b))
			if size < 2 || size > len(b)-2 || b[2]&31 != kind {
				return false
			}
			b = b[2+size:]
		}
	}
	return true
}

func validHEVC(b []byte) bool {
	if len(b) < 23 || b[0] != 1 {
		return false
	}
	arrays := int(b[22])
	b = b[23:]
	var found uint64
	for range arrays {
		if len(b) < 3 {
			return false
		}
		kind, n := b[0]&63, int(be.Uint16(b[1:]))
		b = b[3:]
		for range n {
			if len(b) < 4 {
				return false
			}
			size := int(be.Uint16(b))
			if size < 3 || size > len(b)-2 || (b[2]>>1)&63 != kind {
				return false
			}
			found |= 1 << kind
			b = b[2+size:]
		}
	}
	return len(b) == 0 && (found>>32)&7 == 7
}
