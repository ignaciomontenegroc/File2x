package nativeheic

import (
	"image"
	"image/color"
	"io"
)

// DecodeConfig validates the item, parameter sets and slice header without
// allocating an image or entropy decoding the coding tree.
func DecodeConfig(r io.Reader) (image.Config, error) {
	info, _, err := readPicture(r)
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{Width: info.width, Height: info.height, ColorModel: color.YCbCrModel}, nil
}

// Decode returns full-range 4:2:0 samples from a single IDR intra PCM
// picture. Unsupported coding tools produce an error instead of an
// approximation of the decoded image.
func Decode(r io.Reader) (image.Image, error) {
	info, data, err := readPicture(r)
	if err != nil {
		return nil, err
	}
	return info.decode(data)
}

type stream struct {
	width, height              int // clean aperture
	cw, ch                     int // coded picture
	vps, sps, pps              int
	minCU, ctu, minPCM, maxPCM int
	qp, extraBits              int

	fullRange, outputFlag, sao bool
	chromaOffsets, loopAcross  bool
	deblockOff, override       bool
}

func readPicture(r io.Reader) (stream, []byte, error) {
	var info stream
	data, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return info, nil, err
	}
	if len(data) > maxFileSize {
		return info, nil, errInvalid
	}
	pic, err := demux(data)
	if err != nil {
		return info, nil, err
	}
	info.width, info.height = pic.width, pic.height
	info.fullRange = pic.fullRange
	h := pic.config
	if h[0] != 1 || h[16]&3 != 1 || h[17]&7 != 0 || h[18]&7 != 0 {
		return info, nil, errUnsupported
	}
	lengthBytes := int(h[21]&3) + 1
	if lengthBytes == 3 {
		return info, nil, errInvalid
	}
	var params [3][]byte
	cfg := cursor{data: h[23:]}
	for range h[22] {
		kind := byte(cfg.number(1)) & 63
		if kind < 32 || kind > 34 || cfg.number(2) != 1 {
			return info, nil, errUnsupported
		}
		if params[kind-32] != nil {
			return info, nil, errInvalid
		}
		unit := cfg.take(int(cfg.number(2)))
		params[kind-32], err = rbsp(unit, kind)
		if err != nil {
			return info, nil, err
		}
	}
	if !cfg.done() || len(params[0]) == 0 || len(params[1]) == 0 || len(params[2]) == 0 {
		return info, nil, errInvalid
	}
	if err = info.readVPS(bitReader{buf: params[0]}); err != nil {
		return info, nil, err
	}
	if err = info.readSPS(bitReader{buf: params[1]}, pic); err != nil {
		return info, nil, err
	}
	if err = info.readPPS(bitReader{buf: params[2]}); err != nil {
		return info, nil, err
	}
	sample := cursor{data: pic.sample}
	length := sample.number(lengthBytes)
	if sample.bad || length != uint64(len(sample.data)) || length < 3 {
		return info, nil, errInvalid
	}
	kind := sample.data[0] >> 1
	if kind != 19 && kind != 20 {
		return info, nil, errUnsupported
	}
	buf, err := rbsp(sample.data, kind)
	if err != nil {
		return info, nil, err
	}
	slice, err := info.sliceHeader(bitReader{buf: buf})
	return info, slice, err
}

// Only the single-layer form of profile_tier_level is supported.
func profileTier(b *bitReader) bool {
	if b.read(2) != 0 {
		return false
	}
	b.read(1)
	id := b.read(5)
	b.read(32) // profile compatibility flags
	b.read(48) // constraints
	level := b.read(8)
	return id >= 1 && id <= 4 && level > 0 && !b.bad
}

func ordering(b *bitReader) bool {
	b.read(1) // only one temporal sub-layer
	buffer, reorder := b.ue(), b.ue()
	b.ue()
	return !b.bad && buffer <= 15 && reorder <= buffer
}

func (s *stream) readVPS(b bitReader) error {
	s.vps = b.read(4)
	if b.read(2) != 3 || b.read(9) != 0 || !b.flag() || b.read(16) != 0xffff ||
		!profileTier(&b) || !ordering(&b) || b.read(6) != 0 || b.ue() != 0 || b.read(2) != 0 {
		return errUnsupported
	}
	if !b.finished() {
		return errInvalid
	}
	return nil
}

func (s *stream) readSPS(b bitReader, p picture) error {
	if b.read(4) != s.vps || b.read(3) != 0 || !b.flag() || !profileTier(&b) {
		return errUnsupported
	}
	s.sps = b.ue()
	if s.sps > 15 || b.ue() != 1 {
		return errUnsupported
	}
	s.cw, s.ch = b.ue(), b.ue()
	if !validSize(s.cw, s.ch) {
		return errDimensions
	}
	w, h := s.cw, s.ch
	if b.flag() {
		if b.ue() != 0 {
			return errUnsupported
		}
		w -= 2 * b.ue()
		if b.ue() != 0 {
			return errUnsupported
		}
		h -= 2 * b.ue()
	}
	if w != p.w || h != p.h {
		return errDimensions
	}
	if b.ue() != 0 || b.ue() != 0 || b.ue() > 12 || !ordering(&b) {
		return errUnsupported
	}
	minLog := 3 + b.ue()
	ctuLog := minLog + b.ue()
	if minLog > 5 || ctuLog < 4 || ctuLog > 6 {
		return errInvalid
	}
	s.minCU, s.ctu = 1<<minLog, 1<<ctuLog
	if s.cw%s.minCU != 0 || s.ch%s.minCU != 0 {
		return errDimensions
	}
	transform := 2 + b.ue()
	maxTransform := transform + b.ue()
	if transform >= minLog || maxTransform > min(5, ctuLog) || b.ue() > ctuLog-transform || b.ue() > ctuLog-transform {
		return errInvalid
	}
	if b.flag() {
		return errUnsupported
	} // scaling lists
	b.read(1) // AMP
	s.sao = b.flag()
	if !b.flag() || b.read(8) != 0x77 {
		return errUnsupported
	}
	minPCM := 3 + b.ue()
	maxPCM := minPCM + b.ue()
	if minPCM < minLog || maxPCM > min(ctuLog, 5) {
		return errInvalid
	}
	s.minPCM, s.maxPCM = 1<<minPCM, 1<<maxPCM
	if !b.flag() || b.ue() != 0 || b.flag() {
		return errUnsupported
	} // disable PCM filtering, no reference sets
	b.read(2)
	if b.flag() && !s.readVUI(&b) {
		return errUnsupported
	}
	// image.YCbCr uses full-range samples. Without an explicit range
	// indication, HEVC would default to limited range.
	if !s.fullRange || b.flag() {
		return errUnsupported
	}
	if !b.finished() {
		return errInvalid
	}
	return nil
}

func (s *stream) readVUI(b *bitReader) bool {
	if b.flag() && b.read(8) == 255 {
		b.read(32)
	}
	if b.flag() {
		b.read(1)
	}
	if b.flag() {
		b.read(3)
		s.fullRange = b.flag()
		if !s.fullRange {
			return false
		}
		if b.flag() {
			b.read(16)
			matrix := b.read(8)
			if matrix != 5 && matrix != 6 && matrix != 2 {
				return false
			}
		}
	}
	if b.flag() && (b.ue() > 5 || b.ue() > 5) {
		return false
	}
	b.read(1)
	if b.flag() {
		return false
	} // field sequence
	b.read(1)
	if b.flag() {
		return false
	} // default display window
	if b.flag() {
		b.read(64)
		if b.flag() {
			b.ue()
		}
		if b.flag() {
			return false
		} // HRD
	}
	if b.flag() {
		b.read(3)
		for range 5 {
			b.ue()
		}
	}
	return !b.bad
}

func (s *stream) readPPS(b bitReader) error {
	s.pps = b.ue()
	if s.pps > 63 || b.ue() != s.sps || b.flag() {
		return errUnsupported
	}
	s.outputFlag = b.flag()
	s.extraBits = b.read(3)
	b.read(2)
	if b.ue() > 14 || b.ue() > 14 {
		return errInvalid
	}
	s.qp = 26 + b.se()
	if s.qp < 0 || s.qp > 51 {
		return errInvalid
	}
	b.read(2)
	if b.flag() {
		b.ue()
	}
	b.se()
	b.se()
	s.chromaOffsets = b.flag()
	b.read(2)
	if b.read(3) != 0 {
		return errUnsupported
	} // transquant bypass, tiles, WPP
	s.loopAcross = b.flag()
	if b.flag() {
		s.override = b.flag()
		s.deblockOff = b.flag()
		if !s.deblockOff {
			b.se()
			b.se()
		}
	}
	if b.flag() {
		return errUnsupported
	}
	b.read(1)
	b.ue()
	if b.read(2) != 0 {
		return errUnsupported
	}
	if !b.finished() {
		return errInvalid
	}
	return nil
}

func (s *stream) sliceHeader(b bitReader) ([]byte, error) {
	if !b.flag() {
		return nil, errUnsupported
	}
	b.read(1)
	if b.ue() != s.pps || b.read(s.extraBits) != 0 || b.ue() != 2 {
		return nil, errUnsupported
	}
	if s.outputFlag && !b.flag() || s.sao && b.read(2) != 0 {
		return nil, errUnsupported
	}
	s.qp += b.se()
	if s.qp < 0 || s.qp > 51 {
		return nil, errInvalid
	}
	if s.chromaOffsets {
		b.se()
		b.se()
	}
	if s.override && b.flag() {
		s.deblockOff = b.flag()
		if !s.deblockOff {
			b.se()
			b.se()
		}
	}
	if s.loopAcross && !s.deblockOff {
		b.read(1)
	}
	if !b.align() {
		return nil, errInvalid
	}
	data := b.buf[b.pos/8:]
	// Check the minimum possible PCM payload before any raster allocation.
	if len(data) < s.cw*s.ch*3/2+4 {
		return nil, errInvalid
	}
	return data, nil
}
