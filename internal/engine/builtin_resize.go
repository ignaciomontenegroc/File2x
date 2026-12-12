package engine

import (
	"context"
	"image"
	"image/color"
	"math"
)

type filterSpan struct {
	first   int
	weights []float64
}

func lanczos(x float64) float64 {
	if x == 0 {
		return 1
	}
	if x <= -3 || x >= 3 {
		return 0
	}
	p := math.Pi * x
	return 3 * math.Sin(p) * math.Sin(p/3) / (p * p)
}

// Widen the filter when reducing the number of samples so small details
// contribute to the result instead of aliasing. Normalize again at the edges.
func spans(src, dst int) []filterSpan {
	scale := float64(src) / float64(dst)
	width := max(1.0, scale)
	out := make([]filterSpan, dst)
	for i := range out {
		center := (float64(i)+.5)*scale - .5
		first := max(0, int(math.Ceil(center-3*width)))
		last := min(src-1, int(math.Floor(center+3*width)))
		weights := make([]float64, last-first+1)
		sum := 0.0
		for j := range weights {
			weights[j] = lanczos((float64(j+first) - center) / width)
			sum += weights[j]
		}
		for j := range weights {
			weights[j] /= sum
		}
		out[i] = filterSpan{first, weights}
	}
	return out
}

var linearTable = func() (lut [256]float64) {
	for i := range lut {
		s := float64(i) / 255
		if s <= 0.04045 {
			lut[i] = s / 12.92
		} else {
			lut[i] = math.Pow((s+.055)/1.055, 2.4)
		}
	}
	return
}()

func toSRGB(v float64) uint8 {
	v = max(0.0, min(1.0, v))
	if v <= .0031308 {
		return uint8(math.Round(255 * 12.92 * v))
	}
	return uint8(math.Round(255 * (1.055*math.Pow(v, 1/2.4) - .055)))
}

// Filter linear-light colors premultiplied by coverage. Transparent pixels
// cannot tint their neighbors. Horizontal rows are reused while upsampling,
// and extreme downsampling uses a fixed number of scratch rows.
func resizeImage(ctx context.Context, src image.Image, w, h int) (image.Image, error) {
	if err := checkPixels(w, h); err != nil {
		return nil, err
	}
	b := src.Bounds()
	xFilter, yFilter := spans(b.Dx(), w), spans(b.Dy(), h)
	type pixel struct{ r, g, b, a float64 }
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	acc := make([]pixel, w)
	source := make([]pixel, b.Dx())
	type line struct {
		row  int
		data []pixel
	}
	cache := make([]line, 8)
	for i := range cache {
		cache[i] = line{-1, make([]pixel, w)}
	}
	for y, ys := range yFilter {
		clear(acc)
		for i, wy := range ys.weights {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			sy := ys.first + i
			slot := &cache[sy%len(cache)]
			if slot.row != sy {
				for x := range source {
					c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+sy)).(color.NRGBA)
					a := float64(c.A) / 255
					source[x] = pixel{linearTable[c.R] * a, linearTable[c.G] * a, linearTable[c.B] * a, a}
				}
				for x, xs := range xFilter {
					var p pixel
					for j, wx := range xs.weights {
						c := source[xs.first+j]
						p.r += wx * c.r
						p.g += wx * c.g
						p.b += wx * c.b
						p.a += wx * c.a
					}
					slot.data[x] = p
				}
				slot.row = sy
			}
			for x, c := range slot.data {
				p := &acc[x]
				p.r += wy * c.r
				p.g += wy * c.g
				p.b += wy * c.b
				p.a += wy * c.a
			}
		}
		for x, p := range acc {
			if p.a > 0 {
				dst.SetNRGBA(x, y, color.NRGBA{toSRGB(p.r / p.a), toSRGB(p.g / p.a), toSRGB(p.b / p.a), uint8(math.Round(255 * min(1.0, p.a)))})
			}
		}
	}
	return dst, nil
}
