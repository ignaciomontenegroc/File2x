package nativeaudio

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5" // FLAC STREAMINFO checksum, not used for security.
	"errors"
	"hash"
	"io"
	"math/bits"
)

type streamInfo struct {
	minBlock, maxBlock int
	digest             [16]byte
}

func readFLAC(ctx context.Context, file io.ReaderAt, size int64) (source, error) {
	var s source
	var h [34]byte
	if _, err := file.ReadAt(h[:4], 0); err != nil {
		return s, err
	}
	if string(h[:4]) != "fLaC" {
		return s, errors.New("bad FLAC signature")
	}
	for pos := int64(4); ; {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		if _, err := file.ReadAt(h[:4], pos); err != nil {
			return s, err
		}
		last, kind, n := h[0]&128 != 0, h[0]&127, int64(be.Uint32(h[:4])&0xffffff)
		pos += 4
		if kind == 127 || n > size-pos || (kind == 0) != (s.flac == nil) {
			return s, errors.New("invalid FLAC metadata")
		}
		if kind == 0 {
			if n != 34 {
				return s, errors.New("invalid STREAMINFO size")
			}
			if _, err := file.ReadAt(h[:], pos); err != nil {
				return s, err
			}
			x := be.Uint64(h[10:])
			s.Info = Info{Rate: int(x >> 44), Channels: int(x>>41&7) + 1, Bits: int(x>>36&31) + 1, Samples: int64(x & ((1 << 36) - 1)), Codec: "flac"}
			s.flac = &streamInfo{int(be.Uint16(h[:])), int(be.Uint16(h[2:])), [16]byte(h[18:])}
			if s.Rate == 0 || s.Bits < 4 || s.flac.minBlock < 16 || s.flac.maxBlock < s.flac.minBlock {
				return s, errors.New("invalid FLAC stream parameters")
			}
		}
		pos += n
		if last {
			if pos >= size {
				return s, errors.New("missing FLAC frames")
			}
			s.data = io.NewSectionReader(file, pos, size-pos)
			return s, nil
		}
	}
}

// FLAC hashes signed, interleaved, little-endian samples with sign extension.
func hashPCM(h hash.Hash, pcm []int32, width int) {
	var b [4096]byte
	n := 0
	for _, x := range pcm {
		if n+4 > len(b) {
			h.Write(b[:n])
			n = 0
		}
		le.PutUint32(b[n:], uint32(x))
		n += width
	}
	h.Write(b[:n])
}

func crc8(crc, b byte) byte {
	crc ^= b
	for range 8 {
		if crc&128 != 0 {
			crc = crc<<1 ^ 7
		} else {
			crc <<= 1
		}
	}
	return crc
}

var crc16Table = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x8005
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return
}()

func crc16(crc uint16, b byte) uint16 { return crc<<8 ^ crc16Table[byte(crc>>8)^b] }

// One frame is decoded at a time. The sticky error stops bit reads immediately
// on truncation, including inside a long unary-coded residual.
type bitReader struct {
	ctx    context.Context
	r      *bufio.Reader
	err    error
	buf    uint64
	n      int
	crc    uint16
	header bool
	check  byte
	size   int
}

func (b *bitReader) read(n int) uint64 {
	if b.err != nil {
		return 0
	}
	for b.n < n {
		if b.size%4096 == 0 {
			if err := b.ctx.Err(); err != nil {
				b.err = err
				return 0
			}
			if b.size >= 1<<24 {
				b.err = errors.New("FLAC frame too large")
				return 0
			}
		}
		c, err := b.r.ReadByte()
		if err != nil {
			b.err = err
			return 0
		}
		b.size++
		b.crc = crc16(b.crc, c)
		if b.header {
			b.check = crc8(b.check, c)
		}
		b.buf = b.buf<<8 | uint64(c)
		b.n += 8
	}
	b.n -= n
	return b.buf >> b.n & ((1 << n) - 1)
}

func (b *bitReader) signed(n int) int64 { return int64(b.read(n)<<(64-n)) >> (64 - n) }

func (b *bitReader) unary(limit uint64) uint64 {
	var count uint64
	for b.err == nil {
		if b.n == 0 {
			b.read(8)
			if b.err != nil {
				return 0
			}
			b.n = 8
		}
		z := min(b.n, bits.LeadingZeros8(byte(b.buf<<(8-b.n))))
		count += uint64(z)
		if count > limit {
			b.err = errors.New("FLAC unary code out of range")
			return 0
		}
		if z < b.n {
			b.n -= z + 1
			return count
		}
		b.n = 0
	}
	return 0
}

func (b *bitReader) number() int64 {
	first := byte(b.read(8))
	n := bits.LeadingZeros8(^first)
	if n == 0 {
		return int64(first)
	}
	if n == 1 || n > 7 {
		return -1
	}
	v := int64(first & (127 >> n))
	for i := 1; i < n; i++ {
		c := b.read(8)
		if c>>6 != 2 {
			return -1
		}
		v = v<<6 | int64(c&63)
	}
	if v < 1<<([8]int{0, 0, 7, 11, 16, 21, 26, 31}[n]) {
		return -1
	}
	return v
}

type frameHeader struct {
	n, mode  int
	variable bool
}

func (b *bitReader) frame(s source, index, count int64) (frameHeader, error) {
	var h frameHeader
	if b.read(15) != 0x7ffc {
		return h, errors.New("bad FLAC frame sync")
	}
	h.variable = b.read(1) != 0
	size, rate := b.read(4), b.read(4)
	h.mode = int(b.read(4))
	depth := [8]int{s.Bits, 8, 12, 0, 16, 20, 24, 32}[b.read(3)]
	channels := h.mode + 1
	if h.mode >= 8 {
		channels = 2
	}
	if b.read(1) != 0 || h.mode > 10 || s.Channels != channels || depth != s.Bits {
		return h, errors.New("inconsistent FLAC frame parameters")
	}
	num := b.number()
	if (!h.variable && (num != index || num >= 1<<31)) || (h.variable && num != count) {
		return h, errors.New("discontinuous FLAC frames")
	}
	switch size {
	case 0:
		return h, errors.New("reserved FLAC block size")
	case 1:
		h.n = 192
	case 2, 3, 4, 5:
		h.n = 144 << size
	case 6:
		h.n = int(b.read(8)) + 1
	case 7:
		h.n = int(b.read(16)) + 1
	default:
		h.n = 1 << size
	}
	hz := [16]int{s.Rate, 88200, 176400, 192000, 8000, 16000, 22050, 24000, 32000, 44100, 48000, 96000}[rate]
	switch rate {
	case 12:
		hz = int(b.read(8)) * 1000
	case 13:
		hz = int(b.read(16))
	case 14:
		hz = int(b.read(16)) * 10
	}
	b.read(8)
	b.header = false
	if b.err != nil {
		return h, b.err
	}
	if b.check != 0 || hz != s.Rate || h.n > s.flac.maxBlock {
		return h, errors.New("invalid FLAC frame header or CRC")
	}
	return h, nil
}

func (s source) decodeFLAC(ctx context.Context, emit func([]int32) error) (int64, error) {
	r := bufio.NewReaderSize(s.data, 64<<10)
	sum := md5.New()
	check := s.flac.digest != [16]byte{}
	var channels [8][]int64
	var pcm []int32
	var count int64
	var prev frameHeader
	for index := int64(0); ; index++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if _, err := r.Peek(1); err == io.EOF {
			break
		} else if err != nil {
			return 0, err
		}
		b := bitReader{ctx: ctx, r: r, header: true}
		h, err := b.frame(s, index, count)
		if err != nil {
			return 0, err
		}
		if index > 0 && (h.variable != prev.variable || prev.n < s.flac.minBlock || (!h.variable && (h.n > prev.n || prev.n != s.flac.maxBlock))) {
			return 0, errors.New("inconsistent FLAC block sizes")
		}
		prev = h
		count += int64(h.n)
		if count >= 1<<36 || (s.Samples > 0 && count > s.Samples) {
			return 0, errors.New("too many FLAC samples")
		}
		for c := range s.Channels {
			depth := s.Bits
			if (c == 1 && (h.mode == 8 || h.mode == 10)) || (c == 0 && h.mode == 9) {
				depth++
			}
			if cap(channels[c]) < h.n {
				channels[c] = make([]int64, s.flac.maxBlock)
			}
			if err := b.subframe(channels[c][:h.n], depth); err != nil {
				return 0, err
			}
		}
		if b.read(b.n) != 0 {
			return 0, errors.New("invalid FLAC padding")
		}
		b.read(16)
		if b.err != nil {
			return 0, b.err
		}
		if b.crc != 0 {
			return 0, errors.New("invalid FLAC frame CRC")
		}
		if cap(pcm) < h.n*s.Channels {
			pcm = make([]int32, s.flac.maxBlock*s.Channels)
		}
		pcm = pcm[:h.n*s.Channels]
		for i := range h.n {
			switch h.mode {
			case 8:
				channels[1][i] = channels[0][i] - channels[1][i]
			case 9:
				channels[0][i] += channels[1][i]
			case 10:
				side := channels[1][i]
				channels[1][i] = channels[0][i] - (side >> 1)
				channels[0][i] = channels[1][i] + side
			}
			for c := range s.Channels {
				x := channels[c][i]
				if !fits(x, s.Bits) {
					return 0, errors.New("FLAC sample overflow")
				}
				pcm[i*s.Channels+c] = int32(x)
			}
		}
		if check {
			hashPCM(sum, pcm, s.width())
		}
		if emit != nil {
			if err := emit(pcm); err != nil {
				return 0, err
			}
		}
	}
	if count == 0 || (s.Samples != 0 && count != s.Samples) {
		return 0, errors.New("incorrect FLAC sample count")
	}
	if check && !bytes.Equal(sum.Sum(nil), s.flac.digest[:]) {
		return 0, errors.New("FLAC audio checksum mismatch")
	}
	return count, nil
}

func fits(x int64, n int) bool { return x >= -(1<<(n-1)) && x < 1<<(n-1) }

var fixedPredictor = [][]int64{nil, {1}, {2, -1}, {3, -3, 1}, {4, -6, 4, -1}}

func predict(p []int64, i int, coef []int64) int64 {
	var x int64
	for j, k := range coef {
		x += k * p[i-1-j]
	}
	return x
}

func (b *bitReader) subframe(p []int64, depth int) error {
	if b.read(1) != 0 {
		return errors.New("bad FLAC subframe sync")
	}
	kind := int(b.read(6))
	wasted := 0
	if b.read(1) != 0 {
		wasted = 1 + int(b.unary(uint64(depth-1)))
	}
	if b.err != nil {
		return b.err
	}
	depth -= wasted
	if depth <= 0 {
		return errors.New("invalid wasted bits")
	}
	switch {
	case kind == 0:
		x := b.signed(depth)
		for i := range p {
			p[i] = x
		}
	case kind == 1:
		for i := range p {
			p[i] = b.signed(depth)
		}
	case (kind >= 8 && kind <= 12) || kind >= 32:
		order := kind - 8
		if kind >= 32 {
			order = kind - 31
		}
		if order >= len(p) {
			return errors.New("invalid FLAC predictor order")
		}
		for i := range order {
			p[i] = b.signed(depth)
		}
		var coef []int64
		shift := 0
		if kind >= 32 {
			precision := int(b.read(4)) + 1
			shift = int(b.signed(5))
			if precision > 15 || shift < 0 {
				return errors.New("invalid FLAC LPC parameters")
			}
			coef = make([]int64, order)
			for i := range coef {
				coef[i] = b.signed(precision)
			}
		} else {
			coef = fixedPredictor[order]
		}
		if err := b.residual(p, order); err != nil {
			return err
		}
		for i := order; i < len(p); i++ {
			p[i] += predict(p, i, coef) >> shift
			if !fits(p[i], depth) {
				return errors.New("FLAC prediction overflow")
			}
		}
	default:
		return errors.New("reserved FLAC subframe kind")
	}
	if wasted > 0 {
		for i := range p {
			p[i] <<= wasted
		}
	}
	return b.err
}

func (b *bitReader) residual(p []int64, order int) error {
	width := 4 + int(b.read(2))
	parts := 1 << b.read(4)
	step := len(p) / parts
	if width > 5 || step <= order || len(p)%parts != 0 {
		return errors.New("invalid FLAC residual partition")
	}
	for i, end := order, step; end <= len(p); end += step {
		k := int(b.read(width))
		if k == (1<<width)-1 {
			raw := int(b.read(5))
			for ; i < end; i++ {
				p[i] = b.signed(raw)
			}
		} else {
			for ; i < end; i++ {
				v := b.unary(0xfffffffe>>k)<<k | b.read(k)
				if b.err != nil {
					return b.err
				}
				if v > 0xfffffffe {
					return errors.New("invalid FLAC residual")
				}
				p[i] = int64(v>>1) ^ -int64(v&1)
			}
		}
	}
	return b.err
}
