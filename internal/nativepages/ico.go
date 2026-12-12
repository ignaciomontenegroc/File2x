package nativepages

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
)

const (
	icoHeaderSize = 6
	icoEntrySize  = 16
	maxICOEntry   = 2 << 20
	dibHeaderSize = 40
)

func icoPages(src *source) ([]page, error) {
	order := binary.LittleEndian
	var header [icoHeaderSize]byte
	if _, err := src.ReadAt(header[:], 0); err != nil {
		return nil, err
	}
	if order.Uint16(header[:]) != 0 || order.Uint16(header[2:]) != 1 {
		return nil, errors.New("invalid ICO header")
	}
	count := int(order.Uint16(header[4:]))
	directoryEnd := int64(icoHeaderSize + count*icoEntrySize)
	if count == 0 || count > maxPages || !src.contains(0, directoryEnd) {
		return nil, errors.New("invalid ICO directory size")
	}
	directory := make([]byte, count*icoEntrySize)
	if _, err := src.ReadAt(directory, icoHeaderSize); err != nil {
		return nil, err
	}
	pages := make([]page, 0, count)
	for i := range count {
		entry := directory[i*icoEntrySize : (i+1)*icoEntrySize]
		width, height := icoDimension(entry[0]), icoDimension(entry[1])
		length, offset := int64(order.Uint32(entry[8:])), int64(order.Uint32(entry[12:]))
		if offset < directoryEnd || length < 8 || length > maxICOEntry || !src.contains(offset, length) {
			return nil, fmt.Errorf("invalid ICO data range for image %d", i+1)
		}
		pages = append(pages, page{width, height, func() (image.Image, error) {
			data := make([]byte, length)
			if _, err := src.ReadAt(data, offset); err != nil {
				return nil, err
			}
			if string(data[:8]) == "\x89PNG\r\n\x1a\n" {
				reader := bytes.NewReader(data)
				cfg, err := png.DecodeConfig(reader)
				if err != nil {
					return nil, err
				}
				if cfg.Width != width || cfg.Height != height {
					return nil, errors.New("ICO PNG dimensions differ from the directory")
				}
				reader.Reset(data)
				return png.Decode(reader)
			}
			return decodeICODIB(data, width, height)
		}})
	}
	return pages, nil
}

func icoDimension(n byte) int {
	if n == 0 {
		return maxIconSize
	}
	return int(n)
}

func dibStride(width, depth int) int {
	return ((width*depth + 31) / 32) * 4
}

func decodeICODIB(data []byte, width, height int) (image.Image, error) {
	if len(data) < 4 {
		return nil, io.ErrUnexpectedEOF
	}
	order := binary.LittleEndian
	headerLen := order.Uint32(data)
	switch headerLen {
	case dibHeaderSize, 52, 56, 108, 124:
	default:
		return nil, errors.New("unsupported ICO bitmap header")
	}
	if uint32(len(data)) < headerLen {
		return nil, io.ErrUnexpectedEOF
	}
	dibWidth, dibHeight := int32(order.Uint32(data[4:])), int32(order.Uint32(data[8:]))
	topDown := dibHeight < 0
	if dibWidth != int32(width) || dibHeight != int32(height*2) && dibHeight != -int32(height*2) ||
		order.Uint16(data[12:]) != 1 {
		return nil, errors.New("invalid ICO bitmap dimensions or planes")
	}
	depth := int(order.Uint16(data[14:]))
	switch depth {
	case 1, 2, 4, 8, 16, 24, 32:
	default:
		return nil, errors.New("unsupported ICO bitmap depth")
	}
	colours := order.Uint32(data[32:])
	if depth <= 8 {
		if colours == 0 {
			colours = 1 << depth
		}
		if colours > 1<<depth {
			return nil, errors.New("invalid ICO bitmap palette size")
		}
	} else if colours > 256 {
		return nil, errors.New("invalid ICO bitmap palette size")
	}

	compression := order.Uint32(data[16:])
	dataOffset := int(headerLen)
	alphaChannel := depth == 32 && compression == 0
	explicitAlpha := false
	rgb565 := false
	switch {
	case compression == 0: // BI_RGB
	case compression == 3 && (depth == 32 || depth == 16): // BI_BITFIELDS
		if headerLen == dibHeaderSize {
			dataOffset += 12
		}
		if len(data) < dataOffset {
			return nil, io.ErrUnexpectedEOF
		}
		r, g, b := order.Uint32(data[40:]), order.Uint32(data[44:]), order.Uint32(data[48:])
		switch {
		case depth == 16 && r == 0xf800 && g == 0x07e0 && b == 0x1f:
			rgb565 = true
		case depth == 16 && r == 0x7c00 && g == 0x03e0 && b == 0x1f:
		case depth == 32 && r == 0xff0000 && g == 0xff00 && b == 0xff:
		default:
			return nil, errors.New("unsupported ICO bitmap channel masks")
		}
		if headerLen >= 56 {
			alpha := order.Uint32(data[52:])
			switch {
			case alpha == 0:
			case depth == 32 && alpha == 0xff000000:
				explicitAlpha = true
			default:
				return nil, errors.New("unsupported ICO bitmap alpha mask")
			}
		}
	default:
		return nil, errors.New("unsupported ICO bitmap compression")
	}

	paletteSize := int(colours) * 4
	pixelEnd := dataOffset + paletteSize + dibStride(width, depth)*height
	maskStride := dibStride(width, 1)
	maskEnd := pixelEnd + maskStride*height
	if len(data) < pixelEnd || len(data) < maskEnd && (depth != 32 || len(data) != pixelEnd) {
		return nil, io.ErrUnexpectedEOF
	}

	palette := data[dataOffset : dataOffset+paletteSize]
	pixels := data[dataOffset+paletteSize : pixelEnd]
	stride := dibStride(width, depth)
	// Legacy 32-bit icons can leave the entire fourth channel zero.
	// In that case use the AND mask, just as for lower bit depths.
	useAlpha := explicitAlpha
	if alphaChannel {
		for i := 3; i < len(pixels); i += 4 {
			if pixels[i] != 0 {
				useAlpha = true
				break
			}
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for row := range height {
		y := row
		if !topDown {
			y = height - 1 - row
		}
		line := pixels[row*stride : (row+1)*stride]
		for x := range width {
			c := color.NRGBA{A: 255}
			switch depth {
			case 1, 2, 4, 8:
				bit := x * depth
				index := int(line[bit/8]>>(8-depth-bit%8)) & ((1 << depth) - 1)
				if index >= int(colours) {
					return nil, errors.New("ICO palette index out of range")
				}
				p := palette[index*4:]
				c.R, c.G, c.B = p[2], p[1], p[0]
			case 16:
				v := int(order.Uint16(line[x*2:]))
				c.B = byte((v & 31) * 255 / 31)
				if rgb565 {
					c.R, c.G = byte((v>>11)*255/31), byte((v>>5&63)*255/63)
				} else {
					c.R, c.G = byte((v>>10&31)*255/31), byte((v>>5&31)*255/31)
				}
			case 24, 32:
				p := line[x*(depth/8):]
				c.R, c.G, c.B = p[2], p[1], p[0]
				if useAlpha {
					c.A = p[3]
				}
			}
			if !useAlpha && len(data) >= maskEnd && data[pixelEnd+row*maskStride+x/8]&(0x80>>(x%8)) != 0 {
				c.A = 0
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img, nil
}

func writeICO(ctx context.Context, dst *os.File, images []image.Image) error {
	order := binary.LittleEndian
	directory := make([]byte, icoHeaderSize+len(images)*icoEntrySize)
	order.PutUint16(directory[2:], 1)
	order.PutUint16(directory[4:], uint16(len(images)))
	offset := uint32(len(directory))
	for i, img := range images {
		size := img.Bounds().Size()
		length := uint32(icoDIBSize(size))
		entry := directory[icoHeaderSize+i*icoEntrySize:]
		entry[0], entry[1] = byte(size.X), byte(size.Y) // 256 is stored as zero.
		order.PutUint16(entry[4:], 1)
		order.PutUint16(entry[6:], 32)
		order.PutUint32(entry[8:], length)
		order.PutUint32(entry[12:], offset)
		offset += length
	}
	if _, err := dst.Write(directory); err != nil {
		return err
	}
	for _, img := range images {
		if err := writeICODIB(ctx, dst, img); err != nil {
			return err
		}
	}
	return nil
}

func icoDIBSize(size image.Point) int {
	return dibHeaderSize + (size.X*4+dibStride(size.X, 1))*size.Y
}

func writeICODIB(ctx context.Context, dst io.Writer, img image.Image) error {
	rect := img.Bounds()
	width, height := rect.Dx(), rect.Dy()
	data := make([]byte, icoDIBSize(rect.Size()))
	order := binary.LittleEndian
	order.PutUint32(data, dibHeaderSize)
	order.PutUint32(data[4:], uint32(width))
	order.PutUint32(data[8:], uint32(height*2))
	order.PutUint16(data[12:], 1)
	order.PutUint16(data[14:], 32)
	order.PutUint32(data[20:], uint32(width*height*4))
	pixels := data[dibHeaderSize : dibHeaderSize+width*height*4]
	mask := data[dibHeaderSize+len(pixels):]
	maskStride := dibStride(width, 1)
	for row := range height {
		if err := ctx.Err(); err != nil {
			return err
		}
		y := rect.Max.Y - 1 - row
		for x := range width {
			c := color.NRGBAModel.Convert(img.At(rect.Min.X+x, y)).(color.NRGBA)
			pos := (row*width + x) * 4
			pixels[pos], pixels[pos+1], pixels[pos+2], pixels[pos+3] = c.B, c.G, c.R, c.A
			if c.A == 0 {
				mask[row*maskStride+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	_, err := dst.Write(data)
	return err
}
