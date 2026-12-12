package nativewebp

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"math/bits"
)

var errVP8 = errors.New("webp: invalid VP8 bitstream")

func vp8Config(header []byte, remaining int) (image.Config, int, error) {
	tag := binary.LittleEndian.Uint32(header) & 0xffffff
	if tag&1 != 0 || (tag>>1)&7 > 3 || tag&16 == 0 {
		return image.Config{}, 0, errUnsupported
	}
	first := int(tag >> 5)
	if string(header[3:6]) != "\x9d\x01\x2a" || first < 2 || first >= remaining {
		return image.Config{}, 0, errVP8
	}
	w := int(binary.LittleEndian.Uint16(header[6:]))
	h := int(binary.LittleEndian.Uint16(header[8:]))
	if w >= maxSide || h >= maxSide { // display scaling
		return image.Config{}, 0, errUnsupported
	}
	if w == 0 || h == 0 || w*h > maxDecodePixels {
		return image.Config{}, 0, errDimensions
	}
	return image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}, first, nil
}

// A partition has an independent arithmetic coder. Keep an 8-bit range
// and compare against the high eight bits of the unconsumed code. Refill
// only on demand, never crossing into a different partition or RIFF pad.
type vp8Reader struct {
	src               io.ByteReader
	left              int
	span, code, valid uint
	err               error
}

func newVP8Reader(src io.ByteReader, n int) vp8Reader {
	return vp8Reader{src: src, left: n, span: 255}
}

func (r *vp8Reader) bit(prob byte) int {
	if r.valid < 8 {
		if r.err != nil {
			return 0
		}
		if r.left == 0 {
			r.err = io.ErrUnexpectedEOF
			return 0
		}
		v, err := r.src.ReadByte()
		if err != nil {
			r.err = err
			return 0
		}
		r.left--
		r.code = r.code<<8 | uint(v)
		r.valid += 8
	}
	cut := 1 + ((r.span - 1) * uint(prob) >> 8)
	boundary := cut << (r.valid - 8)
	bit := 0
	if r.code < boundary {
		r.span = cut
	} else {
		bit = 1
		r.span -= cut
		r.code -= boundary
	}
	shift := uint(bits.LeadingZeros8(byte(r.span)))
	r.span <<= shift
	r.valid -= shift
	return bit
}

func (r *vp8Reader) flag() bool { return r.bit(128) != 0 }

func (r *vp8Reader) uintN(n int) int {
	v := 0
	for range n {
		v = 2*v + r.bit(128)
	}
	return v
}

func (r *vp8Reader) optionalSigned(n int) int {
	if !r.flag() {
		return 0
	}
	v := r.uintN(n)
	if r.flag() {
		return -v
	}
	return v
}

type vp8Probabilities [4][8][3][11]byte

type quantizer struct{ dc, ac int }

type vp8Segment struct {
	y, y2, uv quantizer
	level     int
}

type vp8Frame struct {
	control               vp8Reader
	tokens                []vp8Reader
	prob                  vp8Probabilities
	segment               [4]vp8Segment
	segMap, skipEnabled   bool
	segProb               [3]byte
	skipProb              byte
	simple                bool
	sharpness, blockDelta int
}

func (f *vp8Frame) readHeader() error {
	r := &f.control
	if r.flag() { // reserved color space
		return errUnsupported
	}
	r.flag() // always clamp reconstructed samples
	var quant, level [4]int
	absolute := false
	if r.flag() {
		f.segMap = r.flag()
		if r.flag() {
			absolute = r.flag()
			for i := range quant {
				quant[i] = r.optionalSigned(7)
			}
			for i := range level {
				level[i] = r.optionalSigned(6)
			}
		}
		if f.segMap {
			for i := range f.segProb {
				f.segProb[i] = 255
				if r.flag() {
					f.segProb[i] = byte(r.uintN(8))
				}
			}
		}
	}

	f.simple = r.flag()
	baseLevel := r.uintN(6)
	f.sharpness = r.uintN(3)
	var intraDelta int
	if r.flag() && r.flag() {
		// Only INTRA_FRAME and B_PRED can occur in a key frame.
		for i := range 8 {
			d := r.optionalSigned(6)
			switch i {
			case 0:
				intraDelta = d
			case 4:
				f.blockDelta = d
			}
		}
	}
	f.tokens = make([]vp8Reader, 1<<r.uintN(2))
	baseQ := r.uintN(7)
	ydc, y2dc, y2ac := r.optionalSigned(4), r.optionalSigned(4), r.optionalSigned(4)
	uvdc, uvac := r.optionalSigned(4), r.optionalSigned(4)
	for i := range f.segment {
		q, l := quant[i], level[i]
		if !absolute {
			q += baseQ
			l += baseLevel
		}
		q = min(127, max(0, q))
		index := func(delta int) int { return min(127, max(0, q+delta)) }
		f.segment[i] = vp8Segment{
			y:     quantizer{vp8DC[index(ydc)], vp8AC[q]},
			y2:    quantizer{2 * vp8DC[index(y2dc)], max(8, 155*vp8AC[index(y2ac)]/100)},
			uv:    quantizer{min(132, vp8DC[index(uvdc)]), vp8AC[index(uvac)]},
			level: min(63, max(0, l)) + intraDelta,
		}
	}

	r.flag() // refresh entropy probabilities for subsequent frames
	f.prob = vp8DefaultProb
	for plane := range f.prob {
		for band := range f.prob[plane] {
			for ctx, tree := range vp8UpdateProb[plane][band] {
				for branch, chance := range tree {
					if r.bit(chance) != 0 {
						f.prob[plane][band][ctx][branch] = byte(r.uintN(8))
					}
				}
			}
		}
	}
	f.skipEnabled = r.flag()
	if f.skipEnabled {
		f.skipProb = byte(r.uintN(8))
	}
	return r.err
}

// Buffer only the partitions preceding the last token partition. The control
// partition is limited to 19 bits and each token size field to 24 bits. With
// one token partition (usual for WebP), all residual data is streamed.
func (f *vp8Frame) partitions(in *bufio.Reader, n, first int) error {
	control := make([]byte, first)
	if _, err := io.ReadFull(in, control); err != nil {
		return err
	}
	f.control = newVP8Reader(bytes.NewReader(control), first)
	if err := f.readHeader(); err != nil {
		return err
	}
	last := len(f.tokens) - 1
	n -= first + 3*last
	if n <= 0 {
		return errVP8
	}
	var sizes [7]int
	for i := range last {
		var b [4]byte
		if _, err := io.ReadFull(in, b[:3]); err != nil {
			return err
		}
		sizes[i] = int(binary.LittleEndian.Uint32(b[:]))
		n -= sizes[i]
		if n <= 0 {
			return errVP8
		}
	}
	for i := range last {
		data := make([]byte, sizes[i])
		if _, err := io.ReadFull(in, data); err != nil {
			return err
		}
		f.tokens[i] = newVP8Reader(bytes.NewReader(data), sizes[i])
	}
	f.tokens[last] = newVP8Reader(in, n)
	return nil
}

func decodeVP8(in *bufio.Reader, n, first int, cfg image.Config, dst *image.NRGBA) (*image.NRGBA, error) {
	var f vp8Frame
	if err := f.partitions(in, n, first); err != nil {
		return nil, err
	}
	cols, rows := blocks(cfg.Width, 4), blocks(cfg.Height, 4)
	planes := newPlanes(cols, rows)
	above := make([]vp8Context, cols)
	filters := make([]filterParams, rows*cols)
	for y := range rows {
		var left vp8Context
		tokens := &f.tokens[y%len(f.tokens)]
		for x := range cols {
			mb := f.macroblock(&above[x], &left)
			if f.control.err != nil {
				return nil, f.control.err
			}
			nonzero := mb.reconstruct(planes, x, y, &above[x], &left, tokens, &f.prob)
			if tokens.err != nil {
				return nil, tokens.err
			}
			level := mb.segment.level
			if mb.split {
				level += f.blockDelta
			}
			filters[y*cols+x] = makeFilter(level, f.sharpness, mb.split || nonzero)
		}
	}
	if _, err := in.Discard(f.tokens[len(f.tokens)-1].left); err != nil {
		return nil, err
	}
	planes.filter(cols, filters, f.simple)
	return planes.rgba(cfg.Width, cfg.Height, dst), nil
}
