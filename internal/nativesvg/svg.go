// Package nativesvg rasterizes a bounded subset of static SVG.
package nativesvg

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
)

const (
	naturalDPI    = 96
	defaultDPI    = 144
	maxDPI        = 1200
	maxInput      = 4 << 20
	maxDimension  = 8192
	maxPixels     = 16 << 20
	maxDepth      = 64
	maxElements   = 20000
	maxPoints     = 500000
	maxCoordinate = 1e6
)

// ErrUnsupported identifies SVG features the native renderer cannot reproduce.
var ErrUnsupported = errors.New("unsupported native SVG feature")

func unsupported(feature string) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, feature)
}

// Probe reports the natural raster size at 96 DPI and validates the native subset.
// The caller applies SVG input policies before calling Probe.
func Probe(ctx context.Context, path string) (width, height int, err error) {
	return ProbeRaster(ctx, path, naturalDPI, 0, 0)
}

// ProbeRaster validates the same geometry and pixel limits as Render without
// allocating a canvas. The returned size is the fitted output resolution.
func ProbeRaster(ctx context.Context, path string, dpi, width, height int) (int, int, error) {
	doc, err := load(ctx, path, dpi, width, height)
	return doc.width, doc.height, err
}

// Render rasterizes on a transparent background, defaulting to 144 DPI. Positive
// width or height bounds set the output size by fitting the natural aspect ratio.
// The caller applies SVG input policies before calling Render.
func Render(ctx context.Context, path string, dpi, width, height int) (image.Image, error) {
	doc, err := load(ctx, path, dpi, width, height)
	if err != nil {
		return nil, err
	}
	return doc.render(ctx)
}

func load(ctx context.Context, path string, dpi, width, height int) (document, error) {
	if dpi == 0 {
		dpi = defaultDPI
	}
	if width < 0 || height < 0 {
		return document{}, errors.New("negative SVG raster size")
	}
	if dpi < 0 || dpi > maxDPI {
		return document{}, fmt.Errorf("SVG DPI must be between 1 and %d, or zero for the default", maxDPI)
	}
	if err := ctx.Err(); err != nil {
		return document{}, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return document{}, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxInput {
		return document{}, fmt.Errorf("SVG input must be a regular file of at most %d bytes", maxInput)
	}
	file, err := os.Open(path)
	if err != nil {
		return document{}, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return document{}, err
	}
	if !os.SameFile(before, after) || !after.Mode().IsRegular() {
		return document{}, errors.New("SVG input changed before reading")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxInput+1))
	if err != nil {
		return document{}, err
	}
	if len(data) > maxInput || int64(len(data)) != before.Size() {
		return document{}, errors.New("SVG input changed or exceeded its size limit while reading")
	}
	doc, err := decode(ctx, data, dpi, width, height)
	if err != nil {
		return document{}, fmt.Errorf("read SVG: %w", err)
	}
	return doc, nil
}

func outputSize(w, h float64, dpi, width, height int) (int, int, error) {
	scale := float64(dpi) / naturalDPI
	switch {
	case width > 0 && height > 0:
		scale = min(float64(width)/w, float64(height)/h)
	case width > 0:
		scale = float64(width) / w
	case height > 0:
		scale = float64(height) / h
	}
	w = max(1, math.Round(w*scale))
	h = max(1, math.Round(h*scale))
	if !bounded(w) || !bounded(h) || w > maxDimension || h > maxDimension || w*h > maxPixels {
		return 0, 0, fmt.Errorf("SVG raster exceeds %d pixels per side or %d total pixels", maxDimension, maxPixels)
	}
	return int(w), int(h), nil
}

type document struct {
	width, height int
	shapes        []shape
}

type shape struct {
	path []contour
	paint
	matrix affine
	layer  layerOp
}
type layerOp uint8

const (
	drawShape layerOp = iota
	beginLayer
	endLayer
)

func bounded(value float64) bool {
	return math.Abs(value) <= maxCoordinate
}

func alpha(a uint8, multiplier float64) uint8 {
	return uint8(math.Round(float64(a) * multiplier))
}
