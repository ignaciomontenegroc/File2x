package vp8encode

// A 4x4 block in raster order. The forward transforms use the scale of the
// VP8 inverse transforms so that a flat residual of r has DCT DC value 8*r.
type block [16]int

// One dimension of the cosine transform, scaled by 512. The odd rows
// use sqrt(2) times the cosine and sine of pi/8, in fixed point.
func cosine(a, b, c, d int) (int, int, int, int) {
	s, t := a+d, b+c
	u, v := a-d, b-c
	return (s + t) * 512, 669*u + 277*v, (s - t) * 512, 277*u - 669*v
}

func (b *block) dct() {
	for i := 0; i < 16; i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = cosine(b[i], b[i+1], b[i+2], b[i+3])
	}
	for i := range 4 {
		a, c, d, e := cosine(b[i], b[i+4], b[i+8], b[i+12])
		// Undo the two 9-bit scales and divide by two.
		b[i] = (a + 1<<18) >> 19
		b[i+4] = (c + 1<<18) >> 19
		b[i+8] = (d + 1<<18) >> 19
		b[i+12] = (e + 1<<18) >> 19
	}
}

// Match the decoder's rounding at each multiplication and between passes.
// These reconstructed pixels feed the next intra prediction.
func inverseCosine(a, b, c, d int) (int, int, int, int) {
	even, odd := a+c, a-c
	u := (b * 85627 >> 16) + (d * 35468 >> 16)
	v := (b * 35468 >> 16) - (d * 85627 >> 16)
	return even + u, odd + v, odd - v, even - u
}

func (b *block) idct() {
	for i := range 4 {
		b[i], b[i+4], b[i+8], b[i+12] = inverseCosine(b[i], b[i+4], b[i+8], b[i+12])
	}
	for i := 0; i < 16; i += 4 {
		a, c, d, e := inverseCosine(b[i], b[i+1], b[i+2], b[i+3])
		b[i] = (a + 4) >> 3
		b[i+1] = (c + 4) >> 3
		b[i+2] = (d + 4) >> 3
		b[i+3] = (e + 4) >> 3
	}
}

func hadamard(a, b, c, d int) (int, int, int, int) {
	return a + b + c + d, a + b - c - d, a - b - c + d, a - b + c - d
}

// The sixteen luma DC values of an intra-16x16 macroblock receive a second
// transform. The Walsh-Hadamard basis is symmetric, only the scale changes.
func (b *block) wht(inverse bool) {
	for i := range 4 {
		b[i], b[i+4], b[i+8], b[i+12] = hadamard(b[i], b[i+4], b[i+8], b[i+12])
	}
	for i := 0; i < 16; i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = hadamard(b[i], b[i+1], b[i+2], b[i+3])
	}
	for i, v := range b {
		if inverse {
			b[i] = (v + 3) >> 3
		} else {
			b[i] = (v + 1) >> 1
		}
	}
}

type steps struct {
	dc, ac int
}

func quantizers(q int) [3]steps {
	d, a := dcStep[q], acStep[q]
	return [3]steps{
		yAC:    {0, a},
		yDC:    {2 * d, max(8, a*155/100)},
		chroma: {min(132, d), a},
	}
}

// Emit quantized coefficients and leave the block in the dequantized
// state used for reconstruction. A zero DC step preserves the Y2 result.
func (p *partition) residual(b *block, kind int, q steps, top, left *int) {
	var levels block
	step := q.dc
	for i, v := range b {
		if step != 0 && v != 0 {
			level := (max(v, -v) + step/2) / step
			if v < 0 {
				level = -level
			}
			levels[i] = level
			b[i] = level * step
		}
		step = q.ac
	}
	p.coefficients(&levels, kind, top, left)
}
