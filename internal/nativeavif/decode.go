package nativeavif

import (
	"bytes"
	"image"
	"image/color"
	"io"
)

func init() {
	image.RegisterFormat("avif", "????ftypavif", Decode, DecodeConfig)
}

// DecodeConfig validates the still-image container and AV1 headers without
// allocating a raster. It does not decode the entropy-coded tile.
func DecodeConfig(r io.Reader) (image.Config, error) {
	s, err := readStill(r)
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{ColorModel: color.NRGBAModel, Width: s.w, Height: s.h}, nil
}

// Decode reads a single 8-bit lossless AVIF in the supported subset.
func Decode(r io.Reader) (image.Image, error) {
	s, err := readStill(r)
	if err != nil {
		return nil, err
	}
	img := padded(s.w, s.h)
	if err = codeTile(s.rgb, img, false); err != nil {
		return nil, err
	}
	if s.alpha != nil {
		if err = codeTile(s.alpha, img, true); err != nil {
			return nil, err
		}
	} else {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	img.Rect = image.Rect(0, 0, s.w, s.h)
	return img, nil
}

type still struct {
	w, h       int
	rgb, alpha *entropy
}

type bmffBox struct {
	name string
	body []byte
}

func boxes(data []byte) ([]bmffBox, error) {
	var result []bmffBox
	for len(data) > 0 {
		if len(data) < 8 || len(result) >= 64 {
			return nil, errInvalid
		}
		n := int(be.Uint32(data))
		if n < 8 || n > len(data) {
			return nil, errInvalid
		}
		result = append(result, bmffBox{string(data[4:8]), data[8:n]})
		data = data[n:]
	}
	return result, nil
}

// At container levels with unique box types, reject duplicates rather
// than letting different readers disagree about the primary image.
func children(data []byte) (map[string][]byte, error) {
	list, err := boxes(data)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte)
	for _, b := range list {
		if b.name == "free" || b.name == "skip" {
			continue
		}
		if _, exists := out[b.name]; exists {
			return nil, errInvalid
		}
		out[b.name] = b.body
	}
	return out, nil
}

func readStill(r io.Reader) (still, error) {
	var s still
	if r == nil {
		return s, errInvalid
	}
	data, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return s, err
	}
	if len(data) > maxFileSize {
		return s, errTooLarge
	}
	if len(data) < 16 || string(data[4:8]) != "ftyp" {
		return s, errInvalid
	}
	top, err := children(data)
	if err != nil {
		return s, err
	}
	ftyp, meta, mdat := top["ftyp"], top["meta"], top["mdat"]
	if len(ftyp) < 12 || len(ftyp)%4 != 0 || len(meta) < 4 || be.Uint32(meta) != 0 || len(mdat) == 0 {
		return s, errInvalid
	}
	if string(ftyp[:4]) != "avif" || top["moov"] != nil {
		return s, errUnsupported
	}
	// Slices retain their original capacity, so this is the offset of
	// the first media byte regardless of where the meta box is placed.
	start := cap(data) - cap(mdat)
	m, err := children(meta[4:])
	if err != nil {
		return s, err
	}
	hdlr, pitm := m["hdlr"], m["pitm"]
	if len(hdlr) < 24 || string(hdlr[8:12]) != "pict" || len(pitm) != 6 || be.Uint32(pitm) != 0 {
		return s, errInvalid
	}
	primary := be.Uint16(pitm[4:])
	items, err := locations(m["iloc"], mdat, start)
	if err != nil {
		return s, err
	}
	if items[primary] == nil {
		return s, errInvalid
	}
	if err = checkInfo(m["iinf"], items); err != nil {
		return s, err
	}
	var aux uint16
	if len(items) == 2 {
		ref := m["iref"]
		if len(ref) != 18 || be.Uint32(ref) != 0 || be.Uint32(ref[4:]) != 14 || string(ref[8:12]) != "auxl" || be.Uint16(ref[14:]) != 1 || be.Uint16(ref[16:]) != primary {
			return s, errUnsupported
		}
		aux = be.Uint16(ref[12:])
		if aux == primary || items[aux] == nil {
			return s, errInvalid
		}
	} else if m["iref"] != nil {
		return s, errUnsupported
	}
	props, err := properties(m["iprp"], items)
	if err != nil {
		return s, err
	}
	for id, body := range items {
		alpha := id == aux
		p := props[id]
		ispe := p["ispe"]
		if len(ispe) != 12 || be.Uint32(ispe) != 0 {
			return s, errInvalid
		}
		w, h := int(be.Uint32(ispe[4:])), int(be.Uint32(ispe[8:]))
		if err = dimensions(w, h); err != nil {
			return s, err
		}
		if s.w != 0 && (s.w != w || s.h != h) {
			return s, errInvalid
		}
		s.w, s.h = w, h
		cfg := p["av1C"]
		want := av1C(alpha)
		if len(cfg) != 4 || cfg[0] != want[0] || cfg[1]>>5 != want[1]>>5 || !bytes.Equal(cfg[2:], want[2:]) {
			return s, errUnsupported
		}
		pixi := []byte{0, 0, 0, 0, 3, 8, 8, 8}
		if alpha {
			pixi = []byte{0, 0, 0, 0, 1, 8}
			if !bytes.Equal(p["auxC"], append(u32(0), alphaURN...)) {
				return s, errUnsupported
			}
		} else if p["auxC"] != nil {
			return s, errUnsupported
		}
		if p["pixi"] != nil && !bytes.Equal(p["pixi"], pixi) {
			return s, errUnsupported
		}
		if colr := p["colr"]; colr != nil && !bytes.Equal(colr, []byte("nclx\x00\x01\x00\x0d\x00\x00\x80")) && !bytes.Equal(colr, []byte("nclx\x00\x02\x00\x02\x00\x00\x80")) {
			return s, errUnsupported
		}
		tile, err := parseItem(body, w, h, alpha, int(cfg[1]&31))
		if err != nil {
			return s, err
		}
		if alpha {
			s.alpha = tile
		} else {
			s.rgb = tile
		}
	}
	return s, nil
}

// Only local, single-extent items in mdat are supported. An iloc entry
// must never alias metadata, a second item or an external data reference.
func locations(loc, mdat []byte, start int) (map[uint16][]byte, error) {
	if len(loc) < 8 || be.Uint32(loc) != 0 || be.Uint16(loc[4:]) != 0x4400 {
		return nil, errUnsupported
	}
	n := int(be.Uint16(loc[6:]))
	if n < 1 || n > 2 || len(loc) != 8+14*n {
		return nil, errInvalid
	}
	items := make(map[uint16][]byte)
	lo, hi := 0, 0
	for p := loc[8:]; len(p) > 0; p = p[14:] {
		id := be.Uint16(p)
		if id == 0 || items[id] != nil || be.Uint32(p[2:]) != 1 {
			return nil, errInvalid
		}
		offset, size := be.Uint32(p[6:]), be.Uint32(p[10:])
		if offset < uint32(start) || size == 0 || uint64(offset)+uint64(size) > uint64(start+len(mdat)) {
			return nil, errInvalid
		}
		left := int(offset) - start
		right := left + int(size)
		if left < hi && right > lo {
			return nil, errInvalid
		}
		lo, hi = left, right
		items[id] = mdat[left:right]
	}
	return items, nil
}

func checkInfo(info []byte, items map[uint16][]byte) error {
	if len(info) < 6 || be.Uint32(info) != 0 || int(be.Uint16(info[4:])) != len(items) {
		return errInvalid
	}
	entries, err := boxes(info[6:])
	if err != nil || len(entries) != len(items) {
		return errInvalid
	}
	seen := make(map[uint16]bool)
	for _, entry := range entries {
		p := entry.body
		if entry.name != "infe" || len(p) < 13 || p[0] != 2 || be.Uint16(p[6:]) != 0 || string(p[8:12]) != "av01" || p[len(p)-1] != 0 {
			return errUnsupported
		}
		id := be.Uint16(p[4:])
		if seen[id] || items[id] == nil {
			return errInvalid
		}
		seen[id] = true
	}
	return nil
}

func properties(data []byte, items map[uint16][]byte) (map[uint16]map[string][]byte, error) {
	children, err := children(data)
	if err != nil {
		return nil, err
	}
	props, err := boxes(children["ipco"])
	if err != nil {
		return nil, err
	}
	p := children["ipma"]
	if len(p) < 8 || be.Uint32(p) != 0 || int(be.Uint32(p[4:])) != len(items) {
		return nil, errInvalid
	}
	p = p[8:]
	byID := make(map[uint16]map[string][]byte)
	for range len(items) {
		if len(p) < 3 {
			return nil, errInvalid
		}
		id, count := be.Uint16(p), int(p[2])
		if items[id] == nil || byID[id] != nil || count > len(p)-3 {
			return nil, errInvalid
		}
		m := make(map[string][]byte)
		for _, v := range p[3 : 3+count] {
			idx := int(v&127) - 1
			if idx < 0 || idx >= len(props) {
				return nil, errInvalid
			}
			prop := props[idx]
			if m[prop.name] != nil {
				return nil, errInvalid
			}
			switch prop.name {
			case "ispe", "av1C", "pixi", "colr", "auxC":
			default:
				return nil, errUnsupported
			}
			m[prop.name] = prop.body
		}
		byID[id] = m
		p = p[3+count:]
	}
	if len(p) != 0 {
		return nil, errInvalid
	}
	return byID, nil
}
