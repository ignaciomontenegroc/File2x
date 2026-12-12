package nativesvg

import (
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"
)

type ink struct {
	color.NRGBA
	ref     string
	sampler *gradientSampler
}

type paint struct {
	fill, stroke                        ink
	fillValue, strokeValue, colorValue  string
	opacity, fillOpacity, strokeOpacity float64
	strokeWidth, miter                  float64
	cap, join                           string
	evenOdd                             bool
}

func defaultPaint() paint {
	return paint{
		fillValue: "black", strokeValue: "none", colorValue: "black",
		opacity: 1, fillOpacity: 1, strokeOpacity: 1, strokeWidth: 1,
		miter: 4, cap: "butt", join: "miter",
	}
}

func (i ink) visible() bool   { return i.A > 0 || i.ref != "" || i.sampler != nil }
func (p paint) hasFill() bool { return p.fill.visible() && p.fillOpacity > 0 }
func (p paint) hasStroke() bool {
	return p.stroke.visible() && p.strokeOpacity > 0 && p.strokeWidth > 0
}

func inlineStyle(attr map[string]string) error {
	if css, present := attr["style"]; present {
		delete(attr, "style")
		if len(css) > 65536 {
			return errors.New("SVG inline style exceeds the size limit")
		}
		for rule := range strings.SplitSeq(css, ";") {
			if strings.TrimSpace(rule) == "" {
				continue
			}
			key, value, ok := strings.Cut(rule, ":")
			if !ok || strings.ContainsAny(value, "!\\") {
				return unsupported("inline CSS declaration " + rule)
			}
			key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
			switch key {
			case "d", "points", "x", "y", "width", "height", "cx", "cy", "r", "rx", "ry", "x1", "y1", "x2", "y2", "fx", "fy", "fr", "offset", "href":
				return unsupported("CSS geometry property " + key)
			}
			attr[key] = value
		}
	}
	return nil
}

func (state *elementState) applyStyles(attr map[string]string, v view) error {
	if err := inlineStyle(attr); err != nil {
		return err
	}
	for key, value := range attr {
		if err := state.applyStyle(key, value, v); err != nil {
			return err
		}
	}
	return nil
}

func (state *elementState) applyStyle(key, value string, v view) (err error) {
	switch key {
	case "fill", "stroke", "color":
		if len(value) > 256 {
			return unsupported("long paint value")
		}
		if strings.EqualFold(value, "currentColor") {
			value = "currentColor"
		}
		if value == "inherit" || key == "color" && value == "currentColor" {
			return nil
		}
		var ref string
		if key != "color" && len(value) >= 4 && strings.EqualFold(value[:4], "url(") {
			ref, err = paintReference(value)
			if err != nil {
				return err
			}
		} else if value != "currentColor" {
			if _, err := ParseColor(value); err != nil {
				return err
			}
		}
		switch key {
		case "fill":
			state.fillValue, state.fill.ref = value, ref
		case "stroke":
			state.strokeValue, state.stroke.ref = value, ref
		case "color":
			state.colorValue = value
		}
	case "fill-rule":
		switch value {
		case "inherit":
		case "nonzero":
			state.evenOdd = false
		case "evenodd":
			state.evenOdd = true
		default:
			return fmt.Errorf("invalid fill-rule %q", value)
		}
	case "clip-rule":
		// Has no effect outside clipPath, which is rejected when referenced.
		if value != "nonzero" && value != "evenodd" && value != "inherit" {
			return fmt.Errorf("invalid clip-rule %q", value)
		}
	case "opacity":
		state.opacity, err = opacity(value)
	case "fill-opacity":
		if value != "inherit" {
			state.fillOpacity, err = opacity(value)
		}
	case "stroke-opacity":
		if value != "inherit" {
			state.strokeOpacity, err = opacity(value)
		}
	case "stroke-width":
		if value != "inherit" {
			state.strokeWidth, err = length(value, math.Hypot(v.w, v.h)/math.Sqrt2)
			if err == nil && state.strokeWidth < 0 {
				return errors.New("negative SVG stroke width")
			}
		}
	case "stroke-miterlimit":
		if value != "inherit" {
			f, n, err := number(value)
			if err != nil || n != len(value) || f < 1 || f > 64 {
				return errors.New("SVG stroke miter limit must be between 1 and 64")
			}
			state.miter = f
		}
	case "stroke-linecap":
		switch value {
		case "inherit":
		case "butt", "round", "square":
			state.cap = value
		default:
			return unsupported("stroke-linecap " + value)
		}
	case "stroke-linejoin":
		switch value {
		case "inherit":
		case "miter", "round", "bevel":
			state.join = value
		default:
			return unsupported("stroke-linejoin " + value)
		}
	case "stroke-dasharray", "clip-path", "mask", "filter", "marker-start", "marker-mid", "marker-end", "vector-effect":
		if value != "none" {
			return unsupported(key + " " + value)
		}
	case "display":
		switch value {
		case "none":
			state.skip = true
		case "inline", "block", "inherit":
		default:
			return unsupported("display " + value)
		}
	case "visibility":
		switch value {
		case "inherit":
		case "visible":
			state.hidden = false
		case "hidden", "collapse":
			state.hidden = true
		default:
			return unsupported("visibility " + value)
		}
	case "transform":
		if value != "none" {
			if state.name == "svg" {
				return unsupported("root SVG transform")
			}
			m, err := transform(value)
			if err != nil {
				return err
			}
			state.matrix = state.matrix.Mult(m)
			if !boundedMatrix(state.matrix) {
				return errors.New("combined SVG transform exceeds the coordinate limit")
			}
		}
	default:
		return unsupported("attribute or styling property " + key)
	}
	return err
}

func opacity(value string) (float64, error) {
	f, n, err := number(value)
	if err != nil {
		return 0, err
	}
	switch value[n:] {
	case "%":
		f /= 100
	case "":
	default:
		return 0, errors.New("invalid SVG opacity")
	}
	return min(max(f, 0), 1), nil
}

func (p *paint) resolveColors() error {
	var err error
	if p.fill.ref == "" {
		if p.fill.NRGBA, err = resolveColor(p.fillValue, p.colorValue); err != nil {
			return err
		}
	}
	if p.stroke.ref == "" {
		p.stroke.NRGBA, err = resolveColor(p.strokeValue, p.colorValue)
	}
	return err
}

func resolveColor(value, current string) (color.NRGBA, error) {
	if value == "currentColor" {
		value = current
	}
	return ParseColor(value)
}
