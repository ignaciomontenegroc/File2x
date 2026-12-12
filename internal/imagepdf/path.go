package imagepdf

import (
	"fmt"
	"image"
	"math"
)

type subpath struct {
	points []point
	closed bool
}

func (a point) add(b point) point   { return point{a.x + b.x, a.y + b.y} }
func (a point) sub(b point) point   { return point{a.x - b.x, a.y - b.y} }
func (a point) mul(s float64) point { return point{a.x * s, a.y * s} }
func (a point) length() float64     { return math.Hypot(a.x, a.y) }

func paintOperator(op string) bool {
	switch op {
	case "f", "F", "f*", "S", "s", "B", "B*", "b", "b*", "n":
		return true
	}
	return false
}

func (p *pageProgram) pathOperator(op string, args []any) error {
	if paintOperator(op) {
		if len(args) != 0 {
			return ErrInvalid
		}
		return p.paintPath(op)
	}
	count := 0
	switch op {
	case "m", "l":
		count = 2
	case "c":
		count = 6
	case "v", "y", "re":
		count = 4
	case "h", "W", "W*":
	default:
		return fmt.Errorf("%w: page operator", ErrUnsupported)
	}
	ns, err := numbers(args, count)
	if err != nil {
		return err
	}
	a, b, c := point{ns[0], ns[1]}, point{ns[2], ns[3]}, point{ns[4], ns[5]}
	switch op {
	case "m":
		p.paths = append(p.paths, subpath{points: []point{a}})
		p.pathSize++
	case "re":
		p.paths = append(p.paths, subpath{[]point{a, {a.x + b.x, a.y}, a.add(b), {a.x, a.y + b.y}}, true})
		p.pathSize += 4
	case "W", "W*":
		p.nextClip, err = p.clipRectangle()
		if err != nil {
			return err
		}
		p.clipping = true
	default:
		if len(p.paths) == 0 {
			return ErrInvalid
		}
		last := &p.paths[len(p.paths)-1]
		if op == "h" {
			last.closed = true
			return nil
		}
		if last.closed {
			p.paths = append(p.paths, subpath{points: []point{last.points[0]}})
			last = &p.paths[len(p.paths)-1]
			p.pathSize++
		}
		start := last.points[len(last.points)-1]
		switch op {
		case "l":
			last.points = append(last.points, a)
			p.pathSize++
		default:
			if op == "v" {
				a, b, c = start, a, b
			}
			if op == "y" {
				c = b
			}
			// Sample a cubic densely enough to keep the linear interpolation
			// error below a fraction of a device pixel. Bound subdivisions
			// before allocating or iterating over a very large curve.
			scale := max(math.Abs(p.ctm[0])+math.Abs(p.ctm[2]), math.Abs(p.ctm[1])+math.Abs(p.ctm[3]))
			bend := max(start.sub(a.mul(2)).add(b).length(), a.sub(b.mul(2)).add(c).length())
			steps := max(1, math.Ceil(math.Sqrt(4*bend*scale)))
			if steps > 2048 || p.reader.curveSteps+int(steps) > maxCurveSteps {
				return fmt.Errorf("%w: path curve complexity", ErrUnsupported)
			}
			p.reader.curveSteps += int(steps)
			p.pathSize += int(steps)
			for i := 1; i <= int(steps); i++ {
				t := float64(i) / steps
				s := 1 - t
				q := start.mul(s * s * s).add(a.mul(3 * s * s * t)).add(b.mul(3 * s * t * t)).add(c.mul(t * t * t))
				last.points = append(last.points, q)
			}
		}
	}
	if p.pathSize > maxPathPoints {
		return fmt.Errorf("%w: path point limit", ErrUnsupported)
	}
	return nil
}

func (p *pageProgram) clipRectangle() (image.Rectangle, error) {
	if len(p.paths) == 1 && len(p.paths[0].points) == 4 {
		q := p.paths[0].points
		a, b, c, d := p.ctm.apply(q[0]), p.ctm.apply(q[1]), p.ctm.apply(q[2]), p.ctm.apply(q[3])
		if (a.x == b.x && b.y == c.y && c.x == d.x && d.y == a.y) ||
			(a.y == b.y && b.x == c.x && c.y == d.y && d.x == a.x) {
			limit := func(n float64) int { return int(math.Round(max(-1e7, min(1e7, n)))) }
			return image.Rect(limit(a.x), limit(a.y), limit(c.x), limit(c.y)).Intersect(p.clip), nil
		}
	}
	return image.Rectangle{}, fmt.Errorf("%w: nonrectangular clipping path", ErrUnsupported)
}

func (p *pageProgram) paintPath(op string) error {
	if op == "s" || op == "b" || op == "b*" {
		if len(p.paths) == 0 {
			return ErrInvalid
		}
		p.paths[len(p.paths)-1].closed = true
	}
	if s := p.canvas; s != nil && op != "n" && !p.clip.Empty() {
		s.clip, s.transform = p.clip, p.ctm
		if op != "s" && op != "S" {
			for _, path := range p.paths {
				s.polygon(path.points...)
			}
			if err := s.paint(p.fill, op[len(op)-1] == '*'); err != nil {
				return err
			}
		}
		if op != "f" && op != "F" && op != "f*" {
			width := p.width
			if width == 0 {
				// A PDF hairline is always one device pixel wide.
				s.transform, width = identity, 1
			}
			for _, path := range p.paths {
				if p.width == 0 {
					for i, q := range path.points {
						path.points[i] = p.ctm.apply(q)
					}
				}
				s.stroke(path, width/2, p.cap, p.join, p.miter)
			}
			if err := s.paint(p.stroke, false); err != nil {
				return err
			}
		}
	}
	if p.clipping {
		p.clip, p.clipping = p.nextClip, false
	}
	p.paths, p.pathSize = nil, 0
	return nil
}
