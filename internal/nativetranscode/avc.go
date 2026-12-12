package nativetranscode

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"math/bits"
)

// A deliberately small H.264 subset. Each picture is one progressive IDR
// slice of I_PCM macroblocks. There is no motion prediction, transform,
// quantization or deblocking. ISO sample durations provide the timestamps.
// 4:2:0 cropping works in even pixels. Odd dimensions use 4:4:4 instead.
type bitsOut struct {
	data []byte
	used int
}

func (b *bitsOut) put(value, n int) {
	for i := n - 1; i >= 0; i-- {
		if b.used == 0 {
			b.data = append(b.data, 0)
		}
		b.data[len(b.data)-1] |= byte((value>>i)&1) << (7 - b.used)
		b.used = (b.used + 1) % 8
	}
}

func (b *bitsOut) ue(n int) {
	b.put(n+1, 2*bits.Len(uint(n+1))-1)
}

func (b *bitsOut) finish() []byte {
	b.put(1, 1) // rbsp_stop_one_bit, followed by zero alignment
	return b.data
}

func escapeNAL(dst, raw []byte) []byte {
	zeros := 0
	for _, v := range raw {
		if zeros == 2 && v <= 3 {
			dst = append(dst, 3)
			zeros = 0
		}
		dst = append(dst, v)
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return dst
}

func avcConfig(w, h int, level byte) []byte {
	chroma, profile, unit := 1, byte(66), 2
	if (w|h)&1 != 0 {
		chroma, profile, unit = 3, 244, 1
	}
	mbw, mbh := (w+15)/16, (h+15)/16
	var s bitsOut
	s.ue(0) // SPS id
	if chroma == 3 {
		s.ue(chroma)
		s.put(0, 1) // one color plane set
		s.ue(0)
		s.ue(0) // eight bits per component
		s.put(0, 2)
	}
	s.ue(0) // four-bit frame_num
	s.ue(2) // pic_order_cnt_type
	s.ue(1)
	s.put(0, 1)
	s.ue(mbw - 1)
	s.ue(mbh - 1)
	s.put(3, 2) // frame_mbs_only and direct_8x8_inference
	if w%16 != 0 || h%16 != 0 {
		s.put(1, 1)
		s.ue(0)
		s.ue((mbw*16 - w) / unit)
		s.ue(0)
		s.ue((mbh*16 - h) / unit)
	} else {
		s.put(0, 1)
	}
	s.put(1, 1) // VUI
	s.put(0, 2) // no aspect ratio or overscan
	s.put(1, 1)
	s.put(5, 3) // unspecified video format
	s.put(1, 1) // full-range YCbCr
	s.put(0, 7) // no color description, chroma locations, timing, HRD, pic_struct or restrictions
	sps := escapeNAL([]byte{0x67, profile, 0, level}, s.finish())

	var p bitsOut
	p.ue(0)
	p.ue(0)
	p.put(0, 2) // CAVLC, no field POC
	p.ue(0)     // one slice group
	p.ue(0)
	p.ue(0)
	p.put(0, 3)
	p.ue(0)
	p.ue(0)
	p.ue(0)     // three signed zero offsets
	p.put(4, 3) // deblocking_filter_control_present
	pps := escapeNAL([]byte{0x68}, p.finish())

	cfg := []byte{1, profile, 0, level, 0xff, 0xe1}
	cfg = be.AppendUint16(cfg, uint16(len(sps)))
	cfg = append(cfg, sps...)
	cfg = append(cfg, 1)
	cfg = be.AppendUint16(cfg, uint16(len(pps)))
	cfg = append(cfg, pps...)
	if chroma == 3 {
		cfg = append(cfg, 0xff, 0xf8, 0xf8, 0)
	}
	return cfg
}

// Bound the declared decoder level using both picture rate and actual
// escaped bytes. Individual frames may have different display durations.
func levelFor(w, h, n int, scale, delta uint32) (byte, error) {
	blocks := uint64(((w + 15) / 16) * ((h + 15) / 16))
	longest := uint64((max(w, h) + 15) / 16)
	for _, limit := range []struct {
		level                 byte
		picture, second, kbps uint64
	}{
		{30, 1620, 40500, 10000}, {31, 3600, 108000, 14000},
		{41, 8192, 245760, 50000}, {51, 36864, 983040, 240000},
		{60, 139264, 4177920, 240000}, {61, 139264, 8355840, 480000}, {62, 139264, 16711680, 800000},
	} {
		rate := limit.kbps * 1000
		if (w|h)&1 != 0 {
			rate *= 4
		}
		if blocks <= limit.picture && longest*longest <= 8*limit.picture &&
			blocks*uint64(scale) <= limit.second*uint64(delta) &&
			uint64(n)*8*uint64(scale) <= rate*uint64(delta) {
			return limit.level, nil
		}
	}
	return 0, errors.New("I_PCM video exceeds H.264 level 6.2 data rate")
}

func sliceStart(id int) []byte {
	var s bitsOut
	s.ue(0) // first_mb_in_slice
	s.ue(2) // I
	s.ue(0)
	s.put(0, 4)
	s.ue(id & 1)
	s.put(0, 2) // IDR reference marking
	s.ue(0)     // slice_qp_delta
	s.ue(1)     // disable deblocking
	s.ue(25)    // first I_PCM, remaining bits padded to byte boundary
	return s.data
}

func encodeAVC(img *image.RGBA, id int) ([]byte, error) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	sub := 2
	if (w|h)&1 != 0 {
		sub = 1
	}
	count := 256 / (sub * sub)
	raw := make([]byte, 0, ((w+15)/16)*((h+15)/16)*(258+2*count)+16)
	raw = append(raw, sliceStart(id)...)
	for by := 0; by < h; by += 16 {
		for bx := 0; bx < w; bx += 16 {
			if by != 0 || bx != 0 {
				raw = append(raw, 0x0d, 0) // ue(25), aligned
			}
			var y, cb, cr [256]byte
			for j := range 16 {
				row := min(h-1, by+j) * img.Stride
				for i := range 16 {
					p := row + 4*min(w-1, bx+i)
					k := j*16 + i
					y[k], cb[k], cr[k] = color.RGBToYCbCr(img.Pix[p], img.Pix[p+1], img.Pix[p+2])
				}
			}
			raw = append(raw, y[:]...)
			for _, plane := range []*[256]byte{&cb, &cr} {
				if sub == 1 {
					raw = append(raw, plane[:]...)
					continue
				}
				for j := 0; j < 256; j += 32 {
					for k := j; k < j+16; k += 2 {
						sum := int(plane[k]) + int(plane[k+1]) + int(plane[k+16]) + int(plane[k+17])
						raw = append(raw, byte((sum+2)/4))
					}
				}
			}
		}
	}
	raw = append(raw, 0x80)
	nal := make([]byte, 5, len(raw)+len(raw)/64+16)
	nal[4] = 0x65
	nal = escapeNAL(nal, raw)
	if len(nal) > maxFrameBytes {
		return nil, errLimit
	}
	be.PutUint32(nal, uint32(len(nal)-4))
	return nal, nil
}

// Only called for a matching avcC. Verify the exact slice syntax before
// consuming raw samples. Ordinary H.264 is not an I_PCM stream.
func decodeAVC(b []byte, w, h int) (image.Image, error) {
	if len(b) < 8 || int(be.Uint32(b)) != len(b)-4 || b[4] != 0x65 {
		return nil, errInvalid
	}
	raw := b[:0]
	zeros := 0
	for i := 5; i < len(b); i++ {
		v := b[i]
		if zeros == 2 && v <= 3 {
			if v != 3 || i+1 == len(b) || b[i+1] > 3 {
				return nil, errInvalid
			}
			zeros = 0
			continue
		}
		raw = append(raw, v)
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	header := sliceStart(0)
	if !bytes.HasPrefix(raw, header) {
		header = sliceStart(1)
	}
	if !bytes.HasPrefix(raw, header) {
		return nil, errInvalid
	}
	raw = raw[len(header):]
	sub := 2
	if (w|h)&1 != 0 {
		sub = 1
	}
	count := 256 / (sub * sub)
	blockSize := 256 + 2*count
	if len(raw) != ((w+15)/16)*((h+15)/16)*(blockSize+2)-1 {
		return nil, errInvalid
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for by := 0; by < h; by += 16 {
		for bx := 0; bx < w; bx += 16 {
			if by != 0 || bx != 0 {
				if raw[0] != 0x0d || raw[1] != 0 {
					return nil, errInvalid
				}
				raw = raw[2:]
			}
			for y := 0; y < 16 && by+y < h; y++ {
				for x := 0; x < 16 && bx+x < w; x++ {
					k := 256 + (y/sub)*(16/sub) + x/sub
					p := dst.PixOffset(bx+x, by+y)
					dst.Pix[p], dst.Pix[p+1], dst.Pix[p+2] = color.YCbCrToRGB(raw[y*16+x], raw[k], raw[k+count])
					dst.Pix[p+3] = 255
				}
			}
			raw = raw[blockSize:]
		}
	}
	if raw[0] != 0x80 {
		return nil, errInvalid
	}
	return dst, nil
}
