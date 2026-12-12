package imagepdf

import (
	"fmt"
	"image/color"
)

// An Indexed image stores one packed index per pixel. Its lookup table is
// always made up of 8-bit components, independent of the index bit depth.
func (d *pdfDocument) palette(space array, depth int) ([]color.NRGBA, error) {
	if len(space) != 4 || d.resolve(space[0]) != name("Indexed") || depth > 8 {
		return nil, fmt.Errorf("%w: image color space", ErrUnsupported)
	}
	components := 1
	switch d.resolve(space[1]) {
	case name("DeviceGray"):
	case name("DeviceRGB"):
		components = 3
	default:
		return nil, fmt.Errorf("%w: indexed base color space", ErrUnsupported)
	}
	high, ok := d.resolve(space[2]).(int64)
	if !ok || high < 0 || high > 255 {
		return nil, fmt.Errorf("%w: palette size", ErrInvalid)
	}
	size := (int(high) + 1) * components
	var table []byte
	if s, ok := d.resolve(space[3]).(pdfString); ok {
		table = s.bytes()
	} else {
		var err error
		table, err = d.byteStream(space[3], size)
		if err != nil {
			return nil, err
		}
	}
	if len(table) != size {
		return nil, fmt.Errorf("%w: palette length", ErrInvalid)
	}
	palette := make([]color.NRGBA, high+1)
	for i := range palette {
		if components == 1 {
			palette[i] = color.NRGBA{R: table[i], G: table[i], B: table[i], A: 255}
		} else {
			palette[i] = color.NRGBA{R: table[3*i], G: table[3*i+1], B: table[3*i+2], A: 255}
		}
	}
	return palette, nil
}

// readString already checked the enclosing delimiters, hex digits, balanced
// parentheses and maximum length. Here we need binary bytes, not PDF text.
func (s pdfString) bytes() []byte {
	source := s[1 : len(s)-1]
	out := make([]byte, 0, len(source))
	if s[0] == '<' {
		high := true
		for _, b := range source {
			if whitespace(b) {
				continue
			}
			n, _ := hexDigit(b)
			if high {
				out = append(out, n<<4)
			} else {
				out[len(out)-1] |= n
			}
			high = !high
		}
		return out
	}
	for i := 0; i < len(source); i++ {
		b := source[i]
		switch b {
		case '\r':
			if i+1 < len(source) && source[i+1] == '\n' {
				i++
			}
			b = '\n'
		case '\\':
			i++
			b = source[i]
			switch b {
			case '\r', '\n':
				if b == '\r' && i+1 < len(source) && source[i+1] == '\n' {
					i++
				}
				continue
			case 'n':
				b = '\n'
			case 'r':
				b = '\r'
			case 't':
				b = '\t'
			case 'b':
				b = '\b'
			case 'f':
				b = '\f'
			default:
				if b >= '0' && b <= '7' {
					b -= '0'
					for n := 1; n < 3 && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '7'; n++ {
						i++
						b = b*8 + source[i] - '0'
					}
				}
			}
		}
		out = append(out, b)
	}
	return out
}
