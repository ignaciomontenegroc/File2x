package nativewebp

import "image"

// Numeric order is the index in the 4x4 mode probability table.
const (
	dcMode = iota
	trueMotion
	vertical
	horizontal
	leftDown
	rightDown
	verticalRight
	verticalLeft
	horizontalDown
	horizontalUp
)

type vp8Plane struct {
	pix    []byte
	stride int
}

type vp8Planes [3]vp8Plane

func newPlanes(cols, rows int) vp8Planes {
	var planes vp8Planes
	for i := range planes {
		size := 8
		if i == 0 {
			size = 16
		}
		planes[i] = vp8Plane{make([]byte, cols*rows*size*size), cols * size}
	}
	return planes
}

func clipByte(v int) byte { return byte(min(255, max(0, v))) }

// The edge is a continuous line of samples around the top-left corner,
// indexed upward from the bottom of the left column, then to the right.
const corner = 17

type predictionEdge [35]int

func (e *predictionEdge) smooth(i int) int {
	return (e[corner+i-1] + 2*e[corner+i] + e[corner+i+1] + 2) >> 2
}

func (e *predictionEdge) midpoint(i, j int) int {
	return (e[corner+i] + e[corner+j] + 1) >> 1
}

// The shallow diagonals advance by half a sample per row (or column).
// Swap axes and reverse the edge for their horizontal counterparts.
func (e *predictionEdge) diagonal(x, y int, mode byte) int {
	step := 1
	if mode == horizontalUp || mode == horizontalDown {
		x, y, step = y, x, -1
	}
	if mode == verticalRight || mode == horizontalDown {
		d := 2*x - y
		switch {
		case d < 0:
			return e.smooth(step * (d + 1))
		case d%2 == 1:
			return e.smooth(step * ((d + 1) / 2))
		default:
			return e.midpoint(step*(d/2), step*(d/2+1))
		}
	}
	d := 2*x + y
	if mode == horizontalUp && d >= 6 {
		return e[corner-4]
	}
	if d >= 8 { // last two vertical-left predictors, RFC 6386 section 12.3
		return e.smooth(d - 2)
	}
	if d%2 == 1 {
		return e.smooth(step * (2 + d/2))
	}
	return e.midpoint(step*(1+d/2), step*(2+d/2))
}

func (p vp8Plane) predict(x, y, size int, mode byte) {
	var edge predictionEdge
	origin := y*p.stride + x
	edge[corner] = 127
	if y > 0 {
		edge[corner] = 129
		if x > 0 {
			edge[corner] = int(p.pix[origin-p.stride-1])
		}
	}
	total, count := 0, 0
	for i := range size {
		a, l := 127, 129
		if y > 0 {
			a = int(p.pix[origin-p.stride+i])
		}
		if x > 0 {
			l = int(p.pix[origin-1+i*p.stride])
		}
		edge[corner+1+i], edge[corner-1-i] = a, l
		if size == 4 || y > 0 {
			total += a
			count++
		}
		if size == 4 || x > 0 {
			total += l
			count++
		}
	}
	dc := 128
	if count != 0 {
		dc = (total + count/2) / count
	}
	if size == 4 {
		// The right-hand blocks of a macroblock share the top row's
		// extension. The next macroblock has not yet been reconstructed.
		row := y - 1
		if x%16 == 12 {
			row = y/16*16 - 1
		}
		for i := 4; i < 8; i++ {
			v := 127
			if row >= 0 {
				v = int(p.pix[row*p.stride+min(x+i, p.stride-1)])
			}
			edge[corner+1+i] = v
		}
		edge[corner-5], edge[corner+9] = edge[corner-4], edge[corner+8]
	}
	for j := range size {
		for i := range size {
			v := dc
			switch mode {
			case dcMode:
			case trueMotion:
				v = edge[corner+1+i] + edge[corner-1-j] - edge[corner]
			case vertical:
				v = edge[corner+1+i]
				if size == 4 {
					v = edge.smooth(i + 1)
				}
			case horizontal:
				v = edge[corner-1-j]
				if size == 4 {
					v = edge.smooth(-1 - j)
				}
			case leftDown:
				v = edge.smooth(2 + i + j)
			case rightDown:
				v = edge.smooth(i - j)
			default:
				v = edge.diagonal(i, j, mode)
			}
			p.pix[origin+j*p.stride+i] = clipByte(v)
		}
	}
}

// Centered 4:2:0 chroma. Bilinear interpolation at a quarter-sample
// offset on both axes gives weights 9:3:3:1. Extend the visible edges,
// excluding any padding in the last row or column of macroblocks.
func (p vp8Plane) chroma(x, x1, y, y1 int) int {
	a, b := y*p.stride, y1*p.stride
	return (9*int(p.pix[a+x]) + 3*(int(p.pix[a+x1])+int(p.pix[b+x])) + int(p.pix[b+x1]) + 8) / 16
}

func neighbor(i, length int) int {
	return min((length-1)/2, max(0, i/2+2*(i%2)-1))
}

func (p vp8Planes) rgba(w, h int, dst *image.NRGBA) *image.NRGBA {
	hasAlpha := dst != nil
	if !hasAlpha {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	for y := range h {
		y1 := neighbor(y, h)
		for x := range w {
			x1 := neighbor(x, w)
			u := p[1].chroma(x/2, x1, y/2, y1)
			v := p[2].chroma(x/2, x1, y/2, y1)
			// Limited-range BT.601 to RGB, with six fractional bits
			// after each product. The offsets include rounding.
			l := int(p[0].pix[y*p[0].stride+x]) * 19077 >> 8
			i := y*dst.Stride + 4*x
			dst.Pix[i] = clipByte((l + (v * 26149 >> 8) - 14234) >> 6)
			dst.Pix[i+1] = clipByte((l - (u * 6419 >> 8) - (v * 13320 >> 8) + 8708) >> 6)
			dst.Pix[i+2] = clipByte((l + (u * 33050 >> 8) - 17685) >> 6)
			if !hasAlpha {
				dst.Pix[i+3] = 255
			}
		}
	}
	return dst
}
