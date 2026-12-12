// Package vp8encode writes still WebP images using VP8 intra frames
// (RFC 6386) and the RIFF WebP container (RFC 9649).
package vp8encode

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
)

// Encode writes one lossy WebP image to w. Quality ranges from 0 through
// 100. Even at 100 the color is quantized 4:2:0 YUV. Transparency, if
// present, is stored as a separate lossless 8-bit alpha plane. The maximum
// dimensions are 16383 pixels per edge and 48 million pixels overall.
func Encode(w io.Writer, img image.Image, quality int) error {
	if img == nil || w == nil {
		return errors.New("vp8encode: missing image or writer")
	}
	if quality < 0 || quality > 100 {
		return errors.New("vp8encode: quality must be between 0 and 100")
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if bounds.Empty() || width <= 0 || height <= 0 || width > 16383 || height > 16383 || width*height > 48_000_000 {
		return errors.New("vp8encode: image must fit within 16383 pixels per edge and 48 megapixels")
	}

	// Map quality monotonically onto VP8's 7-bit quantizer index, with
	// finer steps at high quality. The two partitions code independently.
	q := ((100-quality)*(12700-50*quality) + 5000) / 10000
	e := encoder{
		modes:  partition{width: 255},
		tokens: partition{width: 255},
		steps:  quantizers(q),
	}
	e.modes.header(q)
	input := source{img: img, bounds: bounds}
	above := make([]border, (width+15)/16)
	for y := 0; y < height; y += 16 {
		var left, corner border
		for x := 0; x < width; x += 16 {
			var src samples
			input.read(&src, x, y)
			e.macroblock(&src, &above[x/16], &left, &corner, y > 0, x > 0)
		}
	}

	return writeWebP(w, width, height, e.modes.finish(), e.tokens.finish(), input.alpha)
}

type source struct {
	img    image.Image
	bounds image.Rectangle
	alpha  []byte
}

func (s *source) pixel(x, y int) color.NRGBA {
	p := s.bounds.Min.Add(image.Pt(x, y))
	var c color.Color
	switch img := s.img.(type) {
	case *image.NRGBA:
		return img.NRGBAAt(p.X, p.Y)
	case *image.RGBA:
		v := img.RGBAAt(p.X, p.Y)
		if v.A == 255 {
			return color.NRGBA(v)
		}
		c = v
	case *image.Gray:
		v := img.GrayAt(p.X, p.Y).Y
		return color.NRGBA{R: v, G: v, B: v, A: 255}
	default:
		c = s.img.At(p.X, p.Y)
	}
	return color.NRGBAModel.Convert(c).(color.NRGBA)
}

// Extend partial macroblocks with their last row and column. Use studio
// range BT.601, averaging the color of each 2x2 cell for 4:2:0 chroma.
// Weighting by opacity keeps invisible RGB from tinting a visible edge.
func (s *source) read(dst *samples, x0, y0 int) {
	width, height := s.bounds.Dx(), s.bounds.Dy()
	for y := 0; y < 16; y += 2 {
		for x := 0; x < 16; x += 2 {
			var red, green, blue, weight int
			for j := range 2 {
				for i := range 2 {
					sx, sy := min(width-1, x0+x+i), min(height-1, y0+y+j)
					c := s.pixel(sx, sy)
					r, g, b, a := int(c.R), int(c.G), int(c.B), int(c.A)
					if a != 255 {
						if s.alpha == nil {
							s.alpha = make([]byte, width*height)
							for k := range s.alpha {
								s.alpha[k] = 255
							}
						}
						s.alpha[sy*width+sx] = c.A
					}
					dst.y[(y+j)*16+x+i] = byte(16 + ((16829*r + 33039*g + 6416*b + 32768) >> 16))
					red += r * a
					green += g * a
					blue += b * a
					weight += a
				}
			}
			if weight > 0 {
				red = (red + weight/2) / weight
				green = (green + weight/2) / weight
				blue = (blue + weight/2) / weight
			}
			k := (y/2)*8 + x/2
			dst.u[k] = byte(128 + ((-9714*red - 19070*green + 28784*blue + 32768) >> 16))
			dst.v[k] = byte(128 + ((28784*red - 24103*green - 4681*blue + 32768) >> 16))
		}
	}
}

func put24(dst []byte, value int) {
	dst[0], dst[1], dst[2] = byte(value), byte(value>>8), byte(value>>16)
}

func writeWebP(w io.Writer, width, height int, modes, tokens, alpha []byte) error {
	if len(modes) >= 1<<19 {
		return errors.New("vp8encode: frame header exceeds VP8 partition limit")
	}
	size := 10 + len(modes) + len(tokens)
	riffSize := 4 + 8 + size + (size & 1)
	header := []byte("RIFF....WEBP")
	if alpha != nil {
		// VP8X declares the alpha feature. ALPH uses no compression,
		// preprocessing or filtering and contains one byte per pixel.
		header = append(header, "VP8X"...)
		header = binary.LittleEndian.AppendUint32(header, 10)
		header = append(header, 0x10, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		put24(header[24:27], width-1)
		put24(header[27:30], height-1)
		header = append(header, "ALPH"...)
		header = binary.LittleEndian.AppendUint32(header, uint32(1+len(alpha)))
		header = append(header, 0)
		riffSize += 18 + 8 + 1 + len(alpha) + ((1 + len(alpha)) & 1)
	}
	binary.LittleEndian.PutUint32(header[4:8], uint32(riffSize))

	var frame [18]byte
	copy(frame[:], "VP8 ")
	binary.LittleEndian.PutUint32(frame[4:8], uint32(size))
	put24(frame[8:11], len(modes)<<5|0x10) // visible version-0 keyframe
	frame[11], frame[12], frame[13] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(frame[14:16], uint16(width))
	binary.LittleEndian.PutUint16(frame[16:18], uint16(height))

	var zero [1]byte
	var alphaPad []byte
	if alpha != nil && len(alpha)%2 == 0 {
		alphaPad = zero[:]
	}
	for _, data := range [][]byte{header, alpha, alphaPad, frame[:], modes, tokens, zero[:size&1]} {
		if len(data) == 0 {
			continue
		}
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
	return nil
}
