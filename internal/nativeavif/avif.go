// Package nativeavif encodes lossless 8-bit AVIF stills using AV1 intra
// DC prediction, 4x4 Walsh-Hadamard transforms and optional straight alpha.
// Decode accepts the same single-tile subset and larger square DC blocks.
// Common lossy, YUV, animated and grid AVIFs are outside this subset.
package nativeavif

import (
	"errors"
	"image"
	"image/draw"
	"io"
)

const (
	maxFileSize = 128 << 20
	maxSide     = 4096
)

var (
	errDimensions  = errors.New("avif: image exceeds single-tile limits or has invalid dimensions")
	errInvalid     = errors.New("avif: malformed image")
	errUnsupported = errors.New("avif: unsupported image (requires single-tile lossless DC RGB)")
	errTooLarge    = errors.New("avif: file exceeds 128 MiB")
)

func dimensions(w, h int) error {
	// The AV1 tile limit is measured in whole 64x64 superblocks.
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide || ((w+63)/64)*((h+63)/64) > 64*36 {
		return errDimensions
	}
	return nil
}

func padded(w, h int) *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, (w+7)&^7, (h+7)&^7))
}

// Encode writes one lossless AVIF still. Colors are converted to straight
// 8-bit sRGB. The source must fit within one AV1 tile.
func Encode(out io.Writer, src image.Image) error {
	if src == nil || out == nil {
		return errInvalid
	}
	r := src.Bounds()
	w, h := r.Dx(), r.Dy()
	if err := dimensions(w, h); err != nil {
		return err
	}
	img := padded(w, h)
	draw.Draw(img, image.Rect(0, 0, w, h), src, r.Min, draw.Src)
	// Repeat the last visible pixel and row for partial blocks.
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:][:img.Stride]
		for i := 4 * w; i < len(row); i++ {
			row[i] = row[i-4]
		}
	}
	for i := h * img.Stride; i < len(img.Pix); i++ {
		img.Pix[i] = img.Pix[i-img.Stride]
	}
	rgb, err := encodeItem(img, w, h, false)
	if err != nil {
		return err
	}
	var alpha []byte
	if !img.Opaque() {
		alpha, err = encodeItem(img, w, h, true)
		if err != nil {
			return err
		}
	}
	return writeAVIF(out, w, h, rgb, alpha)
}
