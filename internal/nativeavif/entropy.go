package nativeavif

import "math/bits"

// AV1 section 8.2. A tile uses a 15-bit normalized arithmetic interval.
// We measure code points from the bottom of the interval. A CDF omits
// the implicit endpoint (32768).
type entropy struct {
	models
	adaptive, filter  bool
	writing           bool
	data              []byte
	width, value, pos int
	err               error
}

func newWriter() *entropy {
	return &entropy{models: defaults, adaptive: true, writing: true, width: 32768}
}

func newReader(tile []byte) *entropy {
	e := &entropy{models: defaults, width: 32768, data: tile}
	e.value = e.read(15)
	return e
}

func (e *entropy) read(n int) int {
	if n == 0 {
		return 0
	}
	index := e.pos >> 3
	shift := 24 - (e.pos & 7) - n
	e.pos += n
	buf := 0
	if index+2 < len(e.data) {
		buf = int(e.data[index])<<16 | int(e.data[index+1])<<8 | int(e.data[index+2])
	} else {
		for i := 0; i < 3; i++ {
			buf <<= 8
			if index+i < len(e.data) {
				buf |= int(e.data[index+i])
			}
		}
		if e.pos > len(e.data)*8+14 {
			e.err = errInvalid
		}
	}
	return (buf >> shift) & ((1 << n) - 1)
}

func (e *entropy) emit(v int) {
	carry := v >> 8
	for i := len(e.data) - 1; carry > 0 && i >= 0; i-- {
		carry += int(e.data[i])
		e.data[i] = byte(carry)
		carry >>= 8
	}
	e.data = append(e.data, byte(v))
}

func (e *entropy) boundary(cdf []int, i int) int {
	if i == 0 {
		return 0
	}
	if i > len(cdf) {
		return e.width
	}
	return e.width - (((e.width >> 8) * ((32768 - cdf[i-1]) >> 6)) >> 1) - 4*(len(cdf)+1-i)
}

// code writes want or reads the actual symbol, using the same interval
// calculation for both directions.
func (e *entropy) code(cdf []int, want int) int {
	if e.err != nil {
		return 0
	}
	s := want
	if !e.writing {
		s = 0
		for s < len(cdf) && e.value >= e.boundary(cdf, s+1) {
			s++
		}
	}
	lo, hi := e.boundary(cdf, s), e.boundary(cdf, s+1)
	n := 16 - bits.Len(uint(hi-lo))
	e.width = (hi - lo) << n
	if e.writing {
		acc := uint64(e.value+lo) << n
		e.pos += n
		for e.pos >= 8 {
			e.pos -= 8
			shift := 15 + e.pos
			e.emit(int(acc >> shift))
			acc &= (1 << shift) - 1
		}
		e.value = int(acc)
	} else {
		e.value = ((e.value - lo) << n) | e.read(n)
	}
	return s
}

type distribution struct {
	values   [13]int
	n, count int
}

func dist(values ...int) distribution {
	var d distribution
	d.n = copy(d.values[:], values)
	return d
}

// Probability adaptation belongs to a tile. Each tile starts with a
// private copy of the normative defaults, including one counter per CDF.
func (e *entropy) symbol(d *distribution, want int) int {
	values := d.values[:d.n]
	s := e.code(values, want)
	if e.adaptive {
		rate := 4 + flag(d.n >= 3) + flag(d.count > 15) + flag(d.count > 31)
		for i, v := range values {
			if i < s {
				values[i] -= v >> rate
			} else {
				values[i] += (32768 - v) >> rate
			}
		}
		d.count = min(d.count+1, 32)
	}
	return s
}

func (e *entropy) bit(v int) int { return e.code([]int{16384}, v) }

func (e *entropy) expect(cdf *distribution, want int) {
	if e.symbol(cdf, want) != want && e.err == nil {
		e.err = errUnsupported
	}
}

func (e *entropy) finish() error {
	if e.err != nil {
		return e.err
	}
	if e.writing {
		// Pick the first code point in the final interval whose suffix is
		// a trailing one and then zeros. Width is always at least 32768.
		prefix := (e.value + 16383) >> 15
		e.emit((prefix*2 + 1) << (7 - e.pos))
	} else {
		pos := e.pos - 15
		if pos < 0 || pos/8 >= len(e.data) {
			return errInvalid
		}
		mask := byte(128 >> (pos & 7))
		if e.data[pos/8]&(2*mask-1) != mask {
			return errInvalid
		}
		for _, v := range e.data[pos/8+1:] {
			if v != 0 {
				return errInvalid
			}
		}
	}
	return nil
}
