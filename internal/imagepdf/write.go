// Package imagepdf writes and extracts lossless image PDFs and renders a
// bounded subset of classic PDF pages containing text, paths and images.
package imagepdf

import (
	"bufio"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"reflect"
)

// ErrUnsupported identifies a PDF feature or size outside the supported subset.
var ErrUnsupported = errors.New("unsupported image PDF")

// ErrInvalid identifies malformed PDF or raster data.
var ErrInvalid = errors.New("invalid image PDF")

const (
	maxFileSize    = 128 << 20
	maxSampleBytes = 512 << 20
	maxPixels      = 32_000_000
	maxDimension   = 32_768
	maxPages       = 4096
	maxObjects     = 32_768
	maxDPI         = 65_535
	maxPagePoints  = 14_400
)

// Write stores the images in order, one per page, with the given physical DPI.
// It publishes the file only after all pages have been written successfully.
func Write(ctx context.Context, path string, images []image.Image, dpi int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(images) < 1 || len(images) > maxPages || dpi < 1 || dpi > maxDPI {
		return fmt.Errorf("%w: image count or DPI outside supported limits", ErrUnsupported)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".imagepdf-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	buffer := bufio.NewWriterSize(temp, 64<<10)
	writer := &pdfWriter{out: buffer, offsets: make([]int64, 1, 4+len(images)*6)}
	err = writer.document(ctx, images, dpi)
	if err == nil {
		err = buffer.Flush()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

type pdfWriter struct {
	out     io.Writer
	offsets []int64
	offset  int64
	err     error
}

func (p *pdfWriter) Write(data []byte) (int, error) {
	if p.err != nil {
		return 0, p.err
	}
	if p.offset+int64(len(data)) > maxFileSize {
		p.err = fmt.Errorf("%w: file exceeds size limit", ErrUnsupported)
		return 0, p.err
	}
	n, err := p.out.Write(data)
	p.offset += int64(n)
	p.err = err
	return n, err
}

func (p *pdfWriter) print(format string, args ...any) {
	fmt.Fprintf(p, format, args...)
}

func (p *pdfWriter) startObject() int {
	id := len(p.offsets)
	p.offsets = append(p.offsets, p.offset)
	p.print("%d 0 obj\n", id)
	return id
}

func (p *pdfWriter) object(format string, args ...any) int {
	id := p.startObject()
	p.print(format, args...)
	p.print("\nendobj\n")
	return id
}

func (p *pdfWriter) document(ctx context.Context, images []image.Image, dpi int) error {
	p.print("%%PDF-1.7\n%%\xE2\xE3\xCF\xD3\n")
	root := p.object("<< /Type /Catalog /Pages 2 0 R >>")
	// Reserve the page tree object. Its child references are written last.
	p.offsets = append(p.offsets, 0)
	info := p.object("<< /Author (Ignacio Montenegro) >>")
	pages := make([]int, 0, len(images))
	var total int64
	for i, img := range images {
		page, err := p.page(ctx, img, dpi, &total)
		if err != nil {
			return fmt.Errorf("page %d: %w", i+1, err)
		}
		pages = append(pages, page)
	}
	p.offsets[2] = p.offset
	p.print("2 0 obj\n<< /Type /Pages /Count %d /Kids [", len(pages))
	for _, page := range pages {
		p.print(" %d 0 R", page)
	}
	p.print(" ] >>\nendobj\n")
	xref := p.offset
	p.print("xref\n0 %d\n0000000000 65535 f \n", len(p.offsets))
	for _, offset := range p.offsets[1:] {
		p.print("%010d 00000 n \n", offset)
	}
	p.print("trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(p.offsets), root, info, xref)
	return p.err
}

func (p *pdfWriter) page(ctx context.Context, img image.Image, dpi int, total *int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if img == nil || (reflect.ValueOf(img).Kind() == reflect.Pointer && reflect.ValueOf(img).IsNil()) {
		return 0, fmt.Errorf("%w: missing image", ErrInvalid)
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if !validDimensions(w, h) || bounds.Empty() {
		return 0, fmt.Errorf("%w: image dimensions outside supported limits", ErrUnsupported)
	}
	width, height := 72*float64(w)/float64(dpi), 72*float64(h)/float64(dpi)
	if width > maxPagePoints || height > maxPagePoints {
		return 0, fmt.Errorf("%w: page size outside supported limits", ErrUnsupported)
	}
	components, depth, alpha, err := sampleFormat(ctx, img, bounds)
	if err != nil {
		return 0, err
	}
	space := "DeviceRGB"
	if components == 1 {
		space = "DeviceGray"
	}
	samples := components
	if alpha {
		samples++
	}
	*total += int64(w) * int64(h) * int64(samples*depth/8)
	if *total > maxSampleBytes {
		return 0, fmt.Errorf("%w: document exceeds sample limit", ErrUnsupported)
	}
	var mask string
	if alpha {
		id, err := p.imageStream(ctx, img, bounds, "DeviceGray", 1, depth, true, "")
		if err != nil {
			return 0, err
		}
		mask = fmt.Sprintf(" /SMask %d 0 R", id)
	}
	id, err := p.imageStream(ctx, img, bounds, space, components, depth, false, mask)
	if err != nil {
		return 0, err
	}
	content := fmt.Sprintf("q\n%.10f 0 0 %.10f 0 0 cm\n/Im0 Do\nQ\n", width, height)
	contents := p.object("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
	page := p.object("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.10f %.10f] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>", width, height, id, contents)
	return page, p.err
}

func validDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= maxDimension && h <= maxDimension && int64(w)*int64(h) <= maxPixels
}

func sampleFormat(ctx context.Context, img image.Image, bounds image.Rectangle) (components, depth int, alpha bool, err error) {
	components, depth = 1, 8
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return 0, 0, false, err
		}
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := pixelAt(img, x, y)
			if c.R != c.G || c.R != c.B {
				components = 3
			}
			if c.R%257 != 0 || c.G%257 != 0 || c.B%257 != 0 || c.A%257 != 0 {
				depth = 16
			}
			alpha = alpha || c.A != 0xffff
			if components == 3 && depth == 16 && alpha {
				return components, depth, alpha, nil
			}
		}
	}
	return components, depth, alpha, nil
}

// Access common raster types without allocating a boxed color on every pass.
// The generic At path also handles palettes with straight-alpha colors.
func pixelAt(img image.Image, x, y int) color.NRGBA64 {
	switch src := img.(type) {
	case *image.NRGBA:
		return expand(src.NRGBAAt(x, y))
	case *image.NRGBA64:
		return src.NRGBA64At(x, y)
	case *image.RGBA:
		return straightRGBA(src.RGBAAt(x, y).RGBA())
	case *image.RGBA64:
		return straightRGBA(src.RGBA64At(x, y).RGBA())
	case *image.Gray16:
		v := src.Gray16At(x, y).Y
		return color.NRGBA64{R: v, G: v, B: v, A: 65535}
	case *image.YCbCr:
		return straightRGBA(src.YCbCrAt(x, y).RGBA())
	}
	return straightColor(img.At(x, y))
}

func expand(c color.NRGBA) color.NRGBA64 {
	return color.NRGBA64{R: uint16(c.R) * 257, G: uint16(c.G) * 257, B: uint16(c.B) * 257, A: uint16(c.A) * 257}
}

func straightColor(c color.Color) color.NRGBA64 {
	switch c := c.(type) {
	case color.NRGBA64:
		return c
	case color.NRGBA:
		return expand(c)
	}
	return straightRGBA(c.RGBA())
}

func straightRGBA(r, g, b, a uint32) color.NRGBA64 {
	if a == 65535 {
		return color.NRGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: 65535}
	}
	if a == 0 {
		return color.NRGBA64{}
	}
	// Round up to preserve Go's premultiplied samples after reassociation.
	unpremultiply := func(v uint32) uint16 { return uint16((v*65535 + a - 1) / a) }
	return color.NRGBA64{R: unpremultiply(r), G: unpremultiply(g), B: unpremultiply(b), A: uint16(a)}
}

func (p *pdfWriter) imageStream(ctx context.Context, img image.Image, bounds image.Rectangle, space string, components, depth int, alpha bool, mask string) (int, error) {
	id := p.startObject()
	w, h := bounds.Dx(), bounds.Dy()
	p.print("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /%s /BitsPerComponent %d /Filter /FlateDecode /DecodeParms << /Predictor 15 /Colors %d /BitsPerComponent %d /Columns %d >> /Length %d 0 R%s >>\nstream\n", w, h, space, depth, components, depth, w, id+1, mask)
	start := p.offset
	compressed := zlib.NewWriter(p)
	err := writeSamples(ctx, compressed, img, bounds, components, depth, alpha)
	closeErr := compressed.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	length := p.offset - start
	p.print("\nendstream\nendobj\n")
	p.object("%d", length)
	return id, p.err
}

func writeSamples(ctx context.Context, out io.Writer, img image.Image, bounds image.Rectangle, components, depth int, alpha bool) error {
	stride := components * (depth / 8)
	row := make([]byte, bounds.Dx()*stride+1)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		index := 1
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := pixelAt(img, x, y)
			channels := [3]uint16{c.R, c.G, c.B}
			if alpha {
				channels[0] = c.A
			}
			for _, channel := range channels[:components] {
				row[index] = byte(channel >> 8)
				index++
				if depth == 16 {
					row[index] = byte(channel)
					index++
				}
			}
		}
		// PNG Sub prediction keeps flat colors and horizontal gradients compact.
		row[0] = 1
		for i := len(row) - 1; i > stride; i-- {
			row[i] -= row[i-stride]
		}
		if _, err := out.Write(row); err != nil {
			return err
		}
	}
	return nil
}
