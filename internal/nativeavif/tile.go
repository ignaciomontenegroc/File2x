package nativeavif

import "image"

// AV1 identity matrix order is G, B, R. The optional fourth channel
// travels in its own monochrome auxiliary item.
var channel = [...]int{1, 2, 0, 3}

type edge struct {
	planes [4]neighbour
	skip   bool
	size   int
}

type tile struct {
	*entropy
	img         *image.NRGBA
	above, left []edge
	first, last int
}

func codeTile(e *entropy, img *image.NRGBA, alpha bool) error {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	t := tile{e, img, make([]edge, w/4), make([]edge, h/4), 0, 3}
	if alpha {
		t.first, t.last = 3, 4
	}
	for y := 0; y < h; y += 64 {
		for x := 0; x < w; x += 64 {
			t.split(x, y, 3)
			if e.err != nil {
				return e.err
			}
		}
	}
	return e.finish()
}

// The encoder splits down to 4x4. The decoder also accepts larger square
// prediction blocks with 4x4 residuals. At a clipped edge the
// standard collapses the partition alphabet to two or even one choice.
func (t *tile) split(x, y, depth int) {
	w, h := t.img.Rect.Dx(), t.img.Rect.Dy()
	if x >= w || y >= h || t.err != nil {
		return
	}
	if depth < 0 {
		t.intra(x, y, 0)
		return
	}
	half := 4 << depth
	ctx := flag(y > 0 && t.above[x/4].size < 2*half) + 2*flag(x > 0 && t.left[y/4].size < 2*half)
	part := &t.partitionCDF[depth][ctx]
	c := part.values
	cols, rows := x+half < w, y+half < h
	switch {
	case rows && cols:
		switch t.symbol(part, 3) {
		case 0:
			t.intra(x, y, depth+1)
			return
		case 3:
		default:
			t.err = errUnsupported
			return
		}
	case cols:
		if t.code([]int{c[1] - c[4] + c[5] - c[7] + c[8]}, 1) != 1 {
			t.err = errUnsupported
			return
		}
	case rows:
		if t.code([]int{32768 - (c[1] - c[0]) - (c[6] - c[2]) - (c[8] - c[7])}, 1) != 1 {
			t.err = errUnsupported
			return
		}
	}
	t.split(x, y, depth-1)
	t.split(x+half, y, depth-1)
	t.split(x, y+half, depth-1)
	t.split(x+half, y+half, depth-1)
}

func (t *tile) intra(x, y, log int) {
	size := 4 << log
	ctx := flag(t.above[x/4].skip) + flag(t.left[y/4].skip)
	skip := t.symbol(&t.skipCDF[ctx], 0) != 0
	t.expect(&t.yModeCDF, 0)
	if t.first == 0 {
		if log == 0 {
			t.expect(&t.uvModeCDF, 0)
		} else {
			t.expect(&t.uvLargeCDF, 0)
		}
	}
	if t.filter && log <= 3 {
		t.expect(&t.filterCDF[log], 0)
	}
	for p := t.first; p < t.last && t.err == nil; p++ {
		for j := y; j < min(y+size, t.img.Rect.Dy()); j += 4 {
			for i := x; i < min(x+size, t.img.Rect.Dx()); i += 4 {
				if t.err != nil {
					return
				}
				a, l := &t.above[i/4], &t.left[j/4]
				a.size, l.size = size, size
				a.skip, l.skip = skip, skip
				n := t.residual(i, j, p, skip, log > 0, a.planes[p], l.planes[p])
				a.planes[p], l.planes[p] = n, n
			}
		}
	}
}

func (t *tile) residual(x, y, p int, skip, large bool, a, l neighbour) neighbour {
	var out neighbour
	start := t.img.PixOffset(x, y) + channel[p]
	pix, stride := t.img.Pix, t.img.Stride
	sum, n := 0, 0
	if y > 0 {
		for i := range 4 {
			sum += int(pix[start-stride+4*i])
		}
		n += 4
	}
	if x > 0 {
		for i := range 4 {
			sum += int(pix[start-4+stride*i])
		}
		n += 4
	}
	dc := 128
	if n != 0 {
		dc = (sum + n/2) / n
	}
	var b block
	if t.writing {
		for i := range b {
			b[i] = int(pix[start+(i/4)*stride+(i%4)*4]) - dc
		}
		b.transform(true)
	}
	if !skip {
		out = t.coefficients(&b, flag(p == 1 || p == 2), a, l, large)
	}
	if !t.writing {
		b.transform(false)
		for i, v := range b {
			if v+dc < 0 || v+dc > 255 {
				t.err = errInvalid
				return out
			}
			pix[start+(i/4)*stride+(i%4)*4] = byte(v + dc)
		}
	}
	return out
}
