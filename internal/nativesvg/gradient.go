package nativesvg

import (
	"errors"
	"fmt"
	"image/color"
	"math"
	"sort"
	"strings"
)

const (
	maxGradients     = 1024
	maxGradientStops = 256
	maxTotalStops    = 8192
	maxGradientDepth = 16
)

type gradientStop struct {
	offset float64
	color  color.NRGBA
}

// Keep raw coordinates until template inheritance has selected the units.
// The compiled stop slice is shared across all shapes that use the definition.
type gradientDef struct {
	radial bool
	href   string
	attrs  map[string]string
	stops  []gradientStop
	gradient
}

type gradient struct {
	userSpace         bool
	transform         affine
	stopsResolved     []gradientStop
	origin, direction point
	radius            float64
	constant          bool
}

func validGradientID(id string) bool {
	if len(id) == 0 || len(id) > 250 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:", r)) {
			return false
		}
	}
	return true
}

func paintReference(value string) (string, error) {
	if !strings.HasSuffix(value, ")") {
		return "", unsupported("malformed SVG paint reference")
	}
	body := strings.TrimSpace(value[4 : len(value)-1])
	if len(body) >= 2 && (body[0] == '"' || body[0] == '\'') && body[len(body)-1] == body[0] {
		body = body[1 : len(body)-1]
	}
	if !strings.HasPrefix(body, "#") || !validGradientID(body[1:]) {
		return "", unsupported("only local SVG gradient references are supported")
	}
	return body[1:], nil
}

func (s *elementState) gradientStyle(attr map[string]string) error {
	if err := inlineStyle(attr); err != nil {
		return err
	}
	if c, ok := attr["color"]; ok {
		delete(attr, "color")
		if strings.EqualFold(c, "none") {
			return errors.New("invalid SVG gradient color")
		}
		if err := s.applyStyle("color", c, view{}); err != nil {
			return err
		}
	}
	if interp, ok := attr["color-interpolation"]; ok {
		if interp != "sRGB" {
			return unsupported("gradient color-interpolation " + interp)
		}
		delete(attr, "color-interpolation")
	}
	return nil
}

func (s *elementState) startGradient(attr map[string]string) error {
	if err := s.gradientStyle(attr); err != nil {
		return err
	}
	def := &gradientDef{radial: s.name == "radialGradient", attrs: attr}
	for key, value := range attr {
		switch key {
		case "href":
			if !strings.HasPrefix(value, "#") || !validGradientID(value[1:]) {
				return unsupported("only local SVG gradient templates are supported")
			}
			def.href = value[1:]
			delete(attr, key)
		case "spreadMethod":
			if value != "pad" {
				return unsupported("gradient spreadMethod " + value)
			}
		case "gradientUnits":
			if value != "userSpaceOnUse" && value != "objectBoundingBox" {
				return unsupported("gradientUnits " + value)
			}
		case "gradientTransform":
			if len(value) == 0 || len(value) > 4096 {
				return errors.New("invalid SVG gradient transform length")
			}
		case "x1", "y1", "x2", "y2":
			if def.radial {
				return unsupported("radial gradient attribute " + key)
			}
		case "cx", "cy", "r", "fx", "fy":
			if !def.radial {
				return unsupported("linear gradient attribute " + key)
			}
		default:
			return unsupported("gradient attribute " + key)
		}
		if key != "gradientTransform" && len(value) > 256 {
			return errors.New("SVG gradient value exceeds size limit")
		}
	}
	s.gradient = def
	return nil
}

func (s *elementState) addStop(attr map[string]string) error {
	if err := s.gradientStyle(attr); err != nil {
		return err
	}
	stop := gradientStop{color: color.NRGBA{A: 255}}
	a := 1.0
	var err error
	for key, value := range attr {
		switch key {
		case "offset":
			stop.offset, err = opacity(value)
		case "stop-opacity":
			a, err = opacity(value)
		case "stop-color":
			if strings.EqualFold(value, "currentColor") {
				value = s.colorValue
			}
			if len(value) > 256 || strings.EqualFold(value, "none") {
				return errors.New("invalid SVG stop color")
			}
			stop.color, err = ParseColor(value)
		default:
			return unsupported("gradient stop attribute " + key)
		}
		if err != nil {
			return err
		}
	}
	stop.color.A = alpha(stop.color.A, a)
	stops := s.gradient.stops
	if len(stops) != 0 {
		stop.offset = max(stop.offset, stops[len(stops)-1].offset)
	}
	s.gradient.stops = append(stops, stop)
	return nil
}

func (d *gradientDef) compile(defs map[string]*gradientDef, viewport view) error {
	attrs := make(map[string]string)
	g := &d.gradient
	// Walk at most maxGradientDepth links even for cyclic or adversarial input.
	for src, depth := d, 0; ; depth++ {
		if depth == maxGradientDepth {
			return unsupported("cyclic or excessively deep SVG gradient template")
		}
		if g.stopsResolved == nil {
			g.stopsResolved = src.stops
		}
		for key, value := range src.attrs {
			if _, set := attrs[key]; !set {
				attrs[key] = value
			}
		}
		if src.href == "" {
			break
		}
		src = defs[src.href]
		if src == nil {
			return unsupported("unknown SVG gradient template")
		}
	}
	g.transform = identity
	if value, ok := attrs["gradientTransform"]; ok {
		m, err := transform(value)
		if err != nil {
			return err
		}
		if _, err := inverseGradient(m); err != nil {
			return err
		}
		g.transform = m
	}
	g.userSpace = attrs["gradientUnits"] == "userSpaceOnUse"
	if !g.userSpace {
		viewport = view{1, 1}
	}
	coord := func(key string, ref, fallback float64) (float64, error) {
		value, ok := attrs[key]
		if !ok {
			return fallback, nil
		}
		if !g.userSpace {
			v, n, err := number(value)
			if err != nil {
				return 0, err
			}
			switch value[n:] {
			case "":
				return v, nil
			case "%":
				return v / 100, nil
			default:
				return 0, unsupported("objectBoundingBox gradient length unit")
			}
		}
		return length(value, ref)
	}
	pair := func(x, y string, fallback point) (point, error) {
		px, err := coord(x, viewport.w, fallback.x)
		if err != nil {
			return point{}, err
		}
		py, err := coord(y, viewport.h, fallback.y)
		return point{px, py}, err
	}
	if !d.radial {
		start, err := pair("x1", "y1", point{})
		if err != nil {
			return err
		}
		end, err := pair("x2", "y2", point{viewport.w, 0})
		if err != nil {
			return err
		}
		dir := end.sub(start)
		g.origin = start
		g.constant = dir == (point{})
		if !g.constant {
			if dir.length() < 1e-12 {
				return errors.New("SVG gradient vector is too short")
			}
			g.direction = dir.mul(1 / dir.dot(dir))
		}
		return nil
	}
	center, err := pair("cx", "cy", point{viewport.w / 2, viewport.h / 2})
	if err != nil {
		return err
	}
	focus, err := pair("fx", "fy", center)
	if err != nil {
		return err
	}
	diagonal := math.Hypot(viewport.w, viewport.h) / math.Sqrt2
	r, err := coord("r", diagonal, diagonal/2)
	if err != nil {
		return err
	}
	if r < 0 || r > 0 && r < 1e-12 {
		return errors.New("invalid SVG gradient radius")
	}
	g.origin, g.direction, g.radius, g.constant = focus, center.sub(focus), r, r == 0
	if r > 0 && g.direction.dot(g.direction) >= r*r {
		return unsupported("radial gradient focus must be inside its circle")
	}
	return nil
}

// Map pixel centers back into gradient coordinates, including nonuniform
// scales on the shape, the bounding box, and the gradient itself.
func inverseGradient(m affine) (affine, error) {
	det := m.A*m.D - m.B*m.C
	if det == 0 {
		return affine{}, errors.New("singular SVG gradient transform")
	}
	inv := affine{A: m.D / det, B: -m.B / det, C: -m.C / det, D: m.A / det}
	inv = inv.Translate(-m.E, -m.F)
	if !boundedMatrix(inv) {
		return affine{}, errors.New("inverse SVG gradient transform exceeds the coordinate limit")
	}
	return inv, nil
}

type gradientSampler struct {
	*gradient
	inverse affine
}

func (s *shape) bindGradients(defs map[string]*gradientDef) error {
	if s.layer != drawShape {
		return nil
	}
	for _, i := range []*ink{&s.fill, &s.stroke} {
		if i.ref == "" {
			continue
		}
		g := &defs[i.ref].gradient
		i.ref = ""
		stops := g.stopsResolved
		if len(stops) == 0 {
			return unsupported("SVG gradient without stops")
		}
		m := s.matrix
		if !g.userSpace {
			lo, hi := point{maxCoordinate, maxCoordinate}, point{-maxCoordinate, -maxCoordinate}
			for _, c := range s.path {
				for _, p := range c.points {
					lo.x, lo.y = min(lo.x, p.x), min(lo.y, p.y)
					hi.x, hi.y = max(hi.x, p.x), max(hi.y, p.y)
				}
			}
			if hi.x <= lo.x || hi.y <= lo.y {
				// A zero-area object has no bounding-box coordinate system.
				continue
			}
			m = m.Translate(lo.x, lo.y).Scale(hi.x-lo.x, hi.y-lo.y)
		}
		if g.constant || len(stops) == 1 {
			i.NRGBA = stops[len(stops)-1].color
			continue
		}
		inv, err := inverseGradient(m.Mult(g.transform))
		if err != nil {
			return fmt.Errorf("SVG gradient mapping: %w", err)
		}
		i.sampler = &gradientSampler{g, inv}
	}
	return nil
}

func (g *gradientSampler) at(p point) color.NRGBA {
	q := g.inverse.apply(p).sub(g.origin)
	t := q.dot(g.direction)
	if g.radius > 0 {
		// Solve |q - t*(center-focus)| = t*r for the positive root.
		if g.direction == (point{}) {
			t = math.Sqrt(q.dot(q)) / g.radius
		} else {
			k := g.radius*g.radius - g.direction.dot(g.direction)
			t = (math.Sqrt(t*t+k*q.dot(q)) - t) / k
		}
	}
	stops := g.stopsResolved
	n := sort.Search(len(stops), func(i int) bool { return stops[i].offset > t })
	if n == 0 {
		return stops[0].color
	}
	if n == len(stops) {
		return stops[n-1].color
	}
	left, right := stops[n-1], stops[n]
	f := (t - left.offset) / (right.offset - left.offset)
	// SVG interpolates unpremultiplied sRGB and alpha separately.
	mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a) + (float64(b)-float64(a))*f)) }
	a, b := left.color, right.color
	return color.NRGBA{R: mix(a.R, b.R), G: mix(a.G, b.G), B: mix(a.B, b.B), A: mix(a.A, b.A)}
}
