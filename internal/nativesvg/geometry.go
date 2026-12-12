package nativesvg

import (
	"context"
	"errors"
	"math"
)

type point struct{ x, y float64 }

func (p point) add(q point) point             { return point{p.x + q.x, p.y + q.y} }
func (p point) sub(q point) point             { return point{p.x - q.x, p.y - q.y} }
func (p point) mul(k float64) point           { return point{p.x * k, p.y * k} }
func (p point) lerp(q point, k float64) point { return p.add(q.sub(p).mul(k)) }
func (p point) dot(q point) float64           { return p.x*q.x + p.y*q.y }
func (p point) cross(q point) float64         { return p.x*q.y - p.y*q.x }
func (p point) length() float64               { return math.Hypot(p.x, p.y) }
func (p point) normal() point                 { return point{-p.y, p.x} }
func (p point) valid() bool                   { return bounded(p.x) && bounded(p.y) }

type affine struct{ A, B, C, D, E, F float64 }

var identity = affine{A: 1, D: 1}

func (m affine) vector(p point) point { return point{m.A*p.x + m.C*p.y, m.B*p.x + m.D*p.y} }
func (m affine) apply(p point) point  { return m.vector(p).add(point{m.E, m.F}) }
func (m affine) Mult(n affine) affine {
	u, v, t := m.vector(point{n.A, n.B}), m.vector(point{n.C, n.D}), m.apply(point{n.E, n.F})
	return affine{u.x, u.y, v.x, v.y, t.x, t.y}
}
func (m affine) Translate(x, y float64) affine { return m.Mult(affine{A: 1, D: 1, E: x, F: y}) }
func (m affine) Scale(x, y float64) affine     { return m.Mult(affine{A: x, D: y}) }
func (m affine) Rotate(rad float64) affine {
	s, c := math.Sincos(rad)
	return m.Mult(affine{A: c, B: s, C: -s, D: c})
}

type contour struct {
	points []point
	closed bool
}
type pointBudget struct {
	ctx       context.Context
	remaining int
}
type builder struct {
	matrix affine
	path   []contour
	budget *pointBudget
	err    error
}

func (b *builder) add(p point, move bool) {
	if b.err != nil {
		return
	}
	b.budget.remaining--
	if b.budget.remaining < 0 {
		b.err = errors.New("SVG flattened path limit exceeded")
		return
	}
	if b.budget.remaining%256 == 0 {
		if err := b.budget.ctx.Err(); err != nil {
			b.err = err
			return
		}
	}
	if !p.valid() || !b.matrix.apply(p).valid() {
		b.err = errors.New("SVG path exceeds the coordinate limit")
		return
	}
	if move {
		b.path = append(b.path, contour{})
	}
	c := &b.path[len(b.path)-1]
	c.points = append(c.points, p)
}
func (b *builder) close() {
	if len(b.path) > 0 {
		b.path[len(b.path)-1].closed = true
	}
}

// Keep vertices in user space so nonuniform transforms also scale the pen.
// Limit the chord error in device pixels, including for loops and reversals.
const tolerance = 1.0 / 16

func (b *builder) cubic(a, u, v, z point, depth int) {
	if b.err != nil {
		return
	}
	if !u.valid() || !v.valid() || !b.matrix.apply(u).valid() || !b.matrix.apply(v).valid() {
		b.err = errors.New("SVG curve control point exceeds the coordinate limit")
		return
	}
	if b.matrix.vector(u.sub(a.lerp(z, 1.0/3))).length() <= tolerance &&
		b.matrix.vector(v.sub(a.lerp(z, 2.0/3))).length() <= tolerance {
		b.add(z, false)
		return
	}
	if depth >= 24 {
		b.err = errors.New("SVG curve subdivision limit exceeded")
		return
	}
	l, m, r := a.lerp(u, .5), u.lerp(v, .5), v.lerp(z, .5)
	p, q := l.lerp(m, .5), m.lerp(r, .5)
	mid := p.lerp(q, .5)
	b.cubic(a, l, p, mid, depth+1)
	b.cubic(mid, q, r, z, depth+1)
}

// The norm of the two transformed ellipse axes bounds the second
// derivative, so the linear interpolation error is at most norm*step²/8.
func arcSteps(m affine, u, v point, sweep float64) int {
	norm := math.Hypot(m.vector(u).length(), m.vector(v).length())
	return max(1, int(math.Ceil(math.Abs(sweep)*max(4/math.Pi, math.Sqrt(norm/(8*tolerance))))))
}

// A path arc already has exact endpoints. Primitives also need the first
// point to start a contour or draw the straight side of a rounded rectangle.
func (b *builder) ellipse(center point, rx, ry, angle, start, sweep float64, endpoint *point) {
	rot := identity.Rotate(angle)
	u, v := rot.vector(point{rx, 0}), rot.vector(point{0, ry})
	n := arcSteps(b.matrix, u, v, sweep)
	for i := 0; i <= n && b.err == nil; i++ {
		if endpoint != nil {
			if i == 0 {
				continue
			}
			if i == n {
				b.add(*endpoint, false)
				return
			}
		} else if i == n && sweep == 2*math.Pi {
			// close() supplies the final edge back to the exact start.
			return
		}
		s, c := math.Sincos(start + sweep*float64(i)/float64(n))
		b.add(center.add(u.mul(c)).add(v.mul(s)), len(b.path) == 0)
	}
}

// Map the endpoints onto a unit circle. Its center lies on the
// perpendicular bisector, with the side chosen by the two arc flags.
func (b *builder) arc(a, z point, rx, ry, angle float64, large, sweep bool) {
	if a == z {
		return
	}
	if rx == 0 || ry == 0 {
		b.add(z, false)
		return
	}
	if max(rx, ry)/min(rx, ry) > 10000 {
		b.err = errors.New("SVG arc radii exceed the geometry limit")
		return
	}
	rot := identity.Rotate(angle)
	half := identity.Rotate(-angle).vector(a.sub(z).mul(.5))
	unit := point{half.x / rx, half.y / ry}
	d := unit.length()
	if d > 1 {
		rx *= d
		ry *= d
		unit = unit.mul(1 / d)
		d = 1
	}
	if !(d > 0) || !bounded(rx) || !bounded(ry) {
		b.err = errors.New("invalid SVG arc geometry")
		return
	}
	offset := unit.normal().mul(math.Sqrt(max(0, 1-d*d)) / d)
	if large != sweep {
		offset = offset.mul(-1)
	}
	center := a.lerp(z, .5).add(rot.vector(point{rx * offset.x, ry * offset.y}))
	from, to := unit.sub(offset), unit.mul(-1).sub(offset)
	span := math.Atan2(from.cross(to), from.dot(to))
	if sweep && span < 0 {
		span += 2 * math.Pi
	}
	if !sweep && span > 0 {
		span -= 2 * math.Pi
	}
	b.ellipse(center, rx, ry, angle, math.Atan2(from.y, from.x), span, &z)
}
