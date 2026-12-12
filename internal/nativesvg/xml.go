package nativesvg

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

const nsSVG = "http://www.w3.org/2000/svg"
const nsXLink = "http://www.w3.org/1999/xlink"

type view struct {
	w, h float64
}

type elementState struct {
	paint
	gradient            *gradientDef
	matrix              affine
	skip, hidden, layer bool
	name                string
}

func decode(ctx context.Context, data []byte, dpi, width, height int) (document, error) {
	var doc document
	var viewport view
	var stack []elementState
	var count int
	gradients := make(map[string]*gradientDef)
	ids := make(map[string]int)
	refs := make(map[string]bool)
	stopCount := 0
	budget := pointBudget{ctx: ctx, remaining: maxPoints}
	reader := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	for {
		if err := ctx.Err(); err != nil {
			return doc, err
		}
		token, err := reader.Token()
		if err == io.EOF {
			if count == 0 {
				return doc, errors.New("missing SVG root")
			}
			for id := range refs {
				if gradients[id] == nil {
					return doc, unsupported("unknown SVG gradient #" + id)
				}
			}
			for id, def := range gradients {
				if ids[id] != 1 {
					return doc, errors.New("ambiguous SVG gradient ID")
				}
				if err := def.compile(gradients, viewport); err != nil {
					return doc, fmt.Errorf("gradient #%s: %w", id, err)
				}
			}
			for i := range doc.shapes {
				if err := doc.shapes[i].bindGradients(gradients); err != nil {
					return doc, err
				}
			}
			return doc, ctx.Err()
		}
		if err != nil {
			return doc, err
		}
		switch node := token.(type) {
		case xml.Directive:
			return doc, unsupported("XML directives")
		case xml.ProcInst:
			if node.Target != "xml" || count != 0 {
				return doc, unsupported("XML processing instructions")
			}
		case xml.CharData:
			if (len(stack) == 0 || !stack[len(stack)-1].skip) && len(bytes.TrimSpace(node)) != 0 {
				return doc, errors.New("unexpected text in SVG")
			}
		case xml.EndElement:
			if stack[len(stack)-1].layer {
				doc.shapes = append(doc.shapes, shape{layer: endLayer})
			}
			stack = stack[:len(stack)-1]
		case xml.StartElement:
			count++
			if count > maxElements || len(stack) >= maxDepth || len(node.Attr) > 128 {
				return doc, errors.New("SVG XML complexity limit exceeded")
			}
			if len(stack) == 0 && count != 1 {
				return doc, errors.New("multiple SVG root elements")
			}
			state := elementState{paint: defaultPaint(), matrix: identity}
			if len(stack) != 0 {
				state = stack[len(stack)-1]
			}
			state.layer = false
			parent := state.name
			// A style sheet inside defs can still affect visible elements.
			if node.Name.Space == nsSVG && node.Name.Local == "style" {
				return doc, unsupported("embedded style sheets")
			}
			state.name, state.opacity = node.Name.Local, 1
			var id string
			for _, a := range node.Attr {
				if a.Name.Space == "" && a.Name.Local == "id" {
					id = a.Value
					ids[id]++
				}
			}
			if state.skip {
				stack = append(stack, state)
				continue
			}
			// These subtrees have no paint of their own. Visible references to
			// their contents are handled by the native feature checks.
			if node.Name.Space == nsSVG && (state.name == "title" || state.name == "desc" || state.name == "metadata") && parent != "" {
				state.skip = true
				stack = append(stack, state)
				continue
			}
			if node.Name.Space != nsSVG {
				return doc, unsupported("non-SVG element namespace")
			}
			isGradient := state.name == "linearGradient" || state.name == "radialGradient"
			if parent == "defs" && !isGradient && state.name != "defs" && state.name != "stop" {
				// Other, unreferenced definitions have no effect on this renderer.
				state.skip = true
				stack = append(stack, state)
				continue
			}
			if parent != "" && parent != "svg" && parent != "g" && parent != "a" && parent != "defs" && state.gradient == nil {
				return doc, fmt.Errorf("unexpected element <%s> in <%s>", state.name, parent)
			}
			attr, err := readAttributes(node)
			if err != nil {
				return doc, err
			}
			if count == 1 {
				if state.name != "svg" {
					return doc, errors.New("root element must be <svg>")
				}
				viewport, state.matrix, doc.width, doc.height, err = rootViewport(attr, dpi, width, height)
				if err != nil {
					return doc, err
				}
			} else if state.name == "svg" {
				return doc, unsupported("nested SVG viewports")
			}
			if state.gradient != nil {
				if state.name != "stop" || parent == "stop" {
					return doc, unsupported("unexpected child of SVG gradient")
				}
				stopCount++
				if stopCount > maxTotalStops || len(state.gradient.stops) >= maxGradientStops {
					return doc, errors.New("SVG gradient stop limit exceeded")
				}
				if err := state.addStop(attr); err != nil {
					return doc, fmt.Errorf("<stop>: %w", err)
				}
				stack = append(stack, state)
				continue
			}
			if isGradient {
				if len(gradients) >= maxGradients {
					return doc, errors.New("SVG gradient count limit exceeded")
				}
				if !validGradientID(id) || gradients[id] != nil {
					return doc, errors.New("invalid or duplicate SVG gradient ID")
				}
				if err := state.startGradient(attr); err != nil {
					return doc, err
				}
				gradients[id] = state.gradient
				stack = append(stack, state)
				continue
			}
			shapeAttributes, isShape := geometryAttributes[state.name]
			if !isShape && state.name != "svg" && state.name != "g" && state.name != "a" && state.name != "defs" {
				return doc, unsupported("<" + state.name + ">")
			}
			geometry := make(map[string]string)
			for _, key := range strings.Fields(shapeAttributes) {
				if value, ok := attr[key]; ok {
					geometry[key] = value
					delete(attr, key)
				}
			}
			if err := state.applyStyles(attr, viewport); err != nil {
				return doc, fmt.Errorf("<%s>: %w", state.name, err)
			}
			if state.fill.ref != "" {
				refs[state.fill.ref] = true
			}
			if state.stroke.ref != "" {
				refs[state.stroke.ref] = true
			}
			if state.name == "defs" {
				stack = append(stack, state)
				continue
			}
			if state.opacity == 0 {
				state.skip = true
			}
			stack = append(stack, state)
			if !isShape {
				if !state.skip && state.opacity != 1 {
					stack[len(stack)-1].layer = true
					doc.shapes = append(doc.shapes, shape{layer: beginLayer, paint: state.paint})
				}
				continue
			}
			if state.skip || state.hidden {
				continue
			}
			item, err := newShape(state, geometry, viewport, &budget)
			if err != nil {
				return doc, fmt.Errorf("<%s>: %w", state.name, err)
			}
			if len(item.path) > 0 && (item.hasFill() || item.hasStroke()) {
				doc.shapes = append(doc.shapes, item)
			}
		}
	}
}

func readAttributes(node xml.StartElement) (map[string]string, error) {
	out := make(map[string]string, len(node.Attr))
	seen := make(map[xml.Name]bool, len(node.Attr))
	for _, attr := range node.Attr {
		if seen[attr.Name] {
			return nil, fmt.Errorf("duplicate SVG attribute %q", attr.Name.Local)
		}
		seen[attr.Name] = true
		name := attr.Name.Local
		if name == "href" && (node.Name.Local == "linearGradient" || node.Name.Local == "radialGradient") && (attr.Name.Space == "" || attr.Name.Space == nsXLink) {
			if _, exists := out[name]; exists {
				return nil, errors.New("ambiguous SVG gradient href")
			}
			out[name] = attr.Value
			continue
		}
		if name == "href" && node.Name.Local == "a" && (attr.Name.Space == "" || attr.Name.Space == nsXLink) {
			// Navigation is governed by media detection and has no raster effect.
			continue
		}
		if attr.Name.Space == "xmlns" || name == "xmlns" && attr.Name.Space == "" {
			continue
		}
		if attr.Name.Space != "" {
			return nil, unsupported("namespaced attribute " + name)
		}
		if name == "id" || name == "class" || name == "role" || strings.HasPrefix(name, "aria-") || strings.HasPrefix(name, "data-") {
			continue
		}
		out[name] = strings.TrimSpace(attr.Value)
	}
	return out, nil
}

func rootViewport(attrs map[string]string, dpi, width, height int) (view, affine, int, int, error) {
	var viewport view
	var x, y float64
	box, hasBox := attrs["viewBox"]
	if hasBox {
		vals, err := numbers(box, 4)
		if err != nil || len(vals) != 4 || vals[2] <= 0 || vals[3] <= 0 {
			return view{}, identity, 0, 0, errors.New("invalid SVG viewBox")
		}
		x, y, viewport = vals[0], vals[1], view{vals[2], vals[3]}
	}
	dimensions := [2]float64{}
	for i, key := range [2]string{"width", "height"} {
		value, ok := attrs[key]
		if !ok || value == "auto" || value == "100%" {
			continue
		}
		v, err := length(value, 0)
		if err != nil || v <= 0 {
			return view{}, identity, 0, 0, fmt.Errorf("invalid or unsupported root %s %q", key, value)
		}
		dimensions[i] = v
	}
	w, h := dimensions[0], dimensions[1]
	if hasBox {
		switch {
		case w == 0 && h == 0:
			w, h = viewport.w, viewport.h
		case w == 0:
			w = h * viewport.w / viewport.h
		case h == 0:
			h = w * viewport.h / viewport.w
		}
	} else {
		if w == 0 {
			w = 300
		}
		if h == 0 {
			h = 150
		}
		viewport = view{w, h}
	}
	if !bounded(w) || !bounded(h) || w <= 0 || h <= 0 {
		return view{}, identity, 0, 0, errors.New("invalid SVG intrinsic size")
	}
	pixelW, pixelH, err := outputSize(w, h, dpi, width, height)
	if err != nil {
		return view{}, identity, 0, 0, err
	}
	a := strings.Fields(attrs["preserveAspectRatio"])
	align, mode := "xMidYMid", "meet"
	if len(a) >= 1 {
		align = a[0]
	}
	if len(a) == 2 {
		mode = a[1]
	}
	if len(a) > 2 || mode != "meet" && mode != "slice" {
		return view{}, identity, 0, 0, errors.New("invalid SVG preserveAspectRatio")
	}
	sx, sy := w/viewport.w, h/viewport.h
	var dx, dy float64
	if align != "none" {
		positions := map[string]float64{"Min": 0, "Mid": 0.5, "Max": 1}
		if len(align) != 8 || align[0] != 'x' || align[4] != 'Y' {
			return view{}, identity, 0, 0, errors.New("invalid SVG preserveAspectRatio alignment")
		}
		ax, okX := positions[align[1:4]]
		ay, okY := positions[align[5:]]
		if !okX || !okY {
			return view{}, identity, 0, 0, errors.New("invalid SVG preserveAspectRatio alignment")
		}
		s := min(sx, sy)
		if mode == "slice" {
			s = max(sx, sy)
		}
		dx, dy, sx, sy = (w-viewport.w*s)*ax, (h-viewport.h*s)*ay, s, s
	}
	matrix := identity.Scale(float64(pixelW)/w, float64(pixelH)/h).
		Translate(dx, dy).Scale(sx, sy).Translate(-x, -y)
	if !boundedMatrix(matrix) {
		return view{}, matrix, 0, 0, errors.New("SVG viewport transform exceeds the coordinate limit")
	}
	for _, key := range []string{"width", "height", "viewBox", "preserveAspectRatio", "version", "baseProfile"} {
		delete(attrs, key)
	}
	return viewport, matrix, pixelW, pixelH, nil
}

// number reads one SVG decimal, including optional exponent and sign.
func number(s string) (float64, int, error) {
	i := 0
	if len(s) > 0 && (s[i] == '-' || s[i] == '+') {
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	digits := i - start
	if i < len(s) && s[i] == '.' {
		i++
		start = i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		digits += i - start
	}
	if digits == 0 {
		return 0, 0, errors.New("expected SVG number")
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '-' || s[i] == '+') {
			i++
		}
		start = i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if start == i {
			return 0, 0, errors.New("invalid SVG exponent")
		}
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || !bounded(f) {
		return 0, 0, errors.New("SVG number exceeds the coordinate limit")
	}
	return f, i, nil
}

func trimSVGSpace(s string) string { return strings.TrimLeft(s, " \t\r\n") }

func numbers(s string, limit int) ([]float64, error) {
	var out []float64
	for s = trimSVGSpace(s); s != ""; {
		if len(out) == limit {
			return nil, errors.New("SVG number list is too long")
		}
		v, n, err := number(s)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		s = trimSVGSpace(s[n:])
		if strings.HasPrefix(s, ",") {
			s = trimSVGSpace(s[1:])
			if s == "" {
				return nil, errors.New("trailing comma in SVG number list")
			}
		}
	}
	return out, nil
}

func length(value string, reference float64) (float64, error) {
	value = strings.TrimSpace(value)
	v, n, err := number(value)
	if err != nil {
		return 0, err
	}
	var factor float64
	switch value[n:] {
	case "", "px":
		factor = 1
	case "in":
		factor = naturalDPI
	case "cm":
		factor = naturalDPI / 2.54
	case "mm":
		factor = naturalDPI / 25.4
	case "Q":
		factor = naturalDPI / 101.6
	case "pt":
		factor = naturalDPI / 72.0
	case "pc":
		factor = naturalDPI / 6.0
	case "%":
		factor = reference / 100
	default:
		return 0, unsupported("SVG length unit " + value[n:])
	}
	v *= factor
	if !bounded(v) {
		return 0, errors.New("SVG length exceeds the coordinate limit")
	}
	return v, nil
}

func boundedMatrix(m affine) bool {
	return bounded(m.A) && bounded(m.B) && bounded(m.C) && bounded(m.D) && bounded(m.E) && bounded(m.F)
}

func transform(s string) (affine, error) {
	m := identity
	for count := 0; s != ""; count++ {
		if count == 64 {
			return m, errors.New("SVG transform list is too long")
		}
		name, rest, ok := strings.Cut(s, "(")
		if !ok {
			return m, errors.New("invalid SVG transform")
		}
		args, rest, ok := strings.Cut(rest, ")")
		if !ok {
			return m, errors.New("invalid SVG transform")
		}
		n, err := numbers(args, 6)
		if err != nil {
			return m, err
		}
		switch strings.TrimSpace(name) {
		case "matrix":
			if len(n) != 6 {
				return m, errors.New("matrix requires six numbers")
			}
			m = m.Mult(affine{A: n[0], B: n[1], C: n[2], D: n[3], E: n[4], F: n[5]})
		case "translate":
			if len(n) == 1 {
				n = append(n, 0)
			}
			if len(n) != 2 {
				return m, errors.New("translate requires one or two numbers")
			}
			m = m.Translate(n[0], n[1])
		case "scale":
			if len(n) == 1 {
				n = append(n, n[0])
			}
			if len(n) != 2 {
				return m, errors.New("scale requires one or two numbers")
			}
			m = m.Scale(n[0], n[1])
		case "rotate":
			switch len(n) {
			case 1:
				m = m.Rotate(n[0] * math.Pi / 180)
			case 3:
				m = m.Translate(n[1], n[2]).Rotate(n[0]*math.Pi/180).Translate(-n[1], -n[2])
			default:
				return m, errors.New("rotate requires one or three numbers")
			}
		case "skewX", "skewY":
			if len(n) != 1 {
				return m, errors.New("skew requires one number")
			}
			if strings.TrimSpace(name) == "skewX" {
				m = m.Mult(affine{A: 1, D: 1, C: math.Tan(n[0] * math.Pi / 180)})
			} else {
				m = m.Mult(affine{A: 1, D: 1, B: math.Tan(n[0] * math.Pi / 180)})
			}
		default:
			return m, unsupported("transform " + name)
		}
		if !boundedMatrix(m) {
			return m, errors.New("SVG transform exceeds the coordinate limit")
		}
		s = trimSVGSpace(rest)
		if strings.HasPrefix(s, ",") {
			s = trimSVGSpace(s[1:])
			if s == "" {
				return m, errors.New("trailing comma in SVG transform")
			}
		}
	}
	return m, nil
}
