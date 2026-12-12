package imagepdf

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
)

// Adapt the scan conversion and stroke geometry from internal/nativesvg for
// direct drawing into a PDF canvas. Paths, glyphs and images share a clip,
// paint order and work budget. No intermediate files or SVG parser needed.
const samples = 4

type crossing struct {
	first, last int
	x, dx       float64
	winding     int
}

type surface struct {
	ctx             context.Context
	dst             *image.RGBA
	clip            image.Rectangle
	transform       matrix
	remaining       int64
	pending, active []crossing
	delta           []float64
	err             error
}

func (s *surface) spend(n int64) error {
	if s.err == nil {
		s.remaining -= n
		if s.remaining < 0 {
			s.err = fmt.Errorf("%w: page painting work limit", ErrUnsupported)
		} else {
			s.err = s.ctx.Err()
		}
	}
	return s.err
}

func (s *surface) polygon(pts ...point) {
	if len(pts) < 3 || s.err != nil {
		return
	}
	prev := s.transform.apply(pts[len(pts)-1])
	for _, q := range pts {
		next := s.transform.apply(q)
		a, b := prev, next
		prev = next
		wind := 1
		if a.y > b.y {
			a, b = b, a
			wind = -1
		}
		if a.y >= float64(s.clip.Max.Y) || b.y <= float64(s.clip.Min.Y) || a.y == b.y {
			continue
		}
		start := max(s.clip.Min.Y*samples, int(math.Ceil(max(0, a.y)*samples-.5)))
		end := min(s.clip.Max.Y*samples, int(math.Ceil(min(b.y, float64(s.clip.Max.Y))*samples-.5)))
		if start >= end {
			continue
		}
		if len(s.pending) >= 4*maxPathPoints {
			s.err = fmt.Errorf("%w: path edge limit", ErrUnsupported)
			return
		}
		if s.spend(int64(1+end-start)) != nil {
			return
		}
		dy := (b.y - a.y) * samples
		x := a.x + (b.x-a.x)*((float64(start)+.5-a.y*samples)/dy)
		s.pending = append(s.pending, crossing{start, end, x, (b.x - a.x) / dy, wind})
	}
}

// An interval endpoint contributes a fractional step to its own pixel and
// the remainder to the next. Summing steps gives horizontal pixel coverage.
func (s *surface) endpoint(x, sign float64) int {
	x = min(float64(s.clip.Max.X), max(float64(s.clip.Min.X), x))
	i := int(x)
	f := x - float64(i)
	s.delta[i] += sign * (1 - f)
	s.delta[i+1] += sign * f
	return i
}

func (s *surface) paint(ink color.RGBA, evenOdd bool) error {
	if s.err != nil || len(s.pending) == 0 {
		return s.err
	}
	pending := s.pending
	s.pending = s.pending[:0]
	slices.SortFunc(pending, func(a, b crossing) int { return cmp.Compare(a.first, b.first) })
	lo, hi := s.clip.Max.X, s.clip.Min.X
	for y := pending[0].first / samples * samples; len(pending) > 0 || len(s.active) > 0 || y%samples != 0; y++ {
		if err := s.spend(1); err != nil {
			return err
		}
		live := s.active[:0]
		for _, e := range s.active {
			if y < e.last {
				e.x += e.dx
				live = append(live, e)
			}
		}
		s.active = live
		for len(pending) > 0 && pending[0].first == y {
			s.active = append(s.active, pending[0])
			pending = pending[1:]
		}
		slices.SortFunc(s.active, func(a, b crossing) int { return cmp.Compare(a.x, b.x) })
		winding, inside := 0, false
		for _, e := range s.active {
			winding += e.winding
			next := winding != 0
			if evenOdd {
				next = winding%2 != 0
			}
			if inside != next {
				if next {
					lo = min(lo, s.endpoint(e.x, 1))
				} else {
					hi = max(hi, s.endpoint(e.x, -1))
				}
				inside = next
			}
		}
		if y%samples != samples-1 || lo > hi {
			continue
		}
		if err := s.spend(int64(hi - lo + 1)); err != nil {
			return err
		}
		sum := 0.0
		i := s.dst.PixOffset(lo, y/samples)
		for x := lo; x <= hi && x < s.clip.Max.X; x++ {
			sum += s.delta[x]
			a := int(math.Round(float64(ink.A) * min(1, max(0, sum/samples))))
			pix := s.dst.Pix[i : i+4]
			// Coverage already includes the paint opacity.
			for j, v := range [4]byte{ink.R, ink.G, ink.B, 255} {
				pix[j] = byte((int(v)*a + int(pix[j])*(255-a) + 127) / 255)
			}
			i += 4
		}
		clear(s.delta[lo : hi+2])
		lo, hi = s.clip.Max.X, s.clip.Min.X
	}
	return nil
}

func (s *surface) disk(at point, radius float64) {
	m := s.transform
	r := radius * max(math.Hypot(m[0], m[1]), math.Hypot(m[2], m[3]))
	n := max(8, min(256, int(math.Ceil(6*math.Sqrt(r)))))
	if s.spend(int64(n)) != nil {
		return
	}
	var pts [256]point
	for i := range n {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		pts[i] = at.add(point{cos * radius, sin * radius})
	}
	s.polygon(pts[:n]...)
}

// Each segment, cap and join contributes a consistently wound polygon.
// Nonzero filling their union keeps overlapping sections at the same opacity.
func (s *surface) stroke(path subpath, half float64, cap, join int, miter float64) {
	pts := path.points
	if len(pts) < 2 || s.err != nil {
		return
	}
	normal := func(v point) point { return point{-v.y * half, v.x * half} }
	corner := func(at, in, out point) {
		if join == 1 {
			s.disk(at, half)
			return
		}
		turn := in.x*out.y - in.y*out.x
		if turn == 0 {
			return
		}
		a, b := normal(in), normal(out)
		if turn > 0 {
			a, b = a.mul(-1), b.mul(-1)
		} else {
			a, b = b, a
		}
		if d := 1 + in.x*out.x + in.y*out.y; join == 0 && d > 0 {
			tip := a.add(b).mul(1 / d)
			if tip.length() <= miter*half {
				s.polygon(at, at.add(a), at.add(tip), at.add(b))
				return
			}
		}
		s.polygon(at, at.add(a), at.add(b))
	}
	var first, last point
	start := pts[0]
	prev := start
	count := len(pts)
	if path.closed {
		count++
	}
	for i := 1; i < count && s.err == nil; i++ {
		next := pts[i%len(pts)]
		d := next.sub(prev)
		length := d.length()
		if length < 1e-12 {
			continue
		}
		dir := d.mul(1 / length)
		if i == 1 || first == (point{}) {
			first = dir
		} else {
			corner(prev, last, dir)
		}
		n := normal(dir)
		s.polygon(prev.sub(n), next.sub(n), next.add(n), prev.add(n))
		prev, last = next, dir
	}
	if path.closed {
		corner(start, last, first)
	} else if cap == 1 {
		s.disk(start, half)
		if first != (point{}) {
			s.disk(prev, half)
		}
	} else if cap == 2 {
		for _, end := range []struct{ at, dir point }{{start, first.mul(-1)}, {prev, last}} {
			tip := end.at.add(end.dir.mul(half))
			n := normal(end.dir)
			s.polygon(end.at.sub(n), tip.sub(n), tip.add(n), end.at.add(n))
		}
	}
}
