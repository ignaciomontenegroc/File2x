// Package nativewebp reads single-frame VP8 and VP8L WebP images and
// writes lossless WebP. The lossless codec preserves straight 8-bit RGBA,
// including the RGB of transparent pixels.
// Metadata is skipped. No color correction or orientation is applied.
package nativewebp

import (
	"bufio"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
)

const (
	maxSide         = 1 << 14
	maxDecodePixels = 48_000_000
	maxEncodePixels = 16_000_000
	maxFileSize     = 256 << 20
	maxChunks       = 4096
	maxGroups       = 4096
)

var (
	errInvalid     = errors.New("webp: invalid lossless bitstream")
	errContainer   = errors.New("webp: invalid RIFF container")
	errUnsupported = errors.New("webp: unsupported WebP frame or feature")
	errDimensions  = errors.New("webp: invalid or excessive image dimensions")
)

func init() {
	image.RegisterFormat("webp", "RIFF????WEBP", Decode, DecodeConfig)
}

// DecodeConfig checks the entire container for unsupported frame types and
// returns the frame dimensions without allocating a raster or decoding pixels.
func DecodeConfig(r io.Reader) (image.Config, error) {
	cfg, _, err := readWebP(r, false)
	if err != nil {
		return image.Config{}, err
	}
	return cfg, nil
}

// Decode returns the frame as an *image.NRGBA.
func Decode(r io.Reader) (image.Image, error) {
	_, img, err := readWebP(r, true)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func readWebP(r io.Reader, pixels bool) (cfg image.Config, img *image.NRGBA, err error) {
	in := bufio.NewReaderSize(r, 32<<10)
	var header [12]byte
	if _, err = io.ReadFull(in, header[:]); err != nil {
		return
	}
	size := binary.LittleEndian.Uint32(header[4:])
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WEBP" || size < 4 || size%2 != 0 || size > maxFileSize-8 {
		return cfg, nil, errContainer
	}
	left := int(size) - 4
	var canvasW, canvasH int
	var alphaFlag, haveAlpha bool
	for chunk := 0; left > 0; chunk++ {
		if left < 8 || chunk >= maxChunks {
			return cfg, nil, errContainer
		}
		if _, err = io.ReadFull(in, header[:8]); err != nil {
			return
		}
		size = binary.LittleEndian.Uint32(header[4:])
		if size > uint32(left-8) {
			return cfg, nil, errContainer
		}
		n := int(size)
		pad := n & 1
		left -= 8 + n + pad
		switch string(header[:4]) {
		case "ANIM", "ANMF":
			return cfg, nil, errUnsupported
		case "VP8X":
			if chunk != 0 || n != 10 {
				return cfg, nil, errContainer
			}
			if _, err = io.ReadFull(in, header[:10]); err != nil {
				return
			}
			if header[0]&2 != 0 {
				return cfg, nil, errUnsupported
			}
			if binary.LittleEndian.Uint32(header[:]) & ^uint32(0x3c) != 0 {
				return cfg, nil, errContainer
			}
			canvasW = int(binary.LittleEndian.Uint32(header[4:])&0xffffff) + 1
			canvasH = int(binary.LittleEndian.Uint32(header[6:])>>8) + 1
			alphaFlag = header[0]&0x10 != 0
			n = 0
		case "ALPH":
			if cfg.Width != 0 || !alphaFlag || haveAlpha || n < 2 {
				return cfg, nil, errContainer
			}
			if canvasW >= maxSide || canvasH >= maxSide || canvasW*canvasH > maxDecodePixels {
				return cfg, nil, errDimensions
			}
			haveAlpha = true
			img, n, err = readAlpha(in, n, canvasW, canvasH, pixels)
			if err != nil {
				return
			}
		case "VP8 ":
			if cfg.Width != 0 || haveAlpha != alphaFlag || n < 10 {
				return cfg, nil, errContainer
			}
			if _, err = io.ReadFull(in, header[:10]); err != nil {
				return
			}
			n -= 10
			var first int
			cfg, first, err = vp8Config(header[:10], n)
			if err != nil {
				return
			}
			if canvasW != 0 && (cfg.Width != canvasW || cfg.Height != canvasH) {
				return cfg, nil, errContainer
			}
			if pixels {
				img, err = decodeVP8(in, n, first, cfg, img)
				if err != nil {
					return
				}
				n = 0
			}
		case "VP8L":
			if cfg.Width != 0 || haveAlpha || n < 8 {
				return cfg, nil, errContainer
			}
			if _, err = io.ReadFull(in, header[:5]); err != nil {
				return
			}
			n -= 5
			fields := binary.LittleEndian.Uint32(header[1:])
			if header[0] != 0x2f || fields>>29 != 0 {
				return cfg, nil, errInvalid
			}
			w, h := int(fields&0x3fff)+1, int(fields>>14&0x3fff)+1
			if w*h > maxDecodePixels {
				return cfg, nil, errDimensions
			}
			if canvasW != 0 && (w != canvasW || h != canvasH) {
				return cfg, nil, errContainer
			}
			cfg = image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}
			if pixels {
				b := bitReader{in: in, left: n}
				img, err = b.decode(w, h)
				if err != nil {
					return
				}
				n = b.left
			}
		}
		// Never allocate a buffer based on a RIFF chunk size. This also
		// checks the physical length of skipped metadata and frame data.
		if _, err = in.Discard(n); err != nil {
			return
		}
		if pad != 0 {
			var p byte
			if p, err = in.ReadByte(); err != nil {
				return
			}
			if p != 0 {
				return cfg, nil, errContainer
			}
		}
	}
	if cfg.Width == 0 {
		return cfg, nil, errContainer
	}
	return
}
