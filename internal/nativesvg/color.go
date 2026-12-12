package nativesvg

import (
	"errors"
	"image/color"
	"math"
	"strconv"
	"strings"
)

var namedColors = map[string]uint32{
	"black": 0, "silver": 0xc0c0c0, "gray": 0x808080, "grey": 0x808080, "white": 0xffffff,
	"maroon": 0x800000, "red": 0xff0000, "purple": 0x800080, "fuchsia": 0xff00ff,
	"green": 0x008000, "lime": 0x00ff00, "olive": 0x808000, "yellow": 0xffff00,
	"navy": 0x000080, "blue": 0x0000ff, "teal": 0x008080, "aqua": 0x00ffff,
	"orange": 0xffa500, "cyan": 0x00ffff, "magenta": 0xff00ff, "gold": 0xffd700,
	"pink": 0xffc0cb, "brown": 0xa52a2a, "violet": 0xee82ee, "indigo": 0x4b0082,
	"rebeccapurple": 0x663399, "tomato": 0xff6347, "coral": 0xff7f50, "crimson": 0xdc143c,
	"lightgray": 0xd3d3d3, "lightgrey": 0xd3d3d3, "darkgray": 0xa9a9a9, "darkgrey": 0xa9a9a9,
	"skyblue": 0x87ceeb, "steelblue": 0x4682b4, "royalblue": 0x4169e1, "dodgerblue": 0x1e90ff,
}

// ParseColor parses a literal SVG paint color without resolving references.
// The CLI uses the same color syntax for backgrounds.
func ParseColor(value string) (color.NRGBA, error) {
	value = strings.ToLower(value)
	if value == "none" || value == "transparent" {
		return color.NRGBA{}, nil
	}
	if c, ok := namedColors[value]; ok {
		return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 255}, nil
	}
	if strings.HasPrefix(value, "#") {
		hex := value[1:]
		if len(hex) == 3 || len(hex) == 4 {
			var expanded strings.Builder
			for _, c := range hex {
				expanded.WriteRune(c)
				expanded.WriteRune(c)
			}
			hex = expanded.String()
		}
		if len(hex) == 6 {
			hex += "ff"
		}
		if c, err := strconv.ParseUint(hex, 16, 32); len(hex) == 8 && err == nil {
			return color.NRGBA{R: uint8(c >> 24), G: uint8(c >> 16), B: uint8(c >> 8), A: uint8(c)}, nil
		}
		return color.NRGBA{}, errors.New("invalid SVG hex color")
	}
	name, body, ok := strings.Cut(value, "(")
	if !ok || (name != "rgb" && name != "rgba") || !strings.HasSuffix(body, ")") {
		return color.NRGBA{}, unsupported("paint " + value)
	}
	body = body[:len(body)-1]
	var channels []string
	if strings.Contains(body, ",") {
		channels = strings.Split(body, ",")
	} else {
		rgb, a, hasAlpha := strings.Cut(body, "/")
		channels = strings.Fields(rgb)
		if len(channels) != 3 {
			return color.NRGBA{}, errors.New("invalid SVG RGB color")
		}
		if hasAlpha {
			channels = append(channels, a)
		}
	}
	if len(channels) != 3 && len(channels) != 4 {
		return color.NRGBA{}, errors.New("invalid SVG RGB color")
	}
	result := [4]uint8{0, 0, 0, 255}
	for i, channel := range channels {
		channel = strings.TrimSpace(channel)
		f, n, err := number(channel)
		if err != nil {
			return color.NRGBA{}, err
		}
		switch channel[n:] {
		case "%":
			f = f * 255 / 100
		case "":
			if i == 3 {
				f *= 255
			}
		default:
			return color.NRGBA{}, errors.New("invalid SVG channel")
		}
		result[i] = uint8(math.Round(min(255, max(0, f))))
	}
	return color.NRGBA{R: result[0], G: result[1], B: result[2], A: result[3]}, nil
}
