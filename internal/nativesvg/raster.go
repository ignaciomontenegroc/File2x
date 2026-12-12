package nativesvg

import (
	"cmp"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
)

// Sample vertically at subpixel centers and integrate horizontal coverage
// exactly between crossings. Only a single row of coverage is needed.
const samples = 8

type edge struct {
	first, last int
	x, step     float64
	winding     int
}

type raster struct {
	ctx       context.Context
	dst       *image.RGBA
	edges     []edge
	delta     []float64
	remaining int64
	err       error
	matrix    affine
}

func (r *raster) spend(n int) {
	if r.err != nil {
		return
	}
	r.remaining -= int64(n)
	if r.remaining < 0 {
		r.err = errors.New("SVG rasterization work limit exceeded")
	} else {
		r.err = r.ctx.Err()
	}
}

func (doc document) render(ctx context.Context) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bounds := image.Rect(0, 0, doc.width, doc.height)
	pixels := doc.width * doc.height
	r := raster{ctx: ctx, dst: image.NewRGBA(bounds), delta: make([]float64, doc.width+2), remaining: 160 << 20}
	type layer struct {
		parent  *image.RGBA
		opacity float64
	}
	var layers []layer
	push := func(opacity float64) {
		r.spend(2 * pixels)
		if r.err != nil {
			return
		}
		if (len(layers)+1)*pixels > maxPixels {
			r.err = errors.New("SVG opacity layers exceed the memory limit")
			return
		}
		layers = append(layers, layer{r.dst, opacity})
		r.dst = image.NewRGBA(bounds)
	}
	pop := func() {
		if r.err != nil {
			return
		}
		top := layers[len(layers)-1]
		layers[len(layers)-1] = layer{}
		layers = layers[:len(layers)-1]
		mask := image.NewUniform(color.Alpha{A: alpha(255, top.opacity)})
		draw.DrawMask(top.parent, bounds, r.dst, image.Point{}, mask, image.Point{}, draw.Over)
		r.dst = top.parent
	}
	for _, item := range doc.shapes {
		r.spend(1)
		if r.err != nil {
			return nil, r.err
		}
		switch item.layer {
		case beginLayer:
			push(item.opacity)
			continue
		case endLayer:
			pop()
			continue
		}
		// Element opacity is applied once to the union of fill and stroke.
		isolate := item.opacity < 1 && item.hasFill() && item.hasStroke()
		if isolate {
			push(item.opacity)
			item.opacity = 1
		}
		r.matrix = item.matrix
		if item.hasFill() && r.err == nil {
			for _, c := range item.path {
				if len(c.points) < 3 {
					continue
				}
				prev := c.points[len(c.points)-1]
				for _, p := range c.points {
					r.line(prev, p)
					prev = p
				}
			}
			r.paint(item.fill, item.fillOpacity*item.opacity, item.evenOdd)
		}
		if item.hasStroke() && r.err == nil {
			for _, c := range item.path {
				r.stroke(c, item.paint)
			}
			r.paint(item.stroke, item.strokeOpacity*item.opacity, false)
		}
		if isolate {
			pop()
		}
	}
	r.spend(0)
	if r.err != nil {
		return nil, r.err
	}
	return r.dst, nil
}

// Half-open edge intervals count shared vertices exactly once.
func (r *raster) line(a, b point) {
	if r.err != nil {
		return
	}
	a, b = r.matrix.apply(a), r.matrix.apply(b)
	if !a.valid() || !b.valid() {
		r.err = errors.New("SVG transformed geometry exceeds the coordinate limit")
		return
	}
	winding := 1
	if a.y > b.y {
		a, b = b, a
		winding = -1
	}
	first := max(0, int(math.Ceil(a.y*samples-.5)))
	last := min(r.dst.Rect.Dy()*samples, int(math.Ceil(b.y*samples-.5)))
	r.spend(1 + max(0, last-first))
	if last <= first || r.err != nil {
		return
	}
	if len(r.edges) >= maxPoints {
		r.err = errors.New("SVG edge limit exceeded")
		return
	}
	dy := (b.y - a.y) * samples
	dx := b.x - a.x
	x := a.x + dx*((float64(first)+.5-a.y*samples)/dy)
	r.edges = append(r.edges, edge{first, last, x, dx / dy, winding})
}

// An interval endpoint contributes a fractional step to its own pixel
// and the remainder to the next. A prefix sum recovers covered lengths.
func (r *raster) endpoint(x, sign float64) int {
	x = min(float64(r.dst.Rect.Dx()), max(0, x))
	i := int(x)
	f := x - float64(i)
	r.delta[i] += sign * (1 - f)
	r.delta[i+1] += sign * f
	return i
}

func (r *raster) paint(ink ink, opacity float64, evenOdd bool) {
	if r.err != nil || len(r.edges) == 0 {
		return
	}
	pending := r.edges
	r.edges = r.edges[:0]
	slices.SortFunc(pending, func(a, b edge) int { return cmp.Compare(a.first, b.first) })
	var active []edge
	lo, hi := r.dst.Rect.Dx(), 0
	for y := pending[0].first / samples * samples; len(pending) > 0 || len(active) > 0 || y%samples != 0; y++ {
		r.spend(1)
		if r.err != nil {
			return
		}
		live := active[:0]
		for _, e := range active {
			if e.last > y {
				e.x += e.step
				live = append(live, e)
			}
		}
		active = live
		for len(pending) > 0 && pending[0].first == y {
			active = append(active, pending[0])
			pending = pending[1:]
		}
		slices.SortFunc(active, func(a, b edge) int { return cmp.Compare(a.x, b.x) })
		winding := 0
		inside := false
		for _, e := range active {
			winding += e.winding
			next := winding != 0
			if evenOdd {
				next = winding%2 != 0
			}
			if next != inside {
				if next {
					lo = min(lo, r.endpoint(e.x, 1))
				} else {
					hi = max(hi, r.endpoint(e.x, -1))
				}
				inside = next
			}
		}
		if y%samples == samples-1 {
			if lo <= hi {
				work := hi - lo + 1
				if ink.sampler != nil {
					// Account for the additional projection and bounded stop search.
					work *= 3
				}
				r.spend(work)
				if r.err != nil {
					return
				}
				r.blend(y/samples, lo, hi, ink, opacity)
				clear(r.delta[lo : hi+2])
				lo, hi = r.dst.Rect.Dx(), 0
			}
		}
	}
}

func (r *raster) blend(y, lo, hi int, ink ink, opacity float64) {
	coverage := 0.0
	i := y*r.dst.Stride + 4*lo
	for x := lo; x <= hi && x < r.dst.Rect.Dx(); x++ {
		coverage += r.delta[x]
		if ink.sampler != nil && coverage > 0 {
			ink.NRGBA = ink.sampler.at(point{float64(x) + .5, float64(y) + .5})
		}
		a := int(math.Round(float64(ink.A) * opacity * min(1, max(0, coverage/samples))))
		if a > 0 {
			dst := r.dst.Pix[i : i+4]
			inverse := 255 - a
			dst[0] = uint8((int(ink.R)*a + int(dst[0])*inverse + 127) / 255)
			dst[1] = uint8((int(ink.G)*a + int(dst[1])*inverse + 127) / 255)
			dst[2] = uint8((int(ink.B)*a + int(dst[2])*inverse + 127) / 255)
			dst[3] = uint8(a + (int(dst[3])*inverse+127)/255)
		}
		i += 4
	}
}
