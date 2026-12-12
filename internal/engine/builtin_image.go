package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/imageorient"
	"github.com/ignaciomontenegroc/file2x/internal/imagepdf"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/nativeavif"
	"github.com/ignaciomontenegroc/file2x/internal/nativedoc"
	"github.com/ignaciomontenegroc/file2x/internal/nativeheic"
	"github.com/ignaciomontenegroc/file2x/internal/nativepages"
	"github.com/ignaciomontenegroc/file2x/internal/nativesvg"
	"github.com/ignaciomontenegroc/file2x/internal/nativewebp"
	"github.com/ignaciomontenegroc/file2x/internal/vp8encode"
)

const maxPixels = 48_000_000
const maxImageBytes = 256 << 20

func checkPixels(w, h int) error {
	if w < 1 || h < 1 {
		return errors.New("invalid image dimensions")
	}
	if w > 65535 || h > 65535 || w > maxPixels/h {
		return apperr.New(apperr.KindLimitExceeded, "image exceeds the 48 megapixel or 65535 pixel edge limit")
	}
	return nil
}

// Plan and render at the same resolution. Icon sets use a single supersampled
// raster that covers the largest requested entry, even for tiny viewBoxes.
func svgBounds(width, height int, icons []int) (int, int) {
	if len(icons) == 0 {
		return width, height
	}
	edge := 4 * slices.Max(icons)
	return edge, edge
}

func probeImage(ctx context.Context, path string, p *ProbeInfo, opts ProbeOptions) (err error) {
	validate := opts.OutputValidation
	p.Items = 1
	switch p.Format {
	case media.PDF:
		p.Pages, err = imagepdf.Probe(ctx, path)
		if err != nil && ctx.Err() == nil && validate {
			// Our text writer has its own integrity and page tree checks. Do not
			// accept corrupted output merely because it can still be rendered.
			p.Pages, err = nativedoc.ProbePDF(ctx, path)
		} else if err != nil && ctx.Err() == nil {
			p.Pages, err = imagepdf.ProbeRendered(ctx, path)
			if err != nil && ctx.Err() == nil {
				if pages, docErr := nativedoc.ProbePDF(ctx, path); docErr == nil {
					p.Metadata = map[string]string{"conversion_unavailable": err.Error()}
					p.Pages, err = pages, nil
				}
			}
		}
		p.Items = p.Pages
		return err
	case media.DOCX, media.PPTX, media.XLSX, media.EPUB:
		// The container was already inspected with the user's hyperlink policy.
		// Pagination is only known once content is laid out at output resolution.
		p.Items = 0
		return nil
	case media.SVG:
		if opts.Target == "" {
			p.Width, p.Height, err = nativesvg.Probe(ctx, path)
		} else {
			w, h := svgBounds(opts.Width, opts.Height, opts.IconSizes)
			p.Width, p.Height, err = nativesvg.ProbeRaster(ctx, path, opts.Density, w, h)
		}
	case media.ICO:
		p.IconSizes, err = nativepages.IconSizes(ctx, path)
		if err == nil && len(p.IconSizes) > 0 {
			p.Width, p.Height, p.Items = p.IconSizes[0][0], p.IconSizes[0][1], len(p.IconSizes)
		}
	case media.TIFF:
		p.Width, p.Height, p.Items, err = nativepages.Probe(ctx, path, p.Format)
		p.Pages = p.Items
	default:
		if p.Size > maxImageBytes {
			return apperr.New(apperr.KindLimitExceeded, "image exceeds 256 MiB")
		}
		file, e := os.Open(path)
		if e != nil {
			return e
		}
		defer file.Close()
		r := contextReader{ctx, file}
		var cfg image.Config
		switch p.Format {
		case media.GIF:
			p.Width, p.Height, p.Items, err = gifDimensions(r)
			p.Frames, p.Animated = p.Items, p.Items > 1
		case media.PSD:
			p.Width, p.Height, p.Layers, err = psdHeader(file)
		case media.JPG:
			cfg, err = jpeg.DecodeConfig(r)
		case media.PNG:
			cfg, err = png.DecodeConfig(r)
		case media.BMP:
			cfg, err = bmpConfig(r)
		case media.WebP:
			cfg, err = nativewebp.DecodeConfig(r)
		case media.AVIF:
			cfg, err = nativeavif.DecodeConfig(r)
		case media.HEIC:
			cfg, err = nativeheic.DecodeConfig(r)
		default:
			return fmt.Errorf("unsupported image %s", p.Format)
		}
		if cfg.Width > 0 {
			p.Width, p.Height = cfg.Width, cfg.Height
			if !validate && err == nil {
				orientation := photoOrientation(ctx, file, p.Format)
				if orientation > 1 {
					p.Orientation = orientation
					if orientation >= 5 {
						p.Width, p.Height = p.Height, p.Width
					}
				}
			}
		}
	}
	if err != nil {
		return err
	}
	if err = checkPixels(p.Width, p.Height); err != nil {
		return err
	}
	if validate {
		// Decode the staged file through the target codec, not just its header.
		_, err = readRaster(ctx, path, p.Format, 0)
	}
	return err
}

// A section reader leaves the decoder's position alone. TIFF handles its own
// per-page orientation, so never transform it a second time here.
func photoOrientation(ctx context.Context, file *os.File, f media.Format) int {
	switch f {
	case media.JPG, media.PNG, media.WebP:
		return imageorient.Read(contextReader{ctx, io.NewSectionReader(file, 0, maxImageBytes)})
	}
	return 1
}

func readRaster(ctx context.Context, path string, f media.Format, selection int) ([]image.Image, error) {
	if f == media.ICO || f == media.TIFF {
		return nativepages.Decode(ctx, path, f, selection)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if stat.Size() > maxImageBytes {
		return nil, apperr.New(apperr.KindLimitExceeded, "image exceeds 256 MiB")
	}
	reader := contextReader{ctx, file}
	var img image.Image
	switch f {
	case media.GIF:
		return gifFrames(ctx, file, selection)
	case media.PSD:
		img, err = decodePSD(ctx, file)
	case media.AVIF:
		img, err = nativeavif.Decode(reader)
	case media.HEIC:
		img, err = nativeheic.Decode(reader)
	default:
		var cfg image.Config
		switch f {
		case media.WebP:
			cfg, err = nativewebp.DecodeConfig(reader)
		case media.BMP:
			cfg, err = bmpConfig(reader)
		default:
			cfg, _, err = image.DecodeConfig(reader)
		}
		if err != nil {
			return nil, err
		}
		if err = checkPixels(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		switch f {
		case media.PNG:
			img, err = png.Decode(reader)
		case media.JPG:
			img, err = jpeg.Decode(reader)
		case media.WebP:
			img, err = nativewebp.Decode(reader)
		case media.BMP:
			img, err = decodeBMP(reader)
		default:
			return nil, fmt.Errorf("unsupported image %s", f)
		}
	}
	if err != nil {
		return nil, err
	}
	if orientation := photoOrientation(ctx, file, f); orientation > 1 {
		img, err = imageorient.Apply(ctx, img, orientation)
		if err != nil {
			return nil, err
		}
	}
	return []image.Image{img}, ctx.Err()
}

// ParseBackground leaves the default distinct from an explicit transparent
// canvas. Formats such as JPEG have a white default and cannot store alpha.
func ParseBackground(value string, from, to media.Format) (*color.NRGBA, error) {
	if value == "" {
		return nil, nil
	}
	if (from.Kind() != media.KindRaster && from != media.SVG && from != media.PDF) ||
		(to.Kind() != media.KindRaster && to != media.PDF) {
		return nil, apperr.New(apperr.KindInvalidInput, "--background only applies to image conversions and PDF rasterization")
	}
	c, err := nativesvg.ParseColor(strings.TrimSpace(value))
	if err != nil {
		return nil, apperr.New(apperr.KindInvalidInput, "invalid --background. Use transparent, a color name or a hex color like '#123456'")
	}
	if (to == media.JPG || to == media.HEIC) && c.A != 255 {
		return nil, apperr.New(apperr.KindInvalidInput, string(to)+" requires an opaque --background. Use PNG to keep transparency")
	}
	if to == media.GIF && c.A != 0 && c.A != 255 {
		return nil, apperr.New(apperr.KindInvalidInput, "GIF requires a fully transparent or opaque --background")
	}
	return &c, nil
}

// Apply the backdrop after resizing so the filter sees the original coverage.
// Skip compositing entirely when preserving alpha, including 16-bit samples.
func withBackground(src image.Image, to media.Format, bg *color.NRGBA) image.Image {
	if bg == nil {
		if to != media.JPG && to != media.HEIC {
			return src
		}
		bg = &color.NRGBA{255, 255, 255, 255}
	}
	if bg.A == 0 {
		return src
	}
	b := src.Bounds()
	var dst draw.Image
	switch {
	case (to == media.PNG || to == media.PDF) && (src.ColorModel() == color.NRGBA64Model || src.ColorModel() == color.RGBA64Model || src.ColorModel() == color.Gray16Model):
		dst = image.NewNRGBA64(b)
	case bg.A < 255:
		dst = image.NewNRGBA(b)
	default:
		dst = image.NewRGBA(b)
	}
	draw.Draw(dst, b, image.NewUniform(*bg), image.Point{}, draw.Src)
	draw.Draw(dst, b, src, b.Min, draw.Over)
	return dst
}

func convertImage(ctx context.Context, input, output string, from, to media.Format, opts ConversionOptions) error {
	dpi := opts.Density
	if dpi <= 0 {
		dpi = 144
	}
	var images []image.Image
	var err error
	switch from {
	case media.SVG:
		var img image.Image
		w, h := svgBounds(opts.Width, opts.Height, opts.IconSizes)
		img, err = nativesvg.Render(ctx, input, dpi, w, h)
		images = []image.Image{img}
		opts.Width, opts.Height = 0, 0
	case media.PDF:
		var img image.Image
		var originalDPI int
		page := max(1, opts.Selection)
		img, originalDPI, err = imagepdf.Decode(ctx, input, page)
		if err != nil && ctx.Err() == nil {
			// Preserve samples and soft masks with the image-only path above.
			// Pages with an actual graphics program need a rendering surface.
			if opts.Background != nil {
				img, err = imagepdf.RenderTransparent(ctx, input, page, dpi)
			} else {
				img, err = imagepdf.Render(ctx, input, page, dpi)
			}
		} else if err == nil && originalDPI > 0 && dpi != originalDPI && opts.Width == 0 && opts.Height == 0 && len(opts.IconSizes) == 0 {
			opts.Width = max(1, int(math.Round(float64(img.Bounds().Dx())*float64(dpi)/float64(originalDPI))))
		}
		images = []image.Image{img}
	case media.DOCX, media.PPTX, media.XLSX, media.EPUB:
		if opts.Width != 0 || opts.Height != 0 {
			return apperr.New(apperr.KindInvalidInput, "--width and --height cannot resize document layouts")
		}
		return nativedoc.Write(ctx, input, output, from)
	default:
		images, err = readRaster(ctx, input, from, opts.Selection)
	}
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return errors.New("no decodable images")
	}
	if len(images) > 1 && !opts.Preserve {
		return errors.New("multiple images require explicit selection")
	}
	if opts.Progress != nil {
		opts.Progress(0.35)
	}
	if len(opts.IconSizes) > 0 {
		if to != media.ICO || len(images) != 1 {
			return apperr.New(apperr.KindInvalidInput, "--icon-sizes requires one image and ICO output")
		}
		return writeIconSizes(ctx, output, images[0], opts)
	}
	var total int64
	for i, img := range images {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if err = checkPixels(w, h); err != nil {
			return err
		}
		scale := 1.0
		if opts.Width > 0 {
			scale = float64(opts.Width) / float64(w)
		}
		if opts.Height > 0 {
			yScale := float64(opts.Height) / float64(h)
			if opts.Width == 0 || yScale < scale {
				scale = yScale
			}
		}
		if to == media.ICO {
			scale = min(scale, 256/float64(max(w, h)))
		}
		nw, nh := max(1, int(math.Round(scale*float64(w)))), max(1, int(math.Round(scale*float64(h))))
		if err = checkPixels(nw, nh); err != nil {
			return err
		}
		total += int64(nw) * int64(nh)
		if total > 96_000_000 {
			return apperr.New(apperr.KindLimitExceeded, "output exceeds the cumulative pixel budget")
		}
		if nw != w || nh != h {
			images[i], err = resizeImage(ctx, img, nw, nh)
			if err != nil {
				return err
			}
		}
		images[i] = withBackground(images[i], to, opts.Background)
	}
	if opts.Progress != nil {
		opts.Progress(0.6)
	}
	switch to {
	case media.PDF:
		return imagepdf.Write(ctx, output, images, dpi)
	case media.TIFF, media.ICO:
		return nativepages.Write(ctx, output, to, images)
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	writer := &imageWriter{ctx: ctx, out: out}
	img := images[0]
	switch to {
	case media.GIF:
		err = writeGIF(ctx, writer, images)
	case media.PNG:
		enc := png.Encoder{CompressionLevel: map[Speed]png.CompressionLevel{SpeedFast: png.BestSpeed, SpeedQuality: png.BestCompression}[opts.Speed]}
		err = enc.Encode(writer, img)
	case media.HEIC:
		err = nativeheic.Encode(writer, img)
	case media.JPG:
		quality := map[Speed]int{SpeedFast: 88, SpeedBalanced: 94, SpeedQuality: 98}[opts.Speed]
		if quality == 0 {
			quality = 94
		}
		err = jpeg.Encode(writer, img, &jpeg.Options{Quality: quality})
	case media.BMP:
		err = encodeBMP(writer, img)
	case media.AVIF:
		err = nativeavif.Encode(writer, img)
	case media.WebP:
		if opts.WebPQuality > 0 {
			err = vp8encode.Encode(writer, img, opts.WebPQuality)
			break
		}
		b := img.Bounds()
		if b.Dx() > 16384 || b.Dy() > 16384 || b.Dx()*b.Dy() > 16_000_000 {
			return apperr.New(apperr.KindLimitExceeded, "lossless WebP exceeds the 16 megapixel or 16384 pixel edge limit")
		}
		err = nativewebp.Encode(writer, img)
	default:
		return fmt.Errorf("unsupported output %s", to)
	}
	if err != nil {
		return err
	}
	if writer.err != nil {
		return writer.err
	}
	return out.Close()
}

// Use a common source, never a previously generated icon. Limit repeated
// processing of large photos to a four-times oversampled working image.
func writeIconSizes(ctx context.Context, path string, src image.Image, opts ConversionOptions) error {
	fit := func(img image.Image, edge int) (image.Image, error) {
		b := img.Bounds()
		longest := max(b.Dx(), b.Dy())
		if longest == edge {
			return img, nil
		}
		scale := func(n int) int { return max(1, (n*edge+longest/2)/longest) }
		return resizeImage(ctx, img, scale(b.Dx()), scale(b.Dy()))
	}
	largest := 0
	for _, size := range opts.IconSizes {
		if size < 1 || size > 256 || len(opts.IconSizes) > 16 {
			return apperr.New(apperr.KindInvalidInput, "invalid icon sizes")
		}
		largest = max(largest, size)
	}
	if b := src.Bounds(); max(b.Dx(), b.Dy()) > 4*largest {
		var err error
		src, err = fit(src, 4*largest)
		if err != nil {
			return err
		}
	}
	icons := make([]image.Image, len(opts.IconSizes))
	for i, size := range opts.IconSizes {
		frame, err := fit(src, size)
		if err != nil {
			return err
		}
		square := image.NewNRGBA(image.Rect(0, 0, size, size))
		origin := square.Bounds().Size().Sub(frame.Bounds().Size()).Div(2)
		draw.Draw(square, frame.Bounds().Sub(frame.Bounds().Min).Add(origin), frame, frame.Bounds().Min, draw.Src)
		icons[i] = withBackground(square, media.ICO, opts.Background)
		if opts.Progress != nil {
			opts.Progress(0.35 + 0.5*float64(i+1)/float64(len(icons)))
		}
	}
	return nativepages.Write(ctx, path, media.ICO, icons)
}

// Some encoders buffer and do not return the underlying writer's error.
type imageWriter struct {
	ctx context.Context
	out io.Writer
	err error
	n   int64
}

func (w *imageWriter) Write(p []byte) (int, error) {
	if w.err == nil {
		w.err = w.ctx.Err()
	}
	if w.err == nil && w.n+int64(len(p)) > maxImageBytes {
		w.err = apperr.New(apperr.KindLimitExceeded, "encoded image exceeds 256 MiB")
	}
	if w.err != nil {
		return 0, w.err
	}
	n, e := w.out.Write(p)
	w.n += int64(n)
	if e == nil && n != len(p) {
		e = io.ErrShortWrite
	}
	w.err = e
	return n, e
}
