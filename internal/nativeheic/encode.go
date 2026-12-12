package nativeheic

import (
	"encoding/binary"
	"image"
	"image/color"
)

// Main Still Picture, level 8.5 (H.265 Annex A). This level permits
// uncompressed pictures without video bitrate or minimum compression
// constraints. It requires the tier flag and is specific to stills.
var profile = []byte{0x23, 0x10, 0, 0, 0, 0xb0, 0, 0, 0, 0, 0, 255}

func parameters(w, h, cw, ch int) []byte {
	var v, s, p bitWriter
	v.put(0, 4) // VPS id
	v.put(3, 2) // base layer internal and available
	v.put(0, 9) // max layers and sub-layers minus one
	v.put(1, 1) // temporal nesting
	v.put(0xffff, 16)
	v.buf = append(v.buf, profile...)
	v.put(0, 1)
	v.ue(0) // one buffered picture
	v.ue(0) // no reordering
	v.ue(0)
	v.put(0, 6)
	v.ue(0)
	v.put(0, 2) // no timing or extension

	s.put(1, 8) // VPS 0, one sub-layer, temporal nesting
	s.buf = append(s.buf, profile...)
	s.ue(0) // SPS id
	s.ue(1) // 4:2:0
	s.ue(cw)
	s.ue(ch)
	// The HEVC conformance window has two-pixel units. A HEIF clean
	// aperture removes a final column/row for odd display dimensions.
	s.put(1, 1)
	s.ue(0)
	s.ue((cw - w) / 2)
	s.ue(0)
	s.ue((ch - h) / 2)
	s.ue(0) // 8-bit luma
	s.ue(0) // 8-bit chroma
	s.ue(4) // log2_max_pic_order_cnt_lsb_minus4
	s.put(0, 1)
	s.ue(0)
	s.ue(0)
	s.ue(0)
	s.ue(0) // minimum coding block 8
	s.ue(2) // coding tree block 32
	s.ue(0) // minimum transform block 4
	s.ue(3) // maximum transform block 32
	s.ue(0)
	s.ue(0)
	s.put(0, 3)    // no scaling lists, AMP or SAO
	s.put(1, 1)    // PCM enabled
	s.put(0x77, 8) // 8-bit PCM
	s.ue(2)        // minimum PCM block 32
	s.ue(0)        // maximum PCM block 32
	s.put(1, 1)    // no loop filtering of PCM
	s.ue(0)        // no short-term reference sets
	s.put(0, 3)    // no long-term references, temporal MVP or smoothing
	s.put(1, 1)    // VUI
	s.put(0, 2)    // no aspect ratio or overscan
	s.put(1, 1)    // video signal type present
	s.put(5, 3)    // unspecified video format
	s.put(3, 2)    // full range and colour description
	s.put(1, 8)    // BT.709 primaries
	s.put(13, 8)   // sRGB transfer
	s.put(6, 8)    // BT.601 matrix
	s.put(1, 1)    // centred chroma
	s.ue(1)
	s.ue(1)
	s.put(0, 7) // remaining VUI flags and SPS extension

	p.ue(0)     // PPS id
	p.ue(0)     // SPS id
	p.put(0, 7) // no dependent slices, output flag, extra bits, sign hiding or CABAC init
	p.ue(0)
	p.ue(0)
	p.ue(0)     // init_qp_minus26 = 0
	p.put(0, 3) // no constrained intra, transform skip or CU QP delta
	p.ue(0)
	p.ue(0)
	p.put(0, 7) // chroma offsets through loop_filter_across_slices_enabled
	p.put(1, 1) // deblocking filter control present
	p.put(0, 1)
	p.put(1, 1) // deblocking disabled
	p.put(0, 2) // no scaling list or list modification
	p.ue(0)
	p.put(0, 2) // no slice header or PPS extensions

	// ISO/IEC 14496-15 HEVCDecoderConfigurationRecord. hvc1 stores
	// complete parameter sets in hvcC and length-prefixed VCL in mdat.
	config := append([]byte{1}, profile...)
	config = append(config, 0xf0, 0, 0xfc, 0xfd, 0xf8, 0xf8, 0, 0, 0x0f, 3)
	for i, rbsp := range [][]byte{v.align(), s.align(), p.align()} {
		t := byte(32 + i)
		unit := nal(t, rbsp)
		config = append(config, 0x80|t, 0, 1)
		config = binary.BigEndian.AppendUint16(config, uint16(len(unit)))
		config = append(config, unit...)
	}
	return config
}

// With I-slice QP 26, split_cu_flag context 0 starts in state 0,
// MPS=0 (initValue 139). All neighbours are unsplit, so this same
// context advances one state per CTU and saturates at state 62.
func pcmPrefix(index int) byte {
	r := 510
	if index != 0 {
		r -= 2 // previous end_of_slice_segment_flag = 0
	}
	r -= rangeLPS[min(index, 62)][3] // split_cu_flag = 0, no renormalisation
	// pcm_flag = 1 selects [r-2,r). Flush its odd 9-bit code point
	// and seven zero alignment bits. The second byte is always 0x80.
	return byte((r - 2) >> 1)
}

func encodeSlice(img image.Image, r image.Rectangle, cw, ch int) ([]byte, error) {
	// IDR_N_LP. First slice, no output of prior pictures flag 0,
	// PPS 0, I slice, slice_qp_delta 0, byte alignment.
	data := make([]byte, 0, 4+cw*ch*3/2+cw*ch/256)
	data = append(data, 20<<1, 1, 0xaf)
	var samples [blockSize * blockSize * 3 / 2]byte
	index := 0
	for y := 0; y < ch; y += blockSize {
		for x := 0; x < cw; x += blockSize {
			if err := sampleBlock(samples[:], img, r, x, y); err != nil {
				return nil, err
			}
			// Prefix bytes and the final termination start above 0x03,
			// so no emulation prevention is needed across these boundaries.
			data = append(data, pcmPrefix(index), 0x80)
			data = escape(data, samples[:])
			index++
		}
	}
	// CABAC restarts after the last PCM. Terminate at offset 509,
	// including the rbsp_stop_one_bit, then zero-pad to the next byte.
	return append(data, 0xfe, 0x80), nil
}

func sampleBlock(dst []byte, img image.Image, r image.Rectangle, bx, by int) error {
	const luma = blockSize * blockSize
	for y := 0; y < blockSize; y += 2 {
		for x := 0; x < blockSize; x += 2 {
			var cb, cr int
			for i := 0; i < 4; i++ {
				dx, dy := x+i%2, y+i/2
				sx, sy := r.Min.X+min(bx+dx, r.Dx()-1), r.Min.Y+min(by+dy, r.Dy()-1)
				red, green, blue, alpha := img.At(sx, sy).RGBA()
				if alpha != 0xffff {
					return errAlpha
				}
				yy, u, v := color.RGBToYCbCr(byte(red>>8), byte(green>>8), byte(blue>>8))
				dst[dy*blockSize+dx] = yy
				cb += int(u)
				cr += int(v)
			}
			base := luma + (y/2)*(blockSize/2) + x/2
			dst[base] = byte((cb + 2) / 4)
			dst[base+luma/4] = byte((cr + 2) / 4)
		}
	}
	return nil
}
