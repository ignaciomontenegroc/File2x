package engine

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"math/bits"
)

type bmpLayout struct {
	width, height, depth int
	topDown              bool
	palette              []color.NRGBA
	masks                [4]uint32
}

func bmpConfig(r io.Reader) (image.Config, error) {
	h, err := readBMPHeader(r)
	return image.Config{Width: h.width, Height: h.height, ColorModel: color.NRGBAModel}, err
}

func readBMPHeader(r io.Reader) (bmpLayout, error) {
	var h bmpLayout
	var header [138]byte
	if _, err := io.ReadFull(r, header[:54]); err != nil {
		return h, err
	}
	le := binary.LittleEndian
	offset, dib := int(le.Uint32(header[10:])), int(le.Uint32(header[14:]))
	if string(header[:2]) != "BM" || (dib != 40 && dib != 52 && dib != 56 && dib != 108 && dib != 124) || le.Uint16(header[26:]) != 1 || offset < 14+dib || offset > 16<<20 {
		return h, errors.New("invalid or unsupported BMP header")
	}
	h.width, h.height = int(int32(le.Uint32(header[18:]))), int(int32(le.Uint32(header[22:])))
	if h.height < 0 {
		h.topDown = true
		h.height = -h.height
	}
	if err := checkPixels(h.width, h.height); err != nil {
		return h, err
	}
	h.depth = int(le.Uint16(header[28:]))
	compression := le.Uint32(header[30:])
	used := 14 + dib
	switch compression {
	case 0:
		switch h.depth {
		case 1, 4, 8, 24:
		case 16:
			h.masks = [4]uint32{0x7c00, 0x3e0, 0x1f}
		case 32:
			h.masks = [4]uint32{0xff0000, 0xff00, 0xff}
		default:
			return h, errors.New("unsupported BMP bit depth")
		}
	case 3, 6:
		if h.depth != 16 && h.depth != 32 {
			return h, errors.New("unsupported BMP bit fields")
		}
		if dib == 40 {
			used += 12
			if compression == 6 {
				used += 4
			}
		}
		if used > offset {
			return h, errors.New("BMP color masks overlap pixels")
		}
	default:
		return h, errors.New("compressed BMP is not supported")
	}
	if _, err := io.ReadFull(r, header[54:used]); err != nil {
		return h, err
	}
	if compression != 0 {
		var seen uint32
		for i := 0; i < 4; i++ {
			if i == 3 && used < 70 {
				break
			}
			m := le.Uint32(header[54+4*i:])
			if i == 3 && m == 0 && compression == 3 {
				break
			}
			field := m >> bits.TrailingZeros32(m)
			if m == 0 || m&seen != 0 || field&(field+1) != 0 || m>>h.depth != 0 {
				return h, errors.New("invalid BMP channel masks")
			}
			h.masks[i] = m
			seen |= m
		}
	}
	if h.depth <= 8 {
		count := int(le.Uint32(header[46:]))
		if count == 0 {
			count = 1 << h.depth
		}
		if count > 1<<h.depth || used+count*4 > offset {
			return h, errors.New("invalid BMP palette size")
		}
		buf := make([]byte, 4*count)
		if _, err := io.ReadFull(r, buf); err != nil {
			return h, err
		}
		for i := 0; i < len(buf); i += 4 {
			h.palette = append(h.palette, color.NRGBA{buf[i+2], buf[i+1], buf[i], 255})
		}
		used += len(buf)
	}
	_, err := io.CopyN(io.Discard, r, int64(offset-used))
	return h, err
}

func decodeBMP(r io.Reader) (image.Image, error) {
	h, err := readBMPHeader(r)
	if err != nil {
		return nil, err
	}
	dst := image.NewNRGBA(image.Rect(0, 0, h.width, h.height))
	line := make([]byte, ((h.width*h.depth+31)/32)*4)
	channel := func(pixel, mask uint32) uint8 {
		if mask == 0 {
			return 255
		}
		shift := bits.TrailingZeros32(mask)
		maximum := uint64(mask >> shift)
		return uint8((uint64((pixel&mask)>>shift)*255 + maximum/2) / maximum)
	}
	for row := 0; row < h.height; row++ {
		if _, err = io.ReadFull(r, line); err != nil {
			return nil, err
		}
		y := h.height - 1 - row
		if h.topDown {
			y = row
		}
		for x := 0; x < h.width; x++ {
			i := x * h.depth / 8
			var c color.NRGBA
			switch h.depth {
			case 1, 4, 8:
				index := int(line[i]>>(8-h.depth-(x*h.depth)%8)) & (1<<h.depth - 1)
				if index >= len(h.palette) {
					return nil, errors.New("BMP palette index out of range")
				}
				c = h.palette[index]
			case 24:
				c = color.NRGBA{line[i+2], line[i+1], line[i], 255}
			case 16, 32:
				var pixel uint32
				if h.depth == 16 {
					pixel = uint32(binary.LittleEndian.Uint16(line[i:]))
				} else {
					pixel = binary.LittleEndian.Uint32(line[i:])
				}
				c = color.NRGBA{channel(pixel, h.masks[0]), channel(pixel, h.masks[1]), channel(pixel, h.masks[2]), channel(pixel, h.masks[3])}
			}
			dst.SetNRGBA(x, y, c)
		}
	}
	return dst, nil
}

// BITMAPV4HEADER explicitly declares the alpha mask. The fourth byte in
// ordinary BI_RGB files is reserved and commonly ignored by decoders.
func encodeBMP(w io.Writer, img image.Image) error {
	b := img.Bounds()
	if err := checkPixels(b.Dx(), b.Dy()); err != nil {
		return err
	}
	const offset = 14 + 108
	var head [offset]byte
	copy(head[:], "BM")
	le := binary.LittleEndian
	le.PutUint32(head[2:], uint32(offset+4*b.Dx()*b.Dy()))
	le.PutUint32(head[10:], offset)
	le.PutUint32(head[14:], 108)
	le.PutUint32(head[18:], uint32(b.Dx()))
	le.PutUint32(head[22:], uint32(b.Dy()))
	le.PutUint16(head[26:], 1)
	le.PutUint16(head[28:], 32)
	le.PutUint32(head[30:], 3)
	le.PutUint32(head[34:], uint32(b.Dx()*b.Dy()*4))
	for i, m := range []uint32{0xff0000, 0xff00, 0xff, 0xff000000, 0x73524742} {
		le.PutUint32(head[54+4*i:], m)
	}
	if _, err := w.Write(head[:]); err != nil {
		return err
	}
	row := make([]byte, b.Dx()*4)
	for y := b.Max.Y - 1; y >= b.Min.Y; y-- {
		for x := range b.Dx() {
			c := color.NRGBAModel.Convert(img.At(x+b.Min.X, y)).(color.NRGBA)
			row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = c.B, c.G, c.R, c.A
		}
		if _, err := w.Write(row); err != nil {
			return err
		}
	}
	return nil
}
