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
	rotation       int
}

func demux(data []byte) (layout, error) {
	var pic layout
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
	all := items{}
	if err = all.readItems(meta.one("iinf")); err != nil {
		return pic, err
	}
	if err = all.locations(meta.one("iloc"), top, meta); err != nil {
		return pic, err
	}
	if err = all.properties(meta.one("iprp")); err != nil {
		return pic, err
	}
	if err = all.references(meta.one("iref")); err != nil {
		return pic, err
	}
	return all.primary(id)
}

type item struct {
	kind   string
	sample []byte
	props  atoms
	inputs []uint64
}
type items map[uint64]*item

func (all items) readItems(data []byte) error {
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
	for _, entry := range entries {
		if entry.kind != "infe" {
			return errInvalid
		}
		e := cursor{data: entry.body}
		version, flags := e.number(1), e.number(3)
		if version < 2 || version > 3 || flags > 1 {
			return errUnsupported
		}
		id := e.number(2 + 2*int(version-2))
		if id == 0 || all[id] != nil {
			return errInvalid
		}
		if e.number(2) != 0 {
			return errUnsupported
		}
		kind := string(e.take(4))
		if e.bad || bytes.IndexByte(e.data, 0) < 0 {
			return errInvalid
		}
		all[id] = &item{kind: kind}
	}
	return nil
}

func (all items) locations(data []byte, top, meta atoms) error {
	c := cursor{data: data}
	v := c.number(1)
	if v > 2 || c.number(3) != 0 {
		return errUnsupported
	}
	sizes := c.number(2)
	offsetN, lengthN, baseN, indexN := int(sizes>>12), int(sizes>>8&15), int(sizes>>4&15), int(sizes&15)
	for _, n := range []int{offsetN, lengthN, baseN, indexN} {
		if n != 0 && n != 4 && n != 8 {
			return errInvalid
		}
	}
	if v == 0 && indexN != 0 {
		return errInvalid
	}
	idN := 2
	if v == 2 {
		idN = 4
	}
	if c.number(idN) != uint64(len(all)) {
		return errInvalid
	}
	for range all {
		it := all[c.number(idN)]
		if it == nil || it.sample != nil {
			return errInvalid
		}
		method := uint64(0)
		if v != 0 {
			method = c.number(2)
		}
		if c.number(2) != 0 || method > 1 {
			return errUnsupported
		}
		base := c.number(baseN)
		if c.number(2) != 1 {
			return errUnsupported
		}
		c.number(indexN)
		offset, length := c.number(offsetN), c.number(lengthN)
		if c.bad || base > maxFileSize || offset > maxFileSize {
			return errInvalid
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
			return errInvalid
		}
		it.sample = payload[start : start+length]
	}
	if !c.done() {
		return errInvalid
	}
	return nil
}

func (all items) properties(data []byte) error {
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
	count := c.number(4)
	if count > uint64(len(all)) {
		return errInvalid
	}
	for range count {
		it := all[c.number(2+2*int(v))]
		if it == nil || it.props != nil {
			return errInvalid
		}
		it.props = atoms{}
		for n := c.number(1); n > 0; n-- {
			value := c.number(1 + int(flags))
			mask := uint64(0x80) << (8 * flags)
			index := value & (mask - 1)
			if index == 0 || index > uint64(len(props)) {
				return errInvalid
			}
			b := props[index-1]
			if value&mask != 0 {
				switch b.kind {
				case "ispe", "irot", "hvcC", "clap", "pixi", "colr", "auxC":
				default:
					return errUnsupported
				}
			}
			it.props = append(it.props, b)
		}
	}
	if !c.done() {
		return errInvalid
	}
	return nil
}

func (p *picture) readProperties(it *item) error {
	p.sample = it.sample
	seen := make(map[string]bool)
	var crop []byte
	for _, b := range it.props {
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
			if len(b.body) >= 132 && (string(b.body[:4]) == "prof" || string(b.body[:4]) == "rICC") && string(b.body[20:24]) == "RGB " {
				continue
			}
			if len(b.body) != 11 || string(b.body[:4]) != "nclx" || b.body[10] != 0x80 ||
				(binary.BigEndian.Uint16(b.body[8:]) != 6 && binary.BigEndian.Uint16(b.body[8:]) != 5) {
				return errUnsupported
			}
			p.fullRange = true
		case "irot":
			if len(b.body) != 1 || b.body[0] > 3 {
				return errInvalid
			}
			p.rotation = int(b.body[0])
		case "imir", "auxC":
			return errUnsupported
		}
	}
	if it.kind == "grid" && (crop != nil || p.config != nil) {
		return errUnsupported
	}
	if it.kind == "hvc1" && (len(p.config) < 23 || len(p.config) > 65536) || p.w == 0 {
		return errInvalid
	}
	p.width, p.height = p.w, p.h
	if crop != nil {
		var err error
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
