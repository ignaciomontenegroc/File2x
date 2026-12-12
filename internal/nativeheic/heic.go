// Package nativeheic handles opaque, single-picture HEIC files using HEVC
// intra PCM. It does not implement general transform-coded HEVC.
package nativeheic

import (
	"errors"
	"image"
	"io"
)

const (
	maxSide     = 16384
	maxPixels   = 32 << 20
	maxFileSize = 96 << 20
	blockSize   = 32
)

var (
	errInvalid     = errors.New("heic: invalid HEIF container or HEVC bitstream")
	errDimensions  = errors.New("heic: invalid or excessive image dimensions")
	errUnsupported = errors.New("heic: only single-picture, 8-bit 4:2:0 HEVC intra PCM is supported")
	errAlpha       = errors.New("heic: transparent pixels are not supported")
)

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= maxSide && h <= maxSide && w*h <= maxPixels
}

// Encode writes an opaque HEIC still image. RGB is converted to full-range
// YCbCr with one pair of chroma samples per 2x2 square. PCM preserves those
// samples exactly, at the cost of a larger file than transform coding.
func Encode(w io.Writer, img image.Image) error {
	if img == nil {
		return errDimensions
	}
	r := img.Bounds()
	width, height := r.Dx(), r.Dy()
	if r.Empty() || !validSize(width, height) {
		return errDimensions
	}
	cw, ch := (width+blockSize-1)&-blockSize, (height+blockSize-1)&-blockSize
	if !validSize(cw, ch) {
		return errDimensions
	}
	slice, err := encodeSlice(img, r, cw, ch)
	if err != nil {
		return err
	}
	header := fileHeader(width, height, len(slice), parameters(width, height, cw, ch))
	for _, p := range [][]byte{header, slice} {
		if n, err := w.Write(p); err != nil {
			return err
		} else if n != len(p) {
			return io.ErrShortWrite
		}
	}
	return nil
}
