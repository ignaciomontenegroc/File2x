package nativewebp

// Each entry summarizes the last blocks encountered in a row or column.
// The Y2 context persists across macroblocks with 4x4 prediction, which
// do not have a Y2 block (RFC 6386 section 13.3).
type vp8Context struct {
	mode [4]byte
	y2   int
	nz   [8]int // four Y, two U, two V
}

type macroblock struct {
	segment     *vp8Segment
	split, skip bool
	luma        [16]byte
	chroma      byte
}

func (f *vp8Frame) macroblock(top, left *vp8Context) macroblock {
	r := &f.control
	id := 0
	if f.segMap {
		group := r.bit(f.segProb[0])
		id = group*2 + r.bit(f.segProb[group+1])
	}
	m := macroblock{segment: &f.segment[id]}
	m.skip = f.skipEnabled && r.bit(f.skipProb) != 0
	m.split = r.bit(145) == 0
	if m.split {
		for i := range m.luma {
			x, y := i%4, i/4
			mode := r.intra4(&vp8ModeProb[top.mode[x]][left.mode[y]])
			m.luma[i], top.mode[x], left.mode[y] = mode, mode, mode
		}
	} else {
		mode := byte(dcMode)
		if r.bit(156) == 0 {
			if r.bit(163) != 0 {
				mode = vertical
			}
		} else if r.flag() {
			mode = trueMotion
		} else {
			mode = horizontal
		}
		m.luma[0] = mode
		for i := range 4 {
			top.mode[i], left.mode[i] = mode, mode
		}
	}
	switch {
	case r.bit(142) == 0:
		m.chroma = dcMode
	case r.bit(114) == 0:
		m.chroma = vertical
	case r.bit(183) == 0:
		m.chroma = horizontal
	default:
		m.chroma = trueMotion
	}
	return m
}

func (r *vp8Reader) intra4(p *[9]byte) byte {
	switch {
	case r.bit(p[0]) == 0:
		return dcMode
	case r.bit(p[1]) == 0:
		return trueMotion
	case r.bit(p[2]) == 0:
		return vertical
	case r.bit(p[3]) == 0:
		if r.bit(p[4]) == 0 {
			return horizontal
		}
		if r.bit(p[5]) == 0 {
			return rightDown
		}
		return verticalRight
	case r.bit(p[6]) == 0:
		return leftDown
	case r.bit(p[7]) == 0:
		return verticalLeft
	case r.bit(p[8]) == 0:
		return horizontalDown
	default:
		return horizontalUp
	}
}

var magnitudeBits = [...][]byte{
	{159},
	{165, 145},
	{173, 148, 140},
	{176, 155, 140, 135},
	{180, 157, 141, 134, 130},
	{254, 254, 243, 230, 196, 177, 153, 140, 133, 130, 129},
}

func (r *vp8Reader) magnitude(p *[11]byte) int {
	if r.bit(p[2]) == 0 {
		return 1
	}
	if r.bit(p[3]) == 0 {
		if r.bit(p[4]) == 0 {
			return 2
		}
		return 3 + r.bit(p[5])
	}
	var category int
	if r.bit(p[6]) == 0 {
		category = r.bit(p[7])
	} else {
		pair := r.bit(p[8])
		category = 2 + 2*pair + r.bit(p[9+pair])
	}
	v := 0
	for _, chance := range magnitudeBits[category] {
		v = v*2 + r.bit(chance)
	}
	return v + 3 + (2 << category)
}

var vp8Bands = [16]byte{0, 1, 2, 3, 6, 4, 5, 6, 6, 6, 6, 6, 6, 6, 6, 7}
var vp8Zigzag = [16]byte{0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15}

type residual [16]int

func (r *vp8Reader) coefficients(out *residual, prob *vp8Probabilities, plane, context int, q quantizer) int {
	first := 0
	if plane == 0 { // DC supplied by the inverse Walsh transform
		first = 1
	}
	nz := 0
	for k := first; k < 16; k++ {
		p := &prob[plane][vp8Bands[k]][context]
		// A zero token promises a later nonzero, so omit the EOB branch.
		if (k == first || context != 0) && r.bit(p[0]) == 0 {
			break
		}
		if r.bit(p[1]) == 0 {
			if k == 15 && r.err == nil {
				r.err = errVP8
			}
			context = 0
			continue
		}
		nz = 1
		v := r.magnitude(p)
		context = min(2, v)
		if r.flag() {
			v = -v
		}
		scale := q.ac
		if k == 0 {
			scale = q.dc
		}
		out[vp8Zigzag[k]] = int(int16(v * scale))
	}
	return nz
}

// Apply each one-dimensional transform to columns and transpose, so the
// second pass operates on the other axis. VP8 specifies signed 16-bit
// intermediates and different rounding constants for Walsh and DCT.
func (a *residual) inverse(walsh bool) {
	var b residual
	for pass := range 2 {
		for i := range 4 {
			x, y, z, w := a[i], a[i+4], a[i+8], a[i+12]
			var row [4]int
			if walsh {
				row = [4]int{x + y + z + w, x + y - z - w, x - y - z + w, x - y + z - w}
			} else {
				// sqrt(2) times cosine and sine of pi/8 in Q16.
				cos := func(v int) int { return v + (v * 20091 >> 16) }
				sin := func(v int) int { return v * 35468 >> 16 }
				even, odd := cos(y)+sin(w), sin(y)-cos(w)
				row = [4]int{x + z + even, x - z + odd, x - z - odd, x + z - even}
			}
			for j, v := range row {
				if pass == 1 {
					if walsh {
						v = (v + 3) >> 3
					} else {
						v = (v + 4) >> 3
					}
				}
				b[4*i+j] = int(int16(v))
			}
		}
		*a = b
	}
}

// Reconstruct in prediction order. A 4x4 luma predictor can read an
// immediately preceding block, including its just-decoded residual.
func (m *macroblock) reconstruct(planes vp8Planes, mx, my int, top, left *vp8Context, r *vp8Reader, prob *vp8Probabilities) bool {
	var dc residual
	anyNZ := false
	if !m.split {
		nz := 0
		if !m.skip {
			nz = r.coefficients(&dc, prob, 1, top.y2+left.y2, m.segment.y2)
			if nz != 0 {
				dc.inverse(true)
				anyNZ = true
			}
		}
		top.y2, left.y2 = nz, nz
	}
	base := 0
	for channel, p := range planes {
		size, plane, mode, q := 8, 2, m.chroma, m.segment.uv
		if channel == 0 {
			size, plane, mode, q = 16, 0, m.luma[0], m.segment.y
			if m.split {
				plane = 3
			}
		}
		if plane != 3 {
			p.predict(mx*size, my*size, size, mode)
		}
		side := size / 4
		for i := range side * side {
			bx, by := i%side, i/side
			x, y := mx*size+bx*4, my*size+by*4
			var block residual
			if plane == 3 {
				p.predict(x, y, 4, m.luma[i])
			} else if plane == 0 {
				block[0] = dc[i]
			}
			nz := 0
			if !m.skip {
				nz = r.coefficients(&block, prob, plane, top.nz[base+bx]+left.nz[base+by], q)
			}
			top.nz[base+bx], left.nz[base+by] = nz, nz
			if nz != 0 || block[0] != 0 {
				anyNZ = true
				block.inverse(false)
				for k, v := range block {
					j := (y+k/4)*p.stride + x + k%4
					p.pix[j] = clipByte(int(p.pix[j]) + v)
				}
			}
		}
		base += side
	}
	return anyNZ
}
