package imagepdf

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
)

type raster struct {
	data                []byte
	filter              name
	w, h, depth, colors int
	predictor           int
	interpolate         bool
	invert              [3]bool
	mask                *raster
	palette             []color.NRGBA
	colorKey            []uint16
}

func (d *pdfDocument) filter(values dict) (name, dict, error) {
	filter, parms := d.resolve(values["Filter"]), d.resolve(values["DecodeParms"])
	if filters, ok := filter.(array); ok {
		if len(filters) != 1 {
			return "", nil, fmt.Errorf("%w: filter chain", ErrUnsupported)
		}
		filter = d.resolve(filters[0])
	}
	if arr, ok := parms.(array); ok {
		if len(arr) != 1 {
			return "", nil, fmt.Errorf("%w: filter parameter array", ErrUnsupported)
		}
		parms = d.resolve(arr[0])
	}
	var kind name
	if filter != nil {
		var ok bool
		kind, ok = filter.(name)
		if !ok || kind == "" {
			return "", nil, ErrInvalid
		}
	}
	if parms == nil {
		return kind, nil, nil
	}
	p, ok := parms.(dict)
	if !ok || kind == "" {
		return "", nil, ErrInvalid
	}
	return kind, p, nil
}

func (d *pdfDocument) raster(object any, mask bool) (*raster, error) {
	values, data, err := d.stream(object)
	if err != nil {
		return nil, err
	}
	if values["Subtype"] != name("Image") || values["Type"] != nil && values["Type"] != name("XObject") {
		return nil, fmt.Errorf("%w: expected an image XObject", ErrUnsupported)
	}
	if err := allow(values, "Length", "Type", "Subtype", "Width", "Height", "ColorSpace",
		"BitsPerComponent", "Filter", "DecodeParms", "SMask", "Mask", "Decode", "Interpolate", "ImageMask", "Intent"); err != nil {
		return nil, err
	}
	if flag := d.resolve(values["ImageMask"]); flag != nil && flag != false {
		return nil, fmt.Errorf("%w: stencil image mask", ErrUnsupported)
	}
	if !optionalBool(d.resolve(values["Interpolate"])) {
		return nil, ErrInvalid
	}
	w, ok1 := d.resolve(values["Width"]).(int64)
	h, ok2 := d.resolve(values["Height"]).(int64)
	bits, ok3 := d.resolve(values["BitsPerComponent"]).(int64)
	if !ok1 || !ok2 || !ok3 || w <= 0 || h <= 0 {
		return nil, fmt.Errorf("%w: invalid raster dimensions or sample depth", ErrInvalid)
	}
	if w > maxDimension || h > maxDimension || !validDimensions(int(w), int(h)) {
		return nil, fmt.Errorf("%w: raster dimensions exceed limits", ErrUnsupported)
	}
	r := &raster{data: data, w: int(w), h: int(h), predictor: 1}
	r.interpolate, _ = d.resolve(values["Interpolate"]).(bool)
	switch bits {
	case 1, 2, 4, 8, 16:
		r.depth = int(bits)
	default:
		return nil, fmt.Errorf("%w: unsupported sample depth", ErrUnsupported)
	}
	space := d.resolve(values["ColorSpace"])
	switch space {
	case name("DeviceGray"):
		r.colors = 1
	case name("DeviceRGB"):
		r.colors = 3
	default:
		indexed, ok := space.(array)
		if !ok || mask {
			return nil, fmt.Errorf("%w: unsupported image color space", ErrUnsupported)
		}
		r.palette, err = d.palette(indexed, r.depth)
		if err != nil {
			return nil, err
		}
		r.colors = 1
	}
	if mask && r.colors != 1 {
		return nil, fmt.Errorf("%w: expected grayscale soft mask", ErrUnsupported)
	}
	filter, params, err := d.filter(values)
	if err != nil {
		return nil, err
	}
	r.filter = filter
	switch filter {
	case "":
	case "FlateDecode":
		if err := d.predictor(r, params); err != nil {
			return nil, err
		}
	case "DCTDecode":
		if mask || r.palette != nil || r.depth != 8 || len(params) != 0 || w*h > 16_000_000 {
			return nil, fmt.Errorf("%w: JPEG image options or dimensions", ErrUnsupported)
		}
	default:
		return nil, fmt.Errorf("%w: image filter /%s", ErrUnsupported, filter)
	}
	if decode := d.resolve(values["Decode"]); decode != nil {
		arr, ok := decode.(array)
		if !ok || len(arr) != 2*r.colors {
			return nil, fmt.Errorf("%w: image decode array", ErrUnsupported)
		}
		for i := 0; i < r.colors; i++ {
			a, ok1 := number(d.resolve(arr[2*i]))
			b, ok2 := number(d.resolve(arr[2*i+1]))
			if r.palette != nil && ok1 && ok2 && a == 0 && b == float64(int(1)<<r.depth-1) {
				continue
			}
			if r.palette != nil || !ok1 || !ok2 || !(a == 0 && b == 1 || a == 1 && b == 0) {
				return nil, fmt.Errorf("%w: image decode range", ErrUnsupported)
			}
			r.invert[i] = a == 1
		}
	}
	if value := d.resolve(values["Mask"]); value != nil {
		ranges, ok := value.(array)
		if !ok || mask || filter == "DCTDecode" || values["SMask"] != nil {
			return nil, fmt.Errorf("%w: image mask combination", ErrUnsupported)
		}
		if len(ranges) != 2*r.colors {
			return nil, fmt.Errorf("%w: color key length", ErrInvalid)
		}
		for i, v := range ranges {
			n, ok := d.resolve(v).(int64)
			if !ok || n < 0 || n >= 1<<r.depth || i%2 == 1 && uint16(n) < r.colorKey[i-1] {
				return nil, fmt.Errorf("%w: color key range", ErrInvalid)
			}
			r.colorKey = append(r.colorKey, uint16(n))
		}
	}
	if value := values["SMask"]; value != nil && value != name("None") {
		if mask {
			return nil, fmt.Errorf("%w: nested soft mask", ErrUnsupported)
		}
		softMask, err := d.raster(value, true)
		if err != nil {
			return nil, err
		}
		if softMask.w != r.w || softMask.h != r.h {
			return nil, fmt.Errorf("%w: soft mask dimensions", ErrUnsupported)
		}
		r.mask = softMask
	}
	return r, nil
}

func (d *pdfDocument) predictor(r *raster, parms dict) error {
	if err := allow(parms, "Predictor", "Colors", "Columns", "BitsPerComponent"); err != nil {
		return err
	}
	if value := d.resolve(parms["Predictor"]); value != nil {
		switch value {
		case int64(1), int64(2), int64(10), int64(11), int64(12), int64(13), int64(14), int64(15):
			r.predictor = int(value.(int64))
		default:
			return fmt.Errorf("%w: image predictor", ErrUnsupported)
		}
	}
	if r.predictor == 1 {
		return nil
	}
	for _, param := range []struct {
		key             name
		expected, usual int
	}{
		{"Colors", r.colors, 1},
		{"Columns", r.w, 1},
		{"BitsPerComponent", r.depth, 8},
	} {
		value := d.resolve(parms[param.key])
		if value == nil {
			value = int64(param.usual)
		}
		if value != int64(param.expected) {
			return fmt.Errorf("%w: predictor /%s conflicts with image dimensions", ErrInvalid, param.key)
		}
	}
	return nil
}

// byteStream reads a bounded page program or palette with no image predictors.
func (d *pdfDocument) byteStream(entry any, limit int) ([]byte, error) {
	values, raw, err := d.stream(entry)
	if err != nil {
		return nil, err
	}
	if err := allow(values, "Length", "Filter", "DecodeParms"); err != nil {
		return nil, err
	}
	filter, parameters, err := d.filter(values)
	if err != nil {
		return nil, err
	}
	if parameters != nil {
		return nil, fmt.Errorf("%w: stream decode parameters", ErrUnsupported)
	}
	switch filter {
	case "":
		if len(raw) > limit {
			return nil, fmt.Errorf("%w: stream exceeds size limit", ErrUnsupported)
		}
		return raw, nil
	case "FlateDecode":
		source := bytes.NewReader(raw)
		z, err := zlib.NewReader(source)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		defer z.Close()
		data, err := io.ReadAll(io.LimitReader(contextReader{d.ctx, z}, int64(limit)+1))
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if len(data) > limit {
			return nil, fmt.Errorf("%w: stream exceeds size limit", ErrUnsupported)
		}
		if source.Len() != 0 {
			return nil, fmt.Errorf("%w: trailing data in Flate stream", ErrInvalid)
		}
		return data, nil
	default:
		return nil, fmt.Errorf("%w: stream filter /%s", ErrUnsupported, filter)
	}
}

func (r *raster) rowBytes() int { return (r.w*r.colors*r.depth + 7) / 8 }
func (r *raster) size() int64   { return int64(r.rowBytes()) * int64(r.h) }

func (r *raster) rows(ctx context.Context, consume func(int, []byte)) error {
	source := bytes.NewReader(r.data)
	var input io.Reader = source
	if r.filter == "FlateDecode" {
		z, err := zlib.NewReader(source)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		defer z.Close()
		input = z
	} else if int64(len(r.data)) != r.size() {
		return fmt.Errorf("%w: raw image length does not match dimensions", ErrInvalid)
	}

	row := make([]byte, r.rowBytes())
	previous := make([]byte, len(row))
	stride := (r.colors*r.depth + 7) / 8
	for y := 0; y < r.h; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var method [1]byte
		if r.predictor >= 10 {
			if _, err := io.ReadFull(input, method[:]); err != nil {
				return fmt.Errorf("%w: truncated PNG predictor row: %v", ErrInvalid, err)
			}
			if method[0] > 4 {
				return fmt.Errorf("%w: unknown PNG predictor filter", ErrInvalid)
			}
		}
		if _, err := io.ReadFull(input, row); err != nil {
			return fmt.Errorf("%w: invalid image row: %v", ErrInvalid, err)
		}
		if consume == nil {
			continue
		}
		if r.predictor == 2 {
			undoTIFF(row, r.w*r.colors, r.colors, r.depth)
		} else if method[0] != 0 {
			undoPNG(row, previous, stride, method[0])
		}
		consume(y, row)
		row, previous = previous, row
	}
	// Reading to EOF checks the zlib checksum and detects surplus samples.
	var trailing [1]byte
	if _, err := io.ReadFull(input, trailing[:]); err != io.EOF || source.Len() != 0 {
		return fmt.Errorf("%w: excess image data or corrupt stream checksum", ErrInvalid)
	}
	return ctx.Err()
}

func undoTIFF(row []byte, samples, colors, depth int) {
	switch depth {
	case 8:
		for i := colors; i < len(row); i++ {
			row[i] += row[i-colors]
		}
	case 16:
		stride := 2 * colors
		for i := stride; i < len(row); i += 2 {
			sum := binary.BigEndian.Uint16(row[i:]) + binary.BigEndian.Uint16(row[i-stride:])
			binary.BigEndian.PutUint16(row[i:], sum)
		}
	default:
		mask := byte(1<<depth) - 1
		for i := colors; i < samples; i++ {
			bit := i * depth
			shift := 8 - depth - bit%8
			v := (uint16(row[bit/8]>>shift) + readSample(row, i-colors, depth)) & uint16(mask)
			row[bit/8] = row[bit/8]&^(mask<<shift) | byte(v)<<shift
		}
	}
}

func undoPNG(row, previous []byte, stride int, filter byte) {
	for i := range row {
		var left, upperLeft byte
		if i >= stride {
			left, upperLeft = row[i-stride], previous[i-stride]
		}
		up := previous[i]
		switch filter {
		case 1:
			row[i] += left
		case 2:
			row[i] += up
		case 3:
			row[i] += byte((int(left) + int(up)) / 2)
		case 4:
			row[i] += paeth(left, up, upperLeft)
		}
	}
}

func paeth(left, up, upperLeft byte) byte {
	a, b, c := int(left), int(up), int(upperLeft)
	p := a + b - c
	abs := func(x int) int { return max(x, -x) }
	da, db, dc := abs(p-a), abs(p-b), abs(p-c)
	if da <= db && da <= dc {
		return left
	}
	if db <= dc {
		return up
	}
	return upperLeft
}

func readSample(row []byte, i, depth int) uint16 {
	switch depth {
	case 16:
		return binary.BigEndian.Uint16(row[2*i:])
	case 8:
		return uint16(row[i])
	default:
		bit := i * depth
		return uint16(row[bit/8]>>(8-depth-bit%8)) & (1<<depth - 1)
	}
}

func (r *raster) sample(row []byte, x, component int) uint16 {
	ceiling := uint16(1<<r.depth - 1)
	n := readSample(row, x*r.colors+component, r.depth)
	if r.invert[component] {
		n = ceiling - n
	}
	return n * (65535 / ceiling)
}

// Color keys match encoded samples before inversion or palette lookup.
func (r *raster) alpha(row []byte, x int) uint16 {
	if r.colorKey == nil {
		return 65535
	}
	for c := 0; c < r.colors; c++ {
		n := readSample(row, x*r.colors+c, r.depth)
		if n < r.colorKey[2*c] || n > r.colorKey[2*c+1] {
			return 65535
		}
	}
	return 0
}

func (r *raster) decodeJPEG(ctx context.Context) (image.Image, error) {
	if len(r.data) < 4 || !bytes.HasSuffix(r.data, []byte{0xff, 0xd9}) {
		return nil, fmt.Errorf("%w: missing JPEG end marker", ErrInvalid)
	}
	config, err := jpeg.DecodeConfig(contextReader{ctx, bytes.NewReader(r.data)})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if config.Width != r.w || config.Height != r.h ||
		r.colors == 1 && config.ColorModel != color.GrayModel ||
		r.colors == 3 && config.ColorModel != color.YCbCrModel && config.ColorModel != color.RGBAModel {
		return nil, fmt.Errorf("%w: JPEG dimensions or color space differ from the PDF dictionary", ErrInvalid)
	}
	img, err := jpeg.Decode(contextReader{ctx, bytes.NewReader(r.data)})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return img, nil
}

func (r *raster) decode(ctx context.Context, keep bool) (image.Image, error) {
	var jpegImage image.Image
	if r.filter == "DCTDecode" {
		var err error
		jpegImage, err = r.decodeJPEG(ctx)
		if err != nil {
			return nil, err
		}
		if keep && r.mask == nil && r.invert == [3]bool{} {
			return jpegImage, nil
		}
	}
	if !keep {
		if jpegImage == nil {
			if err := r.rows(ctx, nil); err != nil {
				return nil, err
			}
		}
		if r.mask != nil {
			return nil, r.mask.rows(ctx, nil)
		}
		return nil, nil
	}

	bounds := image.Rect(0, 0, r.w, r.h)
	var result image.Image
	var pix []byte
	stride := 4
	if r.depth == 16 || r.mask != nil && r.mask.depth == 16 {
		out := image.NewNRGBA64(bounds)
		result, pix, stride = out, out.Pix, 8
	} else {
		out := image.NewNRGBA(bounds)
		result, pix = out, out.Pix
	}
	set := func(pixel []byte, channel int, sample uint16) {
		if stride == 8 {
			binary.BigEndian.PutUint16(pixel[2*channel:], sample)
		} else {
			pixel[channel] = byte(sample >> 8)
		}
	}
	if jpegImage != nil {
		for y := 0; y < r.h; y++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			row := pix[y*r.w*stride:]
			for x := 0; x < r.w; x++ {
				red, green, blue, alpha := jpegImage.At(x, y).RGBA()
				for i, sample := range [4]uint32{red, green, blue, alpha} {
					invert := i < r.colors && r.invert[i] || r.colors == 1 && i < 3 && r.invert[0]
					if invert {
						sample = 65535 - sample
					}
					set(row[x*stride:], i, uint16(sample))
				}
			}
		}
	} else {
		if err := r.rows(ctx, func(y int, row []byte) {
			dest := pix[y*r.w*stride:]
			for x := 0; x < r.w; x++ {
				target := dest[x*stride:]
				if r.palette != nil {
					index := int(readSample(row, x, r.depth))
					c := r.palette[min(index, len(r.palette)-1)]
					set(target, 0, uint16(c.R)*257)
					set(target, 1, uint16(c.G)*257)
					set(target, 2, uint16(c.B)*257)
				} else {
					red := r.sample(row, x, 0)
					green, blue := red, red
					if r.colors == 3 {
						green, blue = r.sample(row, x, 1), r.sample(row, x, 2)
					}
					set(target, 0, red)
					set(target, 1, green)
					set(target, 2, blue)
				}
				set(target, 3, r.alpha(row, x))
			}
		}); err != nil {
			return nil, err
		}
	}
	if r.mask != nil {
		if err := r.mask.rows(ctx, func(y int, row []byte) {
			dest := pix[y*r.w*stride:]
			for x := 0; x < r.w; x++ {
				set(dest[x*stride:], 3, r.mask.sample(row, x, 0))
			}
		}); err != nil {
			return nil, err
		}
	}
	return result, nil
}
