package nativeavif

import "math/bits"

type block [16]int

// The lifting steps are reversible even for odd and negative residuals.
// AV1 lossless dequantization multiplies by four, exactly cancelling the
// two-bit shift in the first inverse Walsh-Hadamard pass.
func (b *block) transform(forward bool) {
	for pass := 0; pass < 2; pass++ {
		stride, pitch := 1, 4
		if (pass == 0) == forward {
			stride, pitch = 4, 1
		}
		for j := 0; j < 4; j++ {
			i := j * pitch
			p, q, r, s := b[i], b[i+stride], b[i+2*stride], b[i+3*stride]
			if forward {
				u, v := p+q, s-r
				h := (u - v) >> 1
				p, q, r, s = u-h+r, h-r, v+h-q, h-q
			} else {
				u, v := p+q, r-s
				h := (u - v) >> 1
				p, q, r, s = u-h+s, h-s, h-q, v+h-q
			}
			b[i], b[i+stride], b[i+2*stride], b[i+3*stride] = p, q, r, s
		}
	}
}

func flag(v bool) int {
	if v {
		return 1
	}
	return 0
}
func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// The 4x4 scan guarantees that the right, lower and lower-right
// neighbours have already been coded in the reverse magnitude pass.
func (b *block) contexts(i int) (base, br int) {
	x, y := i%4, i/4
	a, c, d := 0, 0, 0
	if x < 3 {
		a = b[i+1]
	}
	if y < 3 {
		c = b[i+4]
	}
	if x < 3 && y < 3 {
		d = b[i+5]
	}
	br = min((a+c+d+1)>>1, 6)
	if i == 0 {
		return 0, br
	}
	br += 7
	if x >= 2 || y >= 2 {
		br += 7
	}
	sum := min(a, 3) + min(c, 3) + min(d, 3)
	if x < 2 {
		sum += min(b[i+2], 3)
	}
	if y < 2 {
		sum += min(b[i+8], 3)
	}
	base = 1 + min((sum+1)>>1, 4)
	if x+y > 1 {
		base += 5
	}
	if x+y > 3 {
		base += 5
	}
	return base, br
}

type neighbour struct {
	level int
	sign  int
}

func (e *entropy) endOfBlock(pt, end int) int {
	p := 0
	if end > 0 {
		p = bits.Len(uint(end - 1))
	}
	p = e.symbol(&e.eobCDF[pt], p)
	if p < 2 {
		return p + 1
	}
	start := 1 + (1 << (p - 1))
	v := end - start
	extra := e.symbol(&e.extraCDF[pt][p-2], (v>>(p-2))&1)
	for i := p - 3; i >= 0; i-- {
		extra = extra*2 + e.bit((v>>i)&1)
	}
	return start + extra
}

func (e *entropy) golomb(v int) int {
	// A valid lossless 8-bit residual fits comfortably in this range.
	n := bits.Len(uint(max(1, v))) - 1
	k := 0
	for e.bit(flag(k == n)) == 0 {
		k++
		if k > 14 || e.err != nil {
			e.err = errInvalid
			return 0
		}
	}
	value := 1
	for i := k - 1; i >= 0; i-- {
		value = value*2 + e.bit((v>>i)&1)
	}
	return value
}

// coefficients sends the end of block, capped magnitudes in reverse
// scan order, then signs and Golomb extensions in forward scan order.
func (e *entropy) coefficients(b *block, pt int, above, left neighbour, large bool) neighbour {
	end := 0
	if e.writing {
		end = 16
		for end > 0 && b[scan[end-1]] == 0 {
			end--
		}
	}
	zctx := 0
	if pt != 0 {
		zctx = 7 + 3*flag(large) + flag(above.level > 0) + flag(left.level > 0)
	} else if large {
		lo, hi := min(above.level, left.level), max(above.level, left.level)
		switch {
		case hi == 0:
			zctx = 1
		case lo == 0:
			zctx = 2 + flag(hi > 3)
		default:
			zctx = 4 + flag(hi > 3) + flag(lo > 3)
		}
	}
	if e.symbol(&e.zeroCDF[zctx], flag(end == 0)) == 1 || e.err != nil {
		return neighbour{}
	}
	end = e.endOfBlock(pt, end)
	var levels block
	for k := end - 1; k >= 0; k-- {
		i := scan[k]
		base, br := levels.contexts(i)
		v := abs(b[i])
		var level int
		if k == end-1 {
			ctx := flag(k > 0) + flag(k > 2) + flag(k > 4)
			level = 1 + e.symbol(&e.lastCDF[pt][ctx], min(v, 3)-1)
		} else {
			level = e.symbol(&e.baseCDF[pt][base], min(v, 3))
		}
		if level == 3 {
			for level < 15 {
				d := e.symbol(&e.rangeCDF[pt][br], min(v-level, 3))
				level += d
				if d < 3 {
					break
				}
			}
		}
		levels[i] = level
	}
	sum := 0
	for _, i := range scan[:end] {
		level := levels[i]
		if level == 0 {
			continue
		}
		negative := flag(b[i] < 0)
		if i == 0 {
			sign := above.sign + left.sign
			ctx := flag(sign < 0) + 2*flag(sign > 0)
			negative = e.symbol(&e.signCDF[pt][ctx], negative)
		} else {
			negative = e.bit(negative)
		}
		if level == 15 {
			level = 14 + e.golomb(abs(b[i])-14)
		}
		sum += level
		b[i] = level * (1 - 2*negative)
	}
	return neighbour{min(sum, 63), flag(b[0] > 0) - flag(b[0] < 0)}
}
