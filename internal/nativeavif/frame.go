package nativeavif

import (
	"encoding/binary"
	"image"
	"math/bits"
)

// bitHeader writes AV1's MSB-first, uncompressed fields.
type bitHeader struct {
	data []byte
	n    int
}

func (h *bitHeader) put(value, n int) {
	for i := n - 1; i >= 0; i-- {
		if h.n%8 == 0 {
			h.data = append(h.data, 0)
		}
		h.data[len(h.data)-1] |= byte((value>>i)&1) << (7 - h.n%8)
		h.n++
	}
}

func sequence(w, h int, alpha bool) []byte {
	var b bitHeader
	b.put(flag(!alpha), 3) // High profile for RGB, Main for monochrome
	b.put(3, 2)            // still_picture, reduced_still_picture_header
	b.put(31, 5)           // maximum parameters level
	x, y := max(1, bits.Len(uint(w-1))), max(1, bits.Len(uint(h-1)))
	b.put(x-1, 4)
	b.put(y-1, 4)
	b.put(w-1, x)
	b.put(h-1, y)
	b.put(0, 7) // 64x64 superblocks, no optional tools, eight bits
	if alpha {
		b.put(5, 3) // monochrome, unspecified primaries, full range
	} else {
		b.put(1, 1)
		b.put(1, 8)  // BT.709
		b.put(13, 8) // sRGB transfer function
		b.put(0, 8)  // identity matrix
		b.put(0, 1)  // same deltas for U and V
	}
	b.put(0, 1) // no film grain
	b.put(1, 1) // trailing bit
	return b.data
}

func frameHeader(w, h int, alpha bool) []byte {
	var b bitHeader
	b.put(1, 4) // adaptive CDFs, no screen tools, no resize, uniform tile
	if w > 64 {
		b.put(0, 1)
	}
	if h > 64 {
		b.put(0, 1)
	}
	b.put(0, 9) // quantizer and Y DC delta
	if !alpha {
		b.put(0, 2)
	}
	b.put(0, 3) // no QM or segmentation, full transform set
	return b.data
}

func appendOBU(dst []byte, typ byte, body []byte) []byte {
	dst = append(dst, typ<<3|2)
	dst = binary.AppendUvarint(dst, uint64(len(body)))
	return append(dst, body...)
}

func encodeItem(img *image.NRGBA, w, h int, alpha bool) ([]byte, error) {
	enc := newWriter()
	if err := codeTile(enc, img, alpha); err != nil {
		return nil, err
	}
	frame := frameHeader(w, h, alpha)
	data := make([]byte, 0, len(enc.data)+32)
	data = appendOBU(data, 1, sequence(w, h, alpha))
	data = append(data, 6<<3|2)
	data = binary.AppendUvarint(data, uint64(len(frame)+len(enc.data)))
	data = append(data, frame...)
	return append(data, enc.data...), nil
}

// Only admit the supported header syntax. In particular, dimensions
// declared by ispe must match the sequence, and a second frame is illegal.
func parseItem(item []byte, w, h int, alpha bool, level int) (*entropy, error) {
	var seq, frame []byte
	for len(item) > 0 {
		header := item[0]
		if header&0x87 != 2 {
			return nil, errUnsupported
		}
		size, n := binary.Uvarint(item[1:])
		if n <= 0 || n > 8 || size > uint64(len(item)-1-n) {
			return nil, errInvalid
		}
		body := item[1+n : 1+n+int(size)]
		item = item[1+n+int(size):]
		switch header >> 3 {
		case 1:
			if seq != nil || len(body) == 0 {
				return nil, errInvalid
			}
			seq = body
		case 6:
			if seq == nil || frame != nil || len(body) == 0 {
				return nil, errInvalid
			}
			frame = body
		default:
			return nil, errUnsupported
		}
	}
	if seq == nil || frame == nil {
		return nil, errInvalid
	}
	return headers(seq, frame, w, h, alpha, level)
}

// read returns -1 for a truncated field.
func (b *bitHeader) read(n int) int {
	if b.n+n > len(b.data)*8 {
		return -1
	}
	v := 0
	for range n {
		v = v*2 + int((b.data[b.n/8]>>(7-b.n%8))&1)
		b.n++
	}
	return v
}

func headers(seq, frame []byte, w, h int, alpha bool, level int) (*entropy, error) {
	b := bitHeader{data: seq}
	if b.read(3) != flag(!alpha) || b.read(2) != 3 || b.read(5) != level {
		return nil, errUnsupported
	}
	x, y := b.read(4)+1, b.read(4)+1
	if x == 0 || y == 0 || b.read(x)+1 != w || b.read(y)+1 != h {
		return nil, errInvalid
	}
	if b.read(1) != 0 {
		return nil, errUnsupported
	} // 128x128 superblocks
	filter := b.read(1) == 1
	b.read(1) // intra edge filtering doesn't apply to DC
	if b.read(1) != 0 {
		return nil, errUnsupported
	} // super-resolution
	b.read(2) // CDEF and restoration are disabled for lossless frames
	if b.read(1) != 0 {
		return nil, errUnsupported
	}
	if alpha {
		if b.read(3) != 5 {
			return nil, errUnsupported
		}
	} else {
		if b.read(1) != 1 || b.read(24) != 0x010d00 || b.read(1) != 0 {
			return nil, errUnsupported
		}
	}
	if b.read(2) != 1 || b.read((-b.n)&7) != 0 || b.n != len(seq)*8 {
		return nil, errInvalid
	}

	b = bitHeader{data: frame}
	adaptive := b.read(1) == 0
	if b.read(3) != 1 {
		return nil, errUnsupported
	}
	if w > 64 && b.read(1) != 0 || h > 64 && b.read(1) != 0 {
		return nil, errUnsupported
	}
	if b.read(11+2*flag(!alpha)) != 0 {
		return nil, errUnsupported
	}
	b.read(1) // reduced_tx_set does not affect Walsh-Hadamard transforms
	if b.read((-b.n)&7) != 0 || b.n >= len(frame)*8 {
		return nil, errInvalid
	}
	e := newReader(frame[b.n/8:])
	e.adaptive, e.filter = adaptive, filter
	return e, nil
}
