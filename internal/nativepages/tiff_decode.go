package nativepages

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math/bits"
)

type tiffRaster struct {
	order                           binary.ByteOrder
	width, height                   int
	orientation, photo, compression uint32
	depth, samples                  int
	predict, reverse, associated    bool
	palette                         []color.NRGBA64
	small                           *image.NRGBA
	large                           *image.NRGBA64
}

func (d tiffDirectory) decode(src *source, width, height int, orientation uint32) (image.Image, error) {
	r := tiffRaster{order: d.order, width: width, height: height, orientation: orientation}
	if err := r.readFormat(src, d); err != nil {
		return nil, err
	}
	blocks, err := d.layout(src, width, height)
	if err != nil {
		return nil, err
	}
	if orientation >= 5 {
		width, height = height, width
	}
	rect := image.Rect(0, 0, width, height)
	var img image.Image
	if r.depth == 16 || r.photo == 3 {
		r.large = image.NewNRGBA64(rect)
		img = r.large
	} else {
		r.small = image.NewNRGBA(rect)
		img = r.small
	}

	row := make([]byte, (blocks.width*r.depth*r.samples+7)/8)
	var decoder tiffDecoder
	defer decoder.close()
	for i := range blocks.count {
		x, y := i%blocks.across*blocks.width, i/blocks.across*blocks.height
		n := blocks.height
		if !blocks.tiled {
			n = min(n, r.height-y)
		}
		input := io.NewSectionReader(src, blocks.offsets.at(i), blocks.sizes.at(i))
		data, err := decoder.open(input, r.compression)
		if err != nil {
			return nil, fmt.Errorf("TIFF block %d: %w", i+1, err)
		}
		for j := range n {
			if err := src.ctx.Err(); err != nil {
				return nil, err
			}
			if _, err := io.ReadFull(data, row); err != nil {
				return nil, fmt.Errorf("TIFF block %d row %d: %w", i+1, j+1, err)
			}
			if y+j < r.height {
				r.drawRow(row, x, y+j, min(blocks.width, r.width-x))
			}
		}
		// Check the compressed stream terminator and checksum. Never drain
		// unbounded output when a block expands beyond its stated geometry.
		if r.compression != 1 {
			if _, err := io.ReadFull(data, row[:1]); err != io.EOF {
				if err == nil {
					err = errors.New("too much decompressed data")
				}
				return nil, fmt.Errorf("TIFF block %d: %w", i+1, err)
			}
		}
	}
	return img, nil
}

type tiffLayout struct {
	tiled                        bool
	width, height, across, count int
	offsets, sizes               tiffBlockValues
}

func (d tiffDirectory) layout(src *source, width, height int) (tiffLayout, error) {
	b := tiffLayout{width: width, height: height}
	offsetTag, sizeTag := uint16(tiffStripOffset), uint16(tiffStripSize)
	b.tiled = d.value(tiffTileWidth) != nil || d.value(tiffTileHeight) != nil
	if b.tiled {
		offsetTag, sizeTag = tiffTileOffset, tiffTileSize
		w, errW := d.scalar(tiffTileWidth)
		h, errH := d.scalar(tiffTileHeight)
		if errW != nil || errH != nil || w < 8 || h < 8 || w > maxDimension || h > maxDimension {
			return b, errors.New("invalid TIFF tile dimensions")
		}
		b.width, b.height = int(w), int(h)
	} else {
		rows, err := d.scalarDefault(tiffRows, uint32(height))
		if err != nil || rows == 0 {
			return b, errors.New("invalid TIFF rows per strip")
		}
		b.height = int(min(rows, uint32(height)))
	}
	b.across = (width + b.width - 1) / b.width
	b.count = b.across * ((height + b.height - 1) / b.height)
	if b.tiled && int64(b.count)*int64(b.width)*int64(b.height) > 2*maxPixels {
		return b, errors.New("TIFF tile padding exceeds the pixel limit")
	}
	var err error
	b.offsets, err = d.blocks(src, offsetTag, b.count)
	if err != nil {
		return b, err
	}
	b.sizes, err = d.blocks(src, sizeTag, b.count)
	if err != nil {
		return b, err
	}
	for i := range b.count {
		pos, size := b.offsets.at(i), b.sizes.at(i)
		rows := b.height
		if !b.tiled && i == b.count-1 {
			rows = height - i*b.height
		}
		maxStored := int64(b.width)*int64(rows)*16 + 1024
		if pos < 8 || size <= 0 || size > maxStored || !src.contains(pos, size) {
			return b, fmt.Errorf("invalid TIFF data range for block %d", i+1)
		}
	}
	return b, nil
}

func (r *tiffRaster) readFormat(src *source, d tiffDirectory) error {
	planar, err := d.scalarDefault(tiffPlanar, 1)
	if err != nil || planar != 1 {
		return errors.New("unsupported TIFF planar sample layout")
	}
	fill, err := d.scalarDefault(266, 1)
	if err != nil || fill < 1 || fill > 2 {
		return errors.New("invalid TIFF fill order")
	}
	r.reverse = fill == 2
	r.compression, err = d.scalarDefault(259, 1)
	if err != nil {
		return err
	}
	switch r.compression {
	case 1, 5, 8, 32946, 32773:
	default:
		return fmt.Errorf("unsupported TIFF compression %d", r.compression)
	}
	count, err := d.scalarDefault(277, 1)
	if err != nil || count < 1 || count > 4 {
		return errors.New("unsupported TIFF sample count")
	}
	r.samples = int(count)
	r.depth = 1
	for _, tag := range []uint16{258, 339} { // BitsPerSample, SampleFormat
		entry := d.value(tag)
		if entry == nil {
			continue
		}
		n := r.samples
		if d.order.Uint32(entry[4:]) == 1 {
			n = 1
		}
		values, err := d.blocks(src, tag, n)
		if err != nil {
			return err
		}
		for i := range n {
			if values.at(i) != values.at(0) || tag == 339 && values.at(i) != 1 {
				return errors.New("TIFF samples must be uniform unsigned integers")
			}
		}
		if tag == 258 {
			r.depth = int(values.at(0))
		}
	}
	switch r.depth {
	case 1, 2, 4:
		if r.samples != 1 {
			return errors.New("unsupported packed TIFF samples")
		}
	case 8, 16:
	default:
		return fmt.Errorf("unsupported TIFF bit depth %d", r.depth)
	}
	predictor, err := d.scalarDefault(317, 1)
	if err != nil || predictor != 1 && (predictor != 2 || r.depth < 8) {
		return errors.New("unsupported TIFF predictor")
	}
	r.predict = predictor == 2
	r.photo, err = d.scalarDefault(262, 0)
	if err != nil {
		return err
	}
	switch r.photo {
	case 0, 1, 2:
		channels := 1
		if r.photo == 2 {
			channels = 3
		}
		if r.samples == channels+1 {
			alpha, err := d.scalarDefault(338, 2)
			if err != nil || alpha > 2 {
				return errors.New("unsupported TIFF extra sample")
			}
			r.associated = alpha == 1
		} else if r.samples != channels {
			return errors.New("invalid TIFF channel count")
		}
	case 3:
		if r.samples != 1 {
			return errors.New("invalid TIFF palette channels")
		}
		n := 1 << r.depth
		table, err := d.blocks(src, 320, 3*n)
		if err != nil || table.stride != 2 {
			return errors.New("invalid TIFF color map")
		}
		r.palette = make([]color.NRGBA64, n)
		for i := range n {
			r.palette[i] = color.NRGBA64{R: uint16(table.at(i)), G: uint16(table.at(n + i)), B: uint16(table.at(2*n + i)), A: 65535}
		}
	case 5:
		ink, err := d.scalarDefault(332, 1)
		if r.samples != 4 || r.depth != 8 || err != nil || ink != 1 {
			return errors.New("unsupported TIFF ink layout")
		}
	default:
		return fmt.Errorf("unsupported TIFF photometric interpretation %d", r.photo)
	}
	return nil
}

func (r *tiffRaster) drawRow(row []byte, x, y, width int) {
	if r.reverse {
		for i, b := range row {
			row[i] = bits.Reverse8(b)
		}
	}
	if r.predict {
		if r.depth == 8 {
			for i := r.samples; i < len(row); i++ {
				row[i] += row[i-r.samples]
			}
		} else {
			for i := 2 * r.samples; i < len(row); i += 2 {
				r.order.PutUint16(row[i:], r.order.Uint16(row[i:])+r.order.Uint16(row[i-2*r.samples:]))
			}
		}
	}
	for i := range width {
		c := r.pixel(row, i)
		u, v := x+i, y
		switch r.orientation {
		case 2:
			u = r.width - 1 - u
		case 3:
			u, v = r.width-1-u, r.height-1-v
		case 4:
			v = r.height - 1 - v
		case 5:
			u, v = v, u
		case 6:
			u, v = r.height-1-v, u
		case 7:
			u, v = r.height-1-v, r.width-1-u
		case 8:
			u, v = v, r.width-1-u
		}
		if r.large != nil {
			r.large.SetNRGBA64(u, v, c)
		} else {
			r.small.SetNRGBA(u, v, color.NRGBA{R: byte(c.R >> 8), G: byte(c.G >> 8), B: byte(c.B >> 8), A: byte(c.A >> 8)})
		}
	}
}

func (r *tiffRaster) pixel(row []byte, i int) color.NRGBA64 {
	var s [4]uint16
	switch r.depth {
	case 16:
		for j := range r.samples {
			s[j] = r.order.Uint16(row[2*(i*r.samples+j):])
		}
	case 8:
		for j := range r.samples {
			s[j] = uint16(row[i*r.samples+j])
		}
	default:
		bit := i * r.depth
		s[0] = uint16(row[bit/8]>>(8-r.depth-bit%8)) & ((1 << r.depth) - 1)
	}
	if r.photo == 3 {
		return r.palette[s[0]]
	}
	if r.photo == 5 {
		red, green, blue := color.CMYKToRGB(byte(s[0]), byte(s[1]), byte(s[2]), byte(s[3]))
		return color.NRGBA64{R: uint16(red) * 257, G: uint16(green) * 257, B: uint16(blue) * 257, A: 65535}
	}
	if r.depth < 16 {
		scale := uint16(65535 / ((1 << r.depth) - 1))
		for j := range r.samples {
			s[j] *= scale
		}
	}
	c := color.NRGBA64{R: s[0], G: s[1], B: s[2], A: 65535}
	if r.samples == 2 || r.samples == 4 {
		c.A = s[r.samples-1]
	}
	if r.photo != 2 {
		c.G, c.B = c.R, c.R
	}
	if r.associated {
		c.R, c.G, c.B = straight(c.R, c.A), straight(c.G, c.A), straight(c.B, c.A)
	}
	if r.photo == 0 {
		c.R, c.G, c.B = ^c.R, ^c.G, ^c.B
	}
	return c
}

func straight(v, a uint16) uint16 {
	if a == 0 {
		return 0
	}
	return uint16(min(65535, (uint32(v)*65535+uint32(a)/2)/uint32(a)))
}
