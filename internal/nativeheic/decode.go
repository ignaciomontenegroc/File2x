package nativeheic

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
)

// DecodeConfig validates the item, parameter sets and slice header without
// allocating an image or entropy decoding the coding tree.
func DecodeConfig(r io.Reader) (image.Config, error) {
	bounds, _, err := readImage(r, false)
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{Width: bounds.Dx(), Height: bounds.Dy(), ColorModel: color.YCbCrModel}, nil
}

// Decode reconstructs the primary SDR image.
func Decode(r io.Reader) (image.Image, error) {
	_, img, err := readImage(r, true)
	return img, err
}

func readImage(r io.Reader, pixels bool) (image.Rectangle, image.Image, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return image.Rectangle{}, nil, err
	}
	if len(data) > maxFileSize {
		return image.Rectangle{}, nil, errInvalid
	}
	l, err := demux(data)
	if err != nil {
		return image.Rectangle{}, nil, err
	}
	var dst *image.YCbCr
	total := 0
	for i, p := range l.tiles {
		s, slice, err := readPicture(p)
		if err != nil {
			return image.Rectangle{}, nil, fmt.Errorf("tile %d: %w", i+1, err)
		}
		total += s.cw * s.ch
		if total > maxPixels {
			return image.Rectangle{}, nil, errDimensions
		}
		if !pixels {
			continue
		}
		img, err := s.decode(slice)
		if err != nil {
			return image.Rectangle{}, nil, fmt.Errorf("tile %d: %w", i+1, err)
		}
		if len(l.tiles) == 1 && l.rotation == 0 && img.Bounds() == l.bounds() {
			return l.bounds(), img, nil
		}
		if dst == nil {
			dst = image.NewYCbCr(l.bounds(), image.YCbCrSubsampleRatio420)
		}
		l.place(dst, img.(*image.YCbCr), i)
	}
	return l.bounds(), dst, nil
}

type stream struct {
	width, height              int // clean aperture
	cw, ch                     int // coded picture
	vps, sps, pps              int
	minCU, ctu, minPCM, maxPCM int
	qp, extraBits              int

	fullRange, outputFlag, sao     bool
	chromaOffsets, loopAcross      bool
	deblockOff, override           bool
	scaling, wpp, signHide, smooth bool
	saoY, saoC                     bool
	chromaQP, beta, tc, qg         int
	rowEnds                        []int
}

func readPicture(pic picture) (stream, []byte, error) {
	var info stream
	var err error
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
		params[kind-32], err = rbsp(bytes.Clone(unit), kind)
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
	buf, err := rbsp(bytes.Clone(sample.data), kind)
	if err != nil {
		return info, nil, err
	}
	slice, err := info.sliceHeader(bitReader{buf: buf})
	if err == nil && len(info.rowEnds) > 0 {
		err = info.mapRowEnds(sample.data[2:], len(buf)-len(slice))
	}
	return info, slice, err
}

// The entry point distances count emulation prevention bytes. Translate
// them to absolute offsets in the unescaped CABAC payload for validation.
func (s *stream) mapRowEnds(escaped []byte, header int) error {
	i, decoded, zeros := 0, 0, 0
	advance := func() {
		b := escaped[i]
		i++
		if zeros == 2 && b == 3 {
			zeros = 0
			return
		}
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
		decoded++
	}
	for decoded < header && i < len(escaped) {
		advance()
	}
	for row, size := range s.rowEnds {
		if size < 2 || size >= len(escaped)-i {
			return errInvalid
		}
		for range size {
			advance()
		}
		s.rowEnds[row] = decoded - header
	}
	return nil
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
	interDepth, intraDepth := b.ue(), b.ue()
	if transform >= minLog || maxTransform > min(5, ctuLog) || interDepth > ctuLog-transform || intraDepth > ctuLog-transform {
		return errInvalid
	}
	s.scaling = b.flag()
	if s.scaling && b.flag() {
		return errUnsupported
	}
	b.read(1) // AMP
	s.sao = b.flag()
	if b.flag() {
		if b.read(8) != 0x77 {
			return errUnsupported
		}
		minPCM := 3 + b.ue()
		maxPCM := minPCM + b.ue()
		if minPCM < minLog || maxPCM > min(ctuLog, 5) {
			return errInvalid
		}
		s.minPCM, s.maxPCM = 1<<minPCM, 1<<maxPCM
		if !b.flag() {
			return errUnsupported
		}
	} else if s.minCU != 8 || s.ctu != 32 || transform != 2 || maxTransform != 5 || intraDepth != 0 || s.cw%32 != 0 || s.ch%32 != 0 || s.cw*s.ch > 1<<20 {
		return errUnsupported
	}
	if b.ue() != 0 || b.flag() {
		return errUnsupported
	} // disable PCM filtering, no reference sets
	b.read(1)
	s.smooth = b.flag()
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
	s.signHide = b.flag()
	b.read(1)
	if b.ue() > 14 || b.ue() > 14 {
		return errInvalid
	}
	s.qp = 26 + b.se()
	if s.qp < 0 || s.qp > 51 {
		return errInvalid
	}
	b.read(1)
	if b.flag() {
		return errUnsupported
	}
	if b.flag() {
		depth := b.ue()
		if depth > 2 || s.minPCM == 0 && depth != 2 {
			return errUnsupported
		}
		s.qg = s.ctu >> depth
	}
	s.chromaQP = b.se()
	if b.se() != s.chromaQP || abs(s.chromaQP) > 12 {
		return errUnsupported
	}
	s.chromaOffsets = b.flag()
	b.read(2)
	if b.read(2) != 0 {
		return errUnsupported
	} // transquant bypass, tiles
	s.wpp = b.flag()
	s.loopAcross = b.flag()
	if b.flag() {
		s.override = b.flag()
		s.deblockOff = b.flag()
		if !s.deblockOff {
			s.beta, s.tc = b.se()*2, b.se()*2
			if abs(s.beta) > 12 || abs(s.tc) > 12 {
				return errInvalid
			}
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
	if s.outputFlag && !b.flag() {
		return nil, errUnsupported
	}
	if s.sao {
		s.saoY, s.saoC = b.flag(), b.flag()
	}
	s.qp += b.se()
	if s.qp < 0 || s.qp > 51 {
		return nil, errInvalid
	}
	if s.chromaOffsets {
		cb := b.se()
		if b.se() != cb || abs(cb) > 12 {
			return nil, errUnsupported
		}
		s.chromaQP += cb
	}
	if s.override && b.flag() {
		s.deblockOff = b.flag()
		if !s.deblockOff {
			s.beta, s.tc = b.se()*2, b.se()*2
			if abs(s.beta) > 12 || abs(s.tc) > 12 {
				return nil, errInvalid
			}
		}
	}
	if s.loopAcross && (!s.deblockOff || s.saoY || s.saoC) {
		b.read(1)
	}
	if s.wpp {
		if s.cw < 2*s.ctu {
			return nil, errUnsupported
		}
		count := b.ue()
		if count != (s.ch-1)/s.ctu {
			return nil, errInvalid
		}
		if count > 0 {
			bits := 1 + b.ue()
			if bits > 27 {
				return nil, errInvalid
			}
			for range count {
				s.rowEnds = append(s.rowEnds, 1+b.read(bits))
			}
		}
	}
	if !b.align() {
		return nil, errInvalid
	}
	data := b.buf[b.pos/8:]
	if s.minPCM == 0 {
		if len(data) < 2 {
			return nil, errInvalid
		}
		return data, nil
	}
	if s.wpp || s.saoY || s.saoC {
		return nil, errUnsupported
	}
	// Check the minimum possible PCM payload before any raster allocation.
	if len(data) < s.cw*s.ch*3/2+4 {
		return nil, errInvalid
	}
	return data, nil
}
