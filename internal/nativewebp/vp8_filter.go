package nativewebp

// The loop filter is a second raster pass. Prediction must see unfiltered
// samples, and a sample can be modified by more than one edge, so both
// the macroblock order and the order of the edges matter (RFC 6386 §15).
type filterParams struct {
	limit, interior, variance int
	inner                     bool
}

func makeFilter(level, sharpness int, inner bool) filterParams {
	if level <= 0 {
		return filterParams{}
	}
	level = min(63, level)
	f := filterParams{interior: level, inner: inner}
	if sharpness > 0 {
		f.interior >>= 1
		if sharpness > 4 {
			f.interior >>= 1
		}
		f.interior = max(1, min(9-sharpness, f.interior))
	}
	f.limit = 2*level + f.interior
	switch {
	case level >= 40:
		f.variance = 2
	case level >= 15:
		f.variance = 1
	}
	return f
}

func (planes vp8Planes) filter(cols int, params []filterParams, simple bool) {
	for i, f := range params {
		if f.limit == 0 {
			continue
		}
		mx, my := i%cols, i/cols
		for channel, p := range planes {
			size := 16
			if channel != 0 {
				if simple {
					break
				}
				size = 8
			}
			start := (my*p.stride + mx) * size
			for axis := range 2 {
				before, along, across := mx, p.stride, 1
				if axis != 0 {
					before, along, across = my, 1, p.stride
				}
				if before != 0 {
					f.edge(p.pix, start, size, along, across, simple, true)
				}
				if f.inner {
					for k := 4; k < size; k += 4 {
						f.edge(p.pix, start+k*across, size, along, across, simple, false)
					}
				}
			}
		}
	}
}

func signedByte(x int) int { return min(127, max(-128, x)) }

// q is the index immediately after the edge. Negative multiples of d
// reach the pixels on the preceding side, and positive ones the next.
func (f filterParams) edge(p []byte, start, size, along, d int, simple, outer bool) {
	limit := f.limit
	if outer {
		limit += 4
	}
	for i := range size {
		q := start + i*along
		a, b, c, e := p[q-2*d], p[q-d], p[q], p[q+d]
		if 2*difference(b, c)+difference(a, e)/2 > limit {
			continue
		}
		high := simple
		if !simple {
			t := max(difference(a, b), difference(c, e))
			if t > f.interior ||
				difference(a, p[q-3*d]) > f.interior || difference(p[q-3*d], p[q-4*d]) > f.interior ||
				difference(e, p[q+2*d]) > f.interior || difference(p[q+2*d], p[q+3*d]) > f.interior {
				continue
			}
			high = t > f.variance
		}
		delta := 3 * (int(c) - int(b))
		if high || outer {
			delta += signedByte(int(a) - int(e))
		}
		delta = signedByte(delta)
		if outer && !high {
			for k, scale := range [...]int{27, 18, 9} {
				adjust := (scale*delta + 63) >> 7
				u, v := q-(k+1)*d, q+k*d
				p[u] = clipByte(int(p[u]) + adjust)
				p[v] = clipByte(int(p[v]) - adjust)
			}
			continue
		}
		right := signedByte(delta+4) >> 3
		p[q-d] = clipByte(int(b) + (signedByte(delta+3) >> 3))
		p[q] = clipByte(int(c) - right)
		if !high {
			half := (right + 1) >> 1
			p[q-2*d] = clipByte(int(a) + half)
			p[q+d] = clipByte(int(e) - half)
		}
	}
}
