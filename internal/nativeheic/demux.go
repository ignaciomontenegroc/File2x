package nativeheic

import (
	"bytes"
	"encoding/binary"
)

// Parse only bounded slices. Offset arithmetic on untrusted 64-bit
// extents stays unsigned until both ends are known to fit.
type cursor struct {
	data []byte
	bad  bool
}

func (c *cursor) take(n int) []byte {
	if n < 0 || n > len(c.data) || c.bad {
		c.bad = true
		return nil
	}
	p := c.data[:n]
	c.data = c.data[n:]
	return p
}

func (c *cursor) number(n int) uint64 {
	if n > 8 {
		c.bad = true
		return 0
	}
	var v uint64
	for _, b := range c.take(n) {
		v = v<<8 | uint64(b)
	}
	return v
}

func (c *cursor) done() bool { return !c.bad && len(c.data) == 0 }

type atom struct {
	kind  string
	body  []byte
	start int
}

type atoms []atom

func boxes(data []byte) (atoms, error) {
	var result atoms
	c := cursor{data: data}
	for !c.done() {
		if len(result) >= 1024 {
			return nil, errInvalid
		}
		size, header := c.number(4), uint64(8)
		kind := string(c.take(4))
		switch size {
		case 1:
			size, header = c.number(8), 16
		case 0:
			size = uint64(len(c.data)) + header
		}
		if c.bad || size < header || size-header > uint64(len(c.data)) {
			return nil, errInvalid
		}
		start := len(data) - len(c.data)
		result = append(result, atom{kind, c.take(int(size - header)), start})
	}
	return result, nil
}

// A missing or ambiguous required box is an error at its point of use.
func (a atoms) one(kind string) []byte {
	var body []byte
	for _, b := range a {
		if b.kind == kind {
			if body != nil {
				return nil
			}
			body = b.body
		}
	}
	return body
}

type picture struct {
	w, h           int // ispe dimensions, before applying clap
	width, height  int
	config, sample []byte
	fullRange      bool
}

func demux(data []byte) (picture, error) {
	var pic picture
	top, err := boxes(data)
	if err != nil {
		return pic, err
	}
	typ := top.one("ftyp")
	if len(typ) < 12 || len(typ)%4 != 0 {
		return pic, errInvalid
	}
	compatible := false
	for i := 0; i < len(typ); i += 4 {
		if i == 4 {
			continue
		}
		switch string(typ[i : i+4]) {
		case "heic", "heix", "mif1":
			compatible = true
		}
	}
	if !compatible {
		return pic, errUnsupported
	}
	m := top.one("meta")
	if len(m) < 4 || binary.BigEndian.Uint32(m) != 0 {
		return pic, errInvalid
	}
	meta, err := boxes(m[4:])
	if err != nil {
		return pic, err
	}
	hdlr := meta.one("hdlr")
	if len(hdlr) < 24 || string(hdlr[8:12]) != "pict" {
		return pic, errInvalid
	}
	pitm := cursor{data: meta.one("pitm")}
	version := pitm.number(4)
	if version != 0 && version != 1<<24 {
		return pic, errUnsupported
	}
	id := pitm.number(2 + 2*int(version>>24))
	if !pitm.done() || id == 0 {
		return pic, errInvalid
	}
	if err = checkItem(meta.one("iinf"), id); err != nil {
		return pic, err
	}
	if err = pic.readProperties(meta.one("iprp"), id); err != nil {
		return pic, err
	}
	pic.sample, err = locate(meta.one("iloc"), id, top, meta)
	return pic, err
}

func checkItem(data []byte, id uint64) error {
	c := cursor{data: data}
	v := c.number(4)
	if v != 0 && v != 1<<24 {
		return errUnsupported
	}
	count := c.number(2 + 2*int(v>>24))
	entries, err := boxes(c.data)
	if c.bad || err != nil || count != uint64(len(entries)) || count == 0 {
		return errInvalid
	}
	// Additional image items can carry alpha, tiling, or alternate
	// renderings. Don't silently discard them.
	if count != 1 {
		return errUnsupported
	}
	e := cursor{data: entries.one("infe")}
	version := e.number(4)
	if version != 2<<24 && version != 3<<24 {
		return errUnsupported
	}
	if e.number(2+2*int((version>>24)-2)) != id {
		return errInvalid
	}
	if e.number(2) != 0 || string(e.take(4)) != "hvc1" {
		return errUnsupported
	}
	if e.bad || bytes.IndexByte(e.data, 0) < 0 {
		return errInvalid
	}
	return nil
}

func locate(data []byte, id uint64, top, meta atoms) ([]byte, error) {
	c := cursor{data: data}
	v := c.number(1)
	if v > 2 || c.number(3) != 0 {
		return nil, errUnsupported
	}
	sizes := c.number(2)
	offsetN, lengthN, baseN, indexN := int(sizes>>12), int(sizes>>8&15), int(sizes>>4&15), int(sizes&15)
	for _, n := range []int{offsetN, lengthN, baseN, indexN} {
		if n != 0 && n != 4 && n != 8 {
			return nil, errInvalid
		}
	}
	if v == 0 && indexN != 0 {
		return nil, errInvalid
	}
	idN := 2
	if v == 2 {
		idN = 4
	}
	if c.number(idN) != 1 || c.number(idN) != id {
		return nil, errInvalid
	}
	method := uint64(0)
	if v != 0 {
		method = c.number(2)
	}
	if c.number(2) != 0 || method > 1 {
		return nil, errUnsupported
	}
	base := c.number(baseN)
	if c.number(2) != 1 {
		return nil, errUnsupported
	}
	c.number(indexN)
	offset, length := c.number(offsetN), c.number(lengthN)
	if !c.done() || base > maxFileSize || offset > maxFileSize {
		return nil, errInvalid
	}
	start := base + offset
	var payload []byte
	if method == 1 {
		payload = meta.one("idat")
	} else {
		for _, b := range top {
			if b.kind == "mdat" && start >= uint64(b.start) && start < uint64(b.start+len(b.body)) {
				start -= uint64(b.start)
				payload = b.body
				break
			}
		}
	}
	if start >= uint64(len(payload)) || length == 0 || length > uint64(len(payload))-start {
		return nil, errInvalid
	}
	return payload[start : start+length], nil
}

func (p *picture) readProperties(data []byte, id uint64) error {
	iprp, err := boxes(data)
	if err != nil {
		return err
	}
	props, err := boxes(iprp.one("ipco"))
	if err != nil {
		return err
	}
	c := cursor{data: iprp.one("ipma")}
	v, flags := c.number(1), c.number(3)
	if v > 1 || flags > 1 {
		return errUnsupported
	}
	if c.number(4) != 1 || c.number(2+2*int(v)) != id {
		return errInvalid
	}
	seen := make(map[string]bool)
	var crop []byte
	for n := c.number(1); n > 0; n-- {
		value := c.number(1 + int(flags))
		mask := uint64(0x80) << (8 * flags)
		index := value & (mask - 1)
		if index == 0 || index > uint64(len(props)) {
			return errInvalid
		}
		b := props[index-1]
		if seen[b.kind] {
			return errInvalid
		}
		seen[b.kind] = true
		switch b.kind {
		case "hvcC":
			p.config = b.body
		case "ispe":
			s := cursor{data: b.body}
			if s.number(4) != 0 {
				return errUnsupported
			}
			p.w, p.h = int(s.number(4)), int(s.number(4))
			if !s.done() || !validSize(p.w, p.h) {
				return errDimensions
			}
		case "clap":
			crop = b.body
		case "pixi":
			if !bytes.Equal(b.body, []byte{0, 0, 0, 0, 3, 8, 8, 8}) {
				return errUnsupported
			}
		case "colr":
			if len(b.body) != 11 || string(b.body[:4]) != "nclx" || b.body[10] != 0x80 ||
				(binary.BigEndian.Uint16(b.body[8:]) != 6 && binary.BigEndian.Uint16(b.body[8:]) != 5) {
				return errUnsupported
			}
			p.fullRange = true
		case "irot", "imir", "auxC":
			return errUnsupported
		default:
			if value&mask != 0 {
				return errUnsupported
			}
		}
	}
	if !c.done() || len(p.config) < 23 || p.w == 0 {
		return errInvalid
	}
	p.width, p.height = p.w, p.h
	if crop != nil {
		if len(crop) != 32 {
			return errInvalid
		}
		p.width, err = aperture(crop, crop[16:], p.w)
		if err != nil {
			return err
		}
		p.height, err = aperture(crop[8:], crop[24:], p.h)
		if err != nil {
			return err
		}
	}
	return nil
}

// Support integral crops anchored at the top left. Offsets are signed
// fractions relative to the centre of the uncropped image.
func aperture(size, offset []byte, full int) (int, error) {
	num, den := binary.BigEndian.Uint32(size), binary.BigEndian.Uint32(size[4:])
	shift := int64(int32(binary.BigEndian.Uint32(offset)))
	scale := int64(binary.BigEndian.Uint32(offset[4:]))
	if den == 0 || scale == 0 || num == 0 || num%den != 0 || num/den > uint32(full) {
		return 0, errInvalid
	}
	n := int(num / den)
	if shift*2 != int64(n-full)*scale {
		return 0, errUnsupported
	}
	return n, nil
}
