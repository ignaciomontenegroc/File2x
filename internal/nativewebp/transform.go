package nativewebp

const (
	predictor = iota
	colorTransform
	subtractGreen
	indexing
)

type transform struct {
	kind, width int
	shift       uint
	data        raster
}

func blocks(n int, shift uint) int {
	return 1 + ((n - 1) >> shift)
}

func (b *bitReader) transform(kind, w, h int) (transform, error) {
	t := transform{kind: kind, width: w}
	var err error
	switch kind {
	case predictor, colorTransform:
		t.shift = uint(2 + b.read(3))
		t.data, err = b.raster(blocks(w, t.shift), blocks(h, t.shift), 0)
		if kind == predictor {
			for i := 1; i < len(t.data); i += 4 {
				if t.data[i] > 13 {
					return t, errInvalid
				}
			}
		}
	case indexing:
		size := 1 + b.read(8)
		t.data, err = b.raster(size, 1, 0)
		for i := 1; i < len(t.data)/4; i++ {
			t.data.put(i, t.data.at(i).add(t.data.at(i-1)))
		}
		switch {
		case size <= 2:
			t.shift = 3
		case size <= 4:
			t.shift = 2
		case size <= 16:
			t.shift = 1
		}
	}
	return t, err
}

func (t transform) inverse(s raster, h int) {
	w := t.width
	cols := blocks(w, t.shift)
	switch t.kind {
	case indexing:
		// Work backwards so the unpacked row never destroys unread bytes.
		n := 8 >> t.shift
		mask := 1<<n - 1
		for y := h - 1; y >= 0; y-- {
			for x := w - 1; x >= 0; x-- {
				packed := s.at(y*cols + (x >> t.shift)).g
				index := int(packed) >> (x * n % 8) & mask
				var p pixel // out-of-range indices mean transparent black
				if index < len(t.data)/4 {
					p = t.data.at(index)
				}
				s.put(y*w+x, p)
			}
		}
	case subtractGreen:
		for i := 0; i < 4*w*h; i += 4 {
			s[i] += s[i+1]
			s[i+2] += s[i+1]
		}
	case predictor, colorTransform:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := y*w + x
				block := t.data.at((y>>t.shift)*cols + (x >> t.shift))
				p := s.at(i)
				if t.kind == predictor {
					p = p.add(prediction(s, i, w, block.g))
				} else {
					p.r += delta(block.b, p.g)
					p.b += delta(block.g, p.g) + delta(block.r, p.r)
				}
				s.put(i, p)
			}
		}
	}
}

func delta(factor, channel byte) byte {
	return byte(int(int8(factor)) * int(int8(channel)) >> 5)
}

func avg(x, y byte) byte {
	return byte((int(x) + int(y)) / 2)
}

func average(x, y pixel) pixel {
	return pixel{avg(x.r, y.r), avg(x.g, y.g), avg(x.b, y.b), avg(x.a, y.a)}
}

func difference(x, y byte) int {
	return int(max(x, y) - min(x, y))
}

func manhattan(x, y pixel) int {
	return difference(x.r, y.r) + difference(x.g, y.g) + difference(x.b, y.b) + difference(x.a, y.a)
}

func gradient(left, top, corner byte) byte {
	return byte(min(255, max(0, int(left)+int(top)-int(corner))))
}

func half(mid, corner byte) byte {
	return byte(min(255, max(0, int(mid)+(int(mid)-int(corner))/2)))
}

func prediction(s raster, i, w int, mode byte) pixel {
	if i == 0 {
		return pixel{a: 255}
	}
	if i < w {
		return s.at(i - 1)
	}
	if i%w == 0 {
		return s.at(i - w)
	}
	// On the right edge the top-right address wraps to this row's first
	// pixel, as required by the predictor transform.
	l, t, c, r := s.at(i-1), s.at(i-w), s.at(i-w-1), s.at(i-w+1)
	switch mode {
	case 0:
		return pixel{a: 255}
	case 1:
		return l
	case 2:
		return t
	case 3:
		return r
	case 4:
		return c
	case 5:
		return average(average(l, r), t)
	case 6:
		return average(l, c)
	case 7:
		return average(l, t)
	case 8:
		return average(c, t)
	case 9:
		return average(t, r)
	case 10:
		return average(average(l, c), average(t, r))
	case 11:
		if manhattan(t, c) < manhattan(l, c) {
			return l
		}
		return t
	case 12:
		return pixel{gradient(l.r, t.r, c.r), gradient(l.g, t.g, c.g), gradient(l.b, t.b, c.b), gradient(l.a, t.a, c.a)}
	default: // mode 13
		m := average(l, t)
		return pixel{half(m.r, c.r), half(m.g, c.g), half(m.b, c.b), half(m.a, c.a)}
	}
}
