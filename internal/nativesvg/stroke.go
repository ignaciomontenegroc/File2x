package nativesvg

import "math"

// Each segment, cap and join contributes a positively wound polygon.
// Nonzero filling their union paints overlapping portions only once.
func (r *raster) polygon(points ...point) {
	prev := points[len(points)-1]
	for _, p := range points {
		r.line(prev, p)
		prev = p
	}
}

func (r *raster) disk(center point, radius float64) {
	n := arcSteps(r.matrix, point{radius, 0}, point{0, radius}, 2*math.Pi)
	first := center.add(point{radius, 0})
	prev := first
	for i := 1; i < n && r.err == nil; i++ {
		s, c := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		p := center.add(point{radius * c, radius * s})
		r.line(prev, p)
		prev = p
	}
	r.line(prev, first)
}

func (r *raster) join(at, in, out point, p paint) {
	half := p.strokeWidth / 2
	turn := in.cross(out)
	if p.join == "round" {
		r.disk(at, half)
		return
	}
	if turn == 0 {
		return
	}
	// Select the outside of the turn and order the fan consistently.
	a, b := in.normal().mul(half), out.normal().mul(half)
	if turn > 0 {
		a, b = a.mul(-1), b.mul(-1)
	} else {
		a, b = b, a
	}
	if d := 1 + in.dot(out); p.join == "miter" && d > 0 {
		tip := a.add(b).mul(1 / d)
		if tip.length() <= p.miter*half {
			r.polygon(at, at.add(a), at.add(tip), at.add(b))
			return
		}
	}
	r.polygon(at, at.add(a), at.add(b))
}

func (r *raster) stroke(c contour, p paint) {
	if len(c.points) < 2 || r.err != nil {
		return
	}
	half := p.strokeWidth / 2
	start := c.points[0]
	prev := start
	var first, last point
	haveSegment := false
	count := len(c.points)
	if c.closed {
		count++
	}
	for i := 1; i < count && r.err == nil; i++ {
		next := c.points[i%len(c.points)]
		delta := next.sub(prev)
		length := delta.length()
		if length < 1e-12 {
			continue
		}
		dir := delta.mul(1 / length)
		if haveSegment {
			r.join(prev, last, dir, p)
		} else {
			first = dir
			haveSegment = true
		}
		n := dir.normal().mul(half)
		r.polygon(prev.sub(n), next.sub(n), next.add(n), prev.add(n))
		prev, last = next, dir
	}
	if c.closed && haveSegment {
		r.join(start, last, first, p)
		return
	}
	switch p.cap {
	case "round":
		r.disk(start, half)
		if haveSegment {
			r.disk(prev, half)
		}
	case "square":
		if !haveSegment {
			first, last = point{1, 0}, point{1, 0}
		}
		for _, end := range []struct{ at, dir point }{{start, first.mul(-1)}, {prev, last}} {
			tip := end.at.add(end.dir.mul(half))
			n := end.dir.normal().mul(half)
			r.polygon(end.at.sub(n), tip.sub(n), tip.add(n), end.at.add(n))
		}
	}
}
