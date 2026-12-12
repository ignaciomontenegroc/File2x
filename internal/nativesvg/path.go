package nativesvg

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var geometryAttributes = map[string]string{
	"path": "d", "rect": "x y width height rx ry", "circle": "cx cy r", "ellipse": "cx cy rx ry",
	"line": "x1 y1 x2 y2", "polygon": "points", "polyline": "points",
}

func newShape(state elementState, attrs map[string]string, v view, budget *pointBudget) (shape, error) {
	item := shape{paint: state.paint, matrix: state.matrix}
	if state.matrix.A*state.matrix.D-state.matrix.B*state.matrix.C == 0 {
		return item, nil
	}
	if err := item.resolveColors(); err != nil {
		return item, err
	}
	b := &builder{matrix: item.matrix, budget: budget}
	var err error
	switch state.name {
	case "path":
		err = b.compilePath(attrs["d"])
	case "polyline", "polygon":
		vals, e := numbers(attrs["points"], 40000)
		if e != nil {
			return item, e
		}
		if len(vals)%2 != 0 {
			return item, errors.New("SVG point list must contain coordinate pairs")
		}
		for i := 0; i < len(vals); i += 2 {
			b.add(point{vals[i], vals[i+1]}, i == 0)
		}
		if state.name == "polygon" {
			b.close()
		}
	default:
		err = b.primitive(state.name, attrs, v)
	}
	if err == nil {
		err = b.err
	}
	item.path = b.path
	return item, err
}
func (b *builder) primitive(name string, attrs map[string]string, v view) error {
	values := make(map[string]float64, len(attrs))
	for key, value := range attrs {
		ref := v.w
		switch key {
		case "y", "y1", "y2", "cy", "height", "ry":
			ref = v.h
		case "r":
			ref = math.Hypot(v.w, v.h) / math.Sqrt2
		}
		n, err := length(value, ref)
		if err != nil {
			return err
		}
		switch key {
		case "width", "height", "r", "rx", "ry":
			if n < 0 {
				return fmt.Errorf("negative SVG %s", key)
			}
		}
		values[key] = n
	}
	switch name {
	case "line":
		b.add(point{values["x1"], values["y1"]}, true)
		b.add(point{values["x2"], values["y2"]}, false)
	case "rect":
		x, y := values["x"], values["y"]
		w, h := values["width"], values["height"]
		if w == 0 || h == 0 {
			return nil
		}
		rx, hasX := values["rx"]
		ry, hasY := values["ry"]
		if !hasX {
			rx = ry
		}
		if !hasY {
			ry = rx
		}
		rx, ry = min(rx, w/2), min(ry, h/2)
		if rx == 0 || ry == 0 {
			b.add(point{x, y}, true)
			b.add(point{x + w, y}, false)
			b.add(point{x + w, y + h}, false)
			b.add(point{x, y + h}, false)
			b.close()
			return nil
		}
		for i, c := range []point{{x + w - rx, y + ry}, {x + w - rx, y + h - ry}, {x + rx, y + h - ry}, {x + rx, y + ry}} {
			b.ellipse(c, rx, ry, 0, float64(i-1)*math.Pi/2, math.Pi/2, nil)
		}
		b.close()
	case "circle", "ellipse":
		rx, ry := values["rx"], values["ry"]
		if name == "circle" {
			rx, ry = values["r"], values["r"]
		}
		if rx > 0 && ry > 0 {
			b.ellipse(point{values["cx"], values["cy"]}, rx, ry, 0, 0, 2*math.Pi, nil)
			b.close()
		}
	}
	return nil
}

func (b *builder) compilePath(d string) error {
	d = trimSVGSpace(d)
	if d == "" {
		return nil
	}
	if d[0] != 'M' && d[0] != 'm' {
		return errors.New("SVG path must start with a move command")
	}

	var command, prev byte
	var x, y, startX, startY, ctrlX, ctrlY float64
	for count := 0; d != ""; count++ {
		if b.err != nil {
			return b.err
		}
		if count >= 20000 {
			return errors.New("SVG path command limit exceeded")
		}
		if d[0] >= 'A' && d[0] <= 'Z' || d[0] >= 'a' && d[0] <= 'z' {
			command, d = d[0], trimSVGSpace(d[1:])
		}
		kind := command
		relative := kind >= 'a' && kind <= 'z'
		if relative {
			kind -= 'a' - 'A'
		}
		if prev == 'Z' && kind != 'M' && kind != 'Z' {
			b.add(point{x, y}, true)
		}
		var size int
		switch kind {
		case 'H', 'V':
			size = 1
		case 'M', 'L', 'T':
			size = 2
		case 'Q', 'S':
			size = 4
		case 'C':
			size = 6
		case 'A':
			size = 7
		case 'Z':
			b.close()
			x, y, command, prev = startX, startY, 0, kind
			continue
		default:
			return fmt.Errorf("invalid SVG path command %q", command)
		}
		var args [7]float64
		for i := 0; i < size; i++ {
			if kind == 'A' && (i == 3 || i == 4) {
				if d == "" || d[0] != '0' && d[0] != '1' {
					return errors.New("invalid SVG arc flag")
				}
				args[i], d = float64(d[0]-'0'), trimSVGSpace(d[1:])
			} else {
				val, used, err := number(d)
				if err != nil {
					return err
				}
				args[i], d = val, trimSVGSpace(d[used:])
			}
			if strings.HasPrefix(d, ",") {
				d = trimSVGSpace(d[1:])
				if d == "" || d[0] != '+' && d[0] != '-' && d[0] != '.' && (d[0] < '0' || d[0] > '9') {
					return errors.New("invalid SVG path comma")
				}
			}
		}

		var dx, dy float64
		if relative {
			dx, dy = x, y
		}
		nx, ny := x, y
		if size > 1 {
			nx, ny = dx+args[size-2], dy+args[size-1]
		}
		switch kind {
		case 'M', 'L':
			b.add(point{nx, ny}, kind == 'M')
			if kind == 'M' {
				startX, startY, command = nx, ny, 'L'
				if relative {
					command = 'l'
				}
			}
		case 'H':
			nx, ny = dx+args[0], y
			b.add(point{nx, ny}, false)
		case 'V':
			nx, ny = x, dy+args[0]
			b.add(point{nx, ny}, false)
		case 'Q', 'T':
			cx, cy := dx+args[0], dy+args[1]
			if kind == 'T' {
				cx, cy = x, y
				if prev == 'Q' || prev == 'T' {
					cx, cy = 2*x-ctrlX, 2*y-ctrlY
				}
			}
			ctrlX, ctrlY = cx, cy
			start, end, control := point{x, y}, point{nx, ny}, point{cx, cy}
			b.cubic(start, start.lerp(control, 2.0/3), end.lerp(control, 2.0/3), end, 0)
		case 'C', 'S':
			cx, cy := dx+args[0], dy+args[1]
			if kind == 'S' {
				cx, cy = x, y
				if prev == 'C' || prev == 'S' {
					cx, cy = 2*x-ctrlX, 2*y-ctrlY
				}
			}
			ctrlX, ctrlY = dx+args[size-4], dy+args[size-3]
			b.cubic(point{x, y}, point{cx, cy}, point{ctrlX, ctrlY}, point{nx, ny}, 0)
		case 'A':
			b.arc(point{x, y}, point{nx, ny}, math.Abs(args[0]), math.Abs(args[1]), args[2]*math.Pi/180, args[3] == 1, args[4] == 1)
		}
		x, y, prev = nx, ny, kind
	}
	return b.err
}
