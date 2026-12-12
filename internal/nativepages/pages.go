// Package nativepages reads and writes multipage raster formats in Go.
package nativepages

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

const (
	maxPages     = 1024
	maxDimension = 1 << 16
	maxPixels    = 32 << 20 // Up to 256 MiB of retained 16-bit RGBA pixels.
	maxIconSize  = 256
)

type source struct {
	*os.File
	ctx  context.Context
	size int64
}

func (s *source) ReadAt(p []byte, off int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.File.ReadAt(p, off)
}

func (s *source) contains(off, size int64) bool {
	return off >= 0 && size >= 0 && off <= s.size && size <= s.size-off
}

type page struct {
	width, height int
	decode        func() (image.Image, error)
}

func openPages(ctx context.Context, path string, format media.Format) (*source, []page, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var inspect func(*source) ([]page, error)
	switch format {
	case media.TIFF:
		inspect = tiffPages
	case media.ICO:
		inspect = icoPages
	default:
		return nil, nil, fmt.Errorf("unsupported multipage format %q", format)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errors.New("image input must be a regular file")
	}
	src := &source{File: file, ctx: ctx, size: info.Size()}
	pages, err := inspect(src)
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return src, pages, nil
}

// Probe reports the first image's dimensions and the number of images.
func Probe(ctx context.Context, path string, f media.Format) (width, height, count int, err error) {
	src, pages, err := openPages(ctx, path, f)
	if err != nil {
		return 0, 0, 0, err
	}
	defer src.Close()
	if err := ctx.Err(); err != nil {
		return 0, 0, 0, err
	}
	return pages[0].width, pages[0].height, len(pages), nil
}

// IconSizes returns directory dimensions in the same order used by --select.
func IconSizes(ctx context.Context, path string) ([][2]int, error) {
	src, pages, err := openPages(ctx, path, media.ICO)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	sizes := make([][2]int, len(pages))
	for i, page := range pages {
		sizes[i] = [2]int{page.width, page.height}
	}
	return sizes, ctx.Err()
}

// Decode reads all images in file order when selection is zero, or one image
// when selection is a one-based index.
func Decode(ctx context.Context, path string, f media.Format, selection int) ([]image.Image, error) {
	src, pages, err := openPages(ctx, path, f)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	first := 1
	switch {
	case selection < 0 || selection > len(pages):
		return nil, fmt.Errorf("image selection %d out of range for %d images", selection, len(pages))
	case selection > 0:
		first = selection
		pages = pages[selection-1 : selection]
	}
	var pixels int64
	for _, page := range pages {
		pixels += int64(page.width) * int64(page.height)
		if pixels > maxPixels {
			return nil, errors.New("selected images exceed the pixel limit")
		}
	}
	images := make([]image.Image, 0, len(pages))
	for i, page := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		img, err := page.decode()
		if err != nil {
			return nil, fmt.Errorf("decode %s image %d: %w", f, first+i, err)
		}
		images = append(images, img)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return images, nil
}

// Write encodes images in the given order and publishes the file after encoding
// succeeds. ICO images must already fit within 256 by 256 pixels.
func Write(ctx context.Context, path string, f media.Format, images []image.Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var encode func(context.Context, *os.File, []image.Image) error
	dimensionLimit := maxDimension
	switch f {
	case media.TIFF:
		encode = writeTIFF
	case media.ICO:
		encode = writeICO
		dimensionLimit = maxIconSize
	default:
		return fmt.Errorf("unsupported multipage format %q", f)
	}
	if len(images) == 0 || len(images) > maxPages {
		return fmt.Errorf("image count must be between 1 and %d", maxPages)
	}
	var pixels int64
	for i, img := range images {
		if img == nil {
			return fmt.Errorf("image %d is nil", i+1)
		}
		size := img.Bounds().Size()
		if size.X <= 0 || size.X > dimensionLimit || size.Y <= 0 || size.Y > dimensionLimit {
			return fmt.Errorf("image %d dimensions must be between 1 and %d", i+1, dimensionLimit)
		}
		pixels += int64(size.X) * int64(size.Y)
		if pixels > maxPixels {
			return errors.New("images exceed the pixel limit")
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".file2x-pages-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	writeErr := encode(ctx, temp, images)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr, ctx.Err()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
