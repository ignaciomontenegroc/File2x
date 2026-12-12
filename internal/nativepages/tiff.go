package nativepages

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"sort"
)

const (
	tiffWidth       = 256
	tiffHeight      = 257
	tiffStripOffset = 273
	tiffRows        = 278
	tiffStripSize   = 279
	tiffPlanar      = 284
	tiffTileWidth   = 322
	tiffTileHeight  = 323
	tiffTileOffset  = 324
	tiffTileSize    = 325

	tiffShort = 3
	tiffLong  = 4
)

func tiffPages(src *source) ([]page, error) {
	var header [8]byte
	if _, err := src.ReadAt(header[:], 0); err != nil {
		return nil, err
	}
	var order binary.ByteOrder
	switch string(header[:4]) {
	case "II\x2a\x00":
		order = binary.LittleEndian
	case "MM\x00\x2a":
		order = binary.BigEndian
	default:
		return nil, errors.New("invalid or unsupported classic TIFF header")
	}

	var pages []page
	seen := make(map[int64]bool)
	for offset := int64(order.Uint32(header[4:])); offset != 0; {
		if seen[offset] {
			return nil, errors.New("cyclic TIFF directory chain")
		}
		if len(pages) == maxPages {
			return nil, errors.New("TIFF directory count exceeds the limit")
		}
		seen[offset] = true
		dir, err := readTIFFDirectory(src, order, offset)
		if err != nil {
			return nil, fmt.Errorf("TIFF directory %d: %w", len(pages)+1, err)
		}
		width, err := dir.scalar(tiffWidth)
		if err != nil {
			return nil, err
		}
		height, err := dir.scalar(tiffHeight)
		if err != nil {
			return nil, err
		}
		if width == 0 || height == 0 || width > maxDimension || height > maxDimension {
			return nil, errors.New("invalid or oversized TIFF dimensions")
		}
		orientation, err := dir.scalarDefault(274, 1)
		if err != nil || orientation < 1 || orientation > 8 {
			return nil, errors.New("invalid TIFF orientation")
		}
		w, h := int(width), int(height)
		if orientation >= 5 {
			w, h = h, w
		}
		pages = append(pages, page{w, h, func() (image.Image, error) {
			return dir.decode(src, int(width), int(height), orientation)
		}})
		offset = dir.next
	}
	if len(pages) == 0 {
		return nil, errors.New("TIFF has no image directories")
	}
	return pages, nil
}

func (d tiffDirectory) scalarDefault(tag uint16, fallback uint32) (uint32, error) {
	if d.value(tag) == nil {
		return fallback, nil
	}
	return d.scalar(tag)
}

type tiffDirectory struct {
	order   binary.ByteOrder
	entries []byte
	next    int64
}

func readTIFFDirectory(src *source, order binary.ByteOrder, offset int64) (tiffDirectory, error) {
	var dir tiffDirectory
	if offset < 8 || !src.contains(offset, 2) {
		return dir, errors.New("invalid TIFF directory offset")
	}
	var head [2]byte
	if _, err := src.ReadAt(head[:], offset); err != nil {
		return dir, err
	}
	count := int(order.Uint16(head[:]))
	length := count*12 + 4
	if count == 0 || count > 4096 || !src.contains(offset+2, int64(length)) {
		return dir, errors.New("invalid TIFF directory length")
	}
	data := make([]byte, length)
	if _, err := src.ReadAt(data, offset+2); err != nil {
		return dir, err
	}
	dir = tiffDirectory{order: order, entries: data[:length-4], next: int64(order.Uint32(data[length-4:]))}

	// Widths for the classic TIFF field types 1 through 13.
	typeSizes := [...]int64{0, 1, 1, 2, 4, 8, 1, 1, 2, 4, 8, 4, 8, 4}
	var previousTag int = -1
	for entry := range count {
		value := dir.entries[entry*12 : entry*12+12]
		tag := int(order.Uint16(value))
		if tag <= previousTag {
			return tiffDirectory{}, errors.New("TIFF directory tags are not strictly ordered")
		}
		previousTag = tag
		typ := order.Uint16(value[2:])
		if typ == 0 || int(typ) >= len(typeSizes) {
			continue
		}
		size := int64(order.Uint32(value[4:])) * typeSizes[typ]
		if size > 4 {
			pos := int64(order.Uint32(value[8:]))
			if pos < 8 || !src.contains(pos, size) {
				return tiffDirectory{}, fmt.Errorf("TIFF tag %d points outside the file", tag)
			}
		}
	}
	return dir, nil
}

func (d tiffDirectory) value(tag uint16) []byte {
	count := len(d.entries) / 12
	i := sort.Search(count, func(i int) bool { return d.order.Uint16(d.entries[i*12:]) >= tag })
	if i == count || d.order.Uint16(d.entries[i*12:]) != tag {
		return nil
	}
	return d.entries[i*12 : i*12+12]
}

func (d tiffDirectory) scalar(tag uint16) (uint32, error) {
	e := d.value(tag)
	if e == nil {
		return 0, nil
	}
	typ := d.order.Uint16(e[2:])
	if d.order.Uint32(e[4:]) != 1 || typ != tiffShort && typ != tiffLong {
		return 0, fmt.Errorf("invalid TIFF scalar tag %d", tag)
	}
	if typ == tiffShort {
		return uint32(d.order.Uint16(e[8:])), nil
	}
	return d.order.Uint32(e[8:]), nil
}

type tiffBlockValues struct {
	data   []byte
	order  binary.ByteOrder
	stride int
}

func (v tiffBlockValues) at(index int) int64 {
	data := v.data[index*v.stride:]
	if v.stride == 2 {
		return int64(v.order.Uint16(data))
	}
	return int64(v.order.Uint32(data))
}

func (d tiffDirectory) blocks(src *source, tag uint16, count int) (tiffBlockValues, error) {
	var values tiffBlockValues
	e := d.value(tag)
	if e == nil || d.order.Uint32(e[4:]) != uint32(count) {
		return values, fmt.Errorf("invalid TIFF block count for tag %d", tag)
	}
	switch d.order.Uint16(e[2:]) {
	case tiffShort:
		values.stride = 2
	case tiffLong:
		values.stride = 4
	default:
		return values, fmt.Errorf("invalid TIFF block type for tag %d", tag)
	}
	values.order = d.order
	length := count * values.stride
	if length <= 4 {
		values.data = e[8 : 8+length]
	} else {
		values.data = make([]byte, length)
		if _, err := src.ReadAt(values.data, int64(d.order.Uint32(e[8:]))); err != nil {
			return values, err
		}
	}
	return values, nil
}

func writeTIFF(ctx context.Context, dst *os.File, images []image.Image) error {
	const headerSize = 8
	if _, err := dst.Write([]byte{'I', 'I', 42, 0, headerSize, 0, 0, 0}); err != nil {
		return err
	}
	offset := uint32(headerSize)
	for i, img := range images {
		depth := 8
		switch img.ColorModel() {
		case color.NRGBA64Model, color.RGBA64Model, color.Gray16Model, color.Alpha16Model:
			depth = 16
		}
		size := img.Bounds().Size()
		dir, next := makeTIFFDirectory(offset, uint32(size.X), uint32(size.Y), uint32(depth), i == len(images)-1)
		if _, err := dst.Write(dir); err != nil {
			return err
		}
		if err := writeTIFFPixels(ctx, dst, img, depth); err != nil {
			return err
		}
		offset = next
	}
	return nil
}

func makeTIFFDirectory(start, width, height, depth uint32, last bool) ([]byte, uint32) {
	const (
		entryCount  = 14
		fixedLength = 2 + entryCount*12 + 4
	)
	order := binary.LittleEndian
	bytesPerRow := width * (depth / 2) // Four samples per pixel.
	rowsPerStrip := min(height, max(1, (64<<10)/bytesPerRow))
	stripCount := (height + rowsPerStrip - 1) / rowsPerStrip
	samplesOffset := start + fixedLength
	resolutionOffset := samplesOffset + 8
	stripOffsets := resolutionOffset + 8
	stripSizes := stripOffsets
	pixelStart := stripOffsets
	if stripCount > 1 {
		stripSizes += 4 * stripCount
		pixelStart += 8 * stripCount
	}

	dir := make([]byte, 0, pixelStart-start)
	dir = order.AppendUint16(dir, entryCount)
	add := func(tag, typ uint16, count, value uint32) {
		dir = order.AppendUint16(dir, tag)
		dir = order.AppendUint16(dir, typ)
		dir = order.AppendUint32(dir, count)
		dir = order.AppendUint32(dir, value)
	}
	add(tiffWidth, tiffLong, 1, width)
	add(tiffHeight, tiffLong, 1, height)
	add(258, tiffShort, 4, samplesOffset) // BitsPerSample
	add(259, tiffShort, 1, 1)             // Compression: none
	add(262, tiffShort, 1, 2)             // PhotometricInterpretation: RGB
	if stripCount == 1 {
		add(tiffStripOffset, tiffLong, 1, pixelStart)
	} else {
		add(tiffStripOffset, tiffLong, stripCount, stripOffsets)
	}
	add(277, tiffShort, 1, 4) // SamplesPerPixel
	add(tiffRows, tiffLong, 1, rowsPerStrip)
	if stripCount == 1 {
		add(tiffStripSize, tiffLong, 1, height*bytesPerRow)
	} else {
		add(tiffStripSize, tiffLong, stripCount, stripSizes)
	}
	add(282, 5, 1, resolutionOffset) // XResolution
	add(283, 5, 1, resolutionOffset) // YResolution
	add(tiffPlanar, tiffShort, 1, 1) // Chunky sample layout
	add(296, tiffShort, 1, 2)        // ResolutionUnit: inches
	add(338, tiffShort, 1, 2)        // ExtraSamples: unassociated alpha
	next := pixelStart + bytesPerRow*height
	if last {
		next = 0
	}
	dir = order.AppendUint32(dir, next)
	for range 4 {
		dir = order.AppendUint16(dir, uint16(depth))
	}
	dir = order.AppendUint32(dir, 72)
	dir = order.AppendUint32(dir, 1)
	if stripCount > 1 {
		for i := range stripCount {
			dir = order.AppendUint32(dir, pixelStart+i*rowsPerStrip*bytesPerRow)
		}
		for i := range stripCount {
			dir = order.AppendUint32(dir, min(rowsPerStrip, height-i*rowsPerStrip)*bytesPerRow)
		}
	}
	return dir, next
}

func writeTIFFPixels(ctx context.Context, dst io.Writer, img image.Image, depth int) error {
	rect := img.Bounds()
	rowSize := rect.Dx() * (depth / 2)
	row := make([]byte, 0, rowSize)
	nrgba, direct := img.(*image.NRGBA)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		row = row[:0]
		switch {
		case direct:
			i := nrgba.PixOffset(rect.Min.X, y)
			row = nrgba.Pix[i : i+rowSize]
		case depth == 16:
			for x := rect.Min.X; x < rect.Max.X; x++ {
				c := color.NRGBA64Model.Convert(img.At(x, y)).(color.NRGBA64)
				row = binary.LittleEndian.AppendUint16(row, c.R)
				row = binary.LittleEndian.AppendUint16(row, c.G)
				row = binary.LittleEndian.AppendUint16(row, c.B)
				row = binary.LittleEndian.AppendUint16(row, c.A)
			}
		default:
			for x := rect.Min.X; x < rect.Max.X; x++ {
				c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				row = append(row, c.R, c.G, c.B, c.A)
			}
		}
		if _, err := dst.Write(row); err != nil {
			return err
		}
	}
	return nil
}
