package engine

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
)

type psdLayout struct {
	w, h, channels, depth, base, layers, compression int
	alpha                                            bool
}

func psdHeader(file *os.File) (int, int, int, error) {
	p, err := readPSDHeader(file)
	return p.w, p.h, p.layers, err
}

// Skip layer and resource sections by length. Only the saved composite is
// decoded. A negative layer count denotes a merged transparency channel.
func readPSDHeader(f *os.File) (psdLayout, error) {
	var h [26]byte
	var p psdLayout
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return p, err
	}
	be := binary.BigEndian
	if string(h[:4]) != "8BPS" || be.Uint16(h[4:]) != 1 {
		return p, errors.New("unsupported PSD version")
	}
	p.w, p.h = int(be.Uint32(h[18:])), int(be.Uint32(h[14:]))
	if err := checkPixels(p.w, p.h); err != nil {
		return p, err
	}
	p.channels, p.depth = int(be.Uint16(h[12:])), int(be.Uint16(h[22:]))
	switch be.Uint16(h[24:]) {
	case 1:
		p.base = 1
	case 3:
		p.base = 3
	default:
		return p, errors.New("only grayscale and RGB PSD composites are supported")
	}
	if p.channels < p.base || p.channels > 56 || (p.depth != 8 && p.depth != 16) || int64(p.channels)*int64(p.w)*int64(p.h)*int64(p.depth/8) > 384<<20 {
		return p, errors.New("unsupported or oversized PSD channels")
	}
	for section := 0; section < 3; section++ {
		var n uint32
		if err := binary.Read(f, be, &n); err != nil {
			return p, err
		}
		skip := int64(n)
		if section == 2 && n >= 6 {
			var layerLen uint32
			if err := binary.Read(f, be, &layerLen); err != nil {
				return p, err
			}
			skip -= 4
			if layerLen > n-4 {
				return p, errors.New("invalid PSD layer length")
			}
			if layerLen >= 2 {
				var count int16
				if err := binary.Read(f, be, &count); err != nil {
					return p, err
				}
				p.layers = int(count)
				if count < 0 {
					p.alpha = true
					p.layers = -p.layers
				}
				skip -= 2
			}
		}
		if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
			return p, err
		}
	}
	if p.alpha && p.channels <= p.base {
		return p, errors.New("missing PSD transparency channel")
	}
	var compression uint16
	if err := binary.Read(f, be, &compression); err != nil {
		return p, err
	}
	p.compression = int(compression)
	if p.compression > 2 {
		return p, errors.New("unsupported PSD compression")
	}
	return p, nil
}

func unpackPSD(src, dst []byte) error {
	for len(src) > 0 {
		n := int(int8(src[0]))
		src = src[1:]
		switch {
		case n == -128:
			continue
		case n < 0:
			count := 1 - n
			if len(src) == 0 || len(dst) < count {
				return errors.New("invalid PSD run")
			}
			for i := range count {
				dst[i] = src[0]
			}
			src, dst = src[1:], dst[count:]
		default:
			count := n + 1
			if len(src) < count || len(dst) < count {
				return errors.New("invalid PSD literal")
			}
			copy(dst, src[:count])
			src, dst = src[count:], dst[count:]
		}
	}
	if len(dst) != 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func decodePSD(ctx context.Context, f *os.File) (image.Image, error) {
	p, err := readPSDHeader(f)
	if err != nil {
		return nil, err
	}
	var input io.Reader = contextReader{ctx, f}
	var lengths []uint16
	var encoded []byte
	switch p.compression {
	case 1:
		lengths = make([]uint16, p.channels*p.h)
		if err = binary.Read(input, binary.BigEndian, lengths); err != nil {
			return nil, err
		}
		encoded = make([]byte, 65535)
	case 2:
		z, e := zlib.NewReader(input)
		if e != nil {
			return nil, e
		}
		defer z.Close()
		input = z
	}
	b := image.Rect(0, 0, p.w, p.h)
	stride := p.depth / 8
	var result image.Image
	var pix []byte
	if stride == 1 {
		dst := image.NewNRGBA(b)
		result, pix = dst, dst.Pix
	} else {
		dst := image.NewNRGBA64(b)
		result, pix = dst, dst.Pix
	}
	row := make([]byte, p.w*stride)
	for ch := range p.channels {
		for y := range p.h {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if p.compression == 1 {
				data := encoded[:lengths[ch*p.h+y]]
				if _, err = io.ReadFull(input, data); err != nil {
					return nil, err
				}
				if err = unpackPSD(data, row); err != nil {
					return nil, err
				}
			} else if _, err = io.ReadFull(input, row); err != nil {
				return nil, err
			}
			if ch >= p.base && !(ch == p.base && p.alpha) {
				continue
			}
			for x := range p.w {
				pixel := pix[(y*p.w+x)*4*stride:]
				if ch == 0 && !p.alpha {
					for k := range stride {
						pixel[3*stride+k] = 255
					}
				}
				sample := row[x*stride : (x+1)*stride]
				switch {
				case ch == p.base:
					copy(pixel[3*stride:], sample)
				case p.base == 1:
					for k := range 3 {
						copy(pixel[k*stride:], sample)
					}
				default:
					copy(pixel[ch*stride:], sample)
				}
			}
		}
	}
	if p.compression == 2 {
		var trailer bytes.Buffer
		if _, err = io.Copy(&trailer, io.LimitReader(input, 1)); err != nil {
			return nil, err
		}
		if trailer.Len() != 0 {
			return nil, errors.New("excess PSD data")
		}
	}
	return result, nil
}
