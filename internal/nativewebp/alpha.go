package nativewebp

import (
	"bufio"
	"image"
)

// ALPH uses the VP8X canvas dimensions. Compressed alpha is a headerless
// VP8L image whose green channel holds the prediction residuals (RFC 9649
// section 2.7.1.2). Reuse that raster as the final RGBA destination.
func readAlpha(in *bufio.Reader, n, w, h int, pixels bool) (*image.NRGBA, int, error) {
	flags, err := in.ReadByte()
	if err != nil {
		return nil, 0, err
	}
	n--
	compression, filter := flags&3, (flags>>2)&3
	if compression > 1 || (flags>>4)&3 > 1 {
		return nil, 0, errUnsupported
	}
	if compression == 0 && n != w*h {
		return nil, 0, errContainer
	}
	if !pixels {
		return nil, n, nil
	}
	var dst *image.NRGBA
	if compression == 1 {
		b := bitReader{in: in, left: n}
		dst, err = b.decode(w, h)
		if err != nil {
			return nil, 0, err
		}
		n = b.left
	} else {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
		n = 0
	}
	p := dst.Pix
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*dst.Stride + 4*x + 3
			a := p[i-2]
			if compression == 0 {
				if a, err = in.ReadByte(); err != nil {
					return nil, 0, err
				}
			}
			switch {
			case filter == 0 || i == 3:
			case y == 0 || (filter == 1 && x > 0):
				a += p[i-4]
			case x == 0 || filter == 2:
				a += p[i-dst.Stride]
			default:
				a += gradient(p[i-4], p[i-dst.Stride], p[i-dst.Stride-4])
			}
			p[i] = a
		}
	}
	return dst, n, nil
}
