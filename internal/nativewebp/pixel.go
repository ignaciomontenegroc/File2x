package nativewebp

// A raster uses the byte order of image.NRGBA. Packed palette indices can
// expand in place, and decoded pixels need no second full-size allocation.
type raster []byte

type pixel struct{ r, g, b, a byte }

func (p pixel) argb() uint32 {
	return uint32(p.a)<<24 | uint32(p.r)<<16 | uint32(p.g)<<8 | uint32(p.b)
}

func (p pixel) add(q pixel) pixel {
	return pixel{p.r + q.r, p.g + q.g, p.b + q.b, p.a + q.a}
}

func (p pixel) sub(q pixel) pixel {
	return pixel{p.r - q.r, p.g - q.g, p.b - q.b, p.a - q.a}
}

func (s raster) at(i int) pixel {
	b := s[4*i : 4*i+4]
	return pixel{b[0], b[1], b[2], b[3]}
}

func (s raster) put(i int, p pixel) {
	b := s[4*i : 4*i+4]
	b[0], b[1], b[2], b[3] = p.r, p.g, p.b, p.a
}
