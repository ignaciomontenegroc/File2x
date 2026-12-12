package mp3decode

import (
	"encoding/binary"
	"errors"
)

type bands struct {
	long  [23]int
	short [14]int
}

// ISO/IEC 11172-3, Table B.8, in sampling_frequency index order.
// The last band of each window has implicit scalefactor zero.
var divisions = [3]bands{
	{
		[23]int{0, 4, 8, 12, 16, 20, 24, 30, 36, 44, 52, 62, 74, 90, 110, 134, 162, 196, 238, 288, 342, 418, 576},
		[14]int{0, 4, 8, 12, 16, 22, 30, 40, 52, 66, 84, 106, 136, 192},
	},
	{
		[23]int{0, 4, 8, 12, 16, 20, 24, 30, 36, 42, 50, 60, 72, 88, 106, 128, 156, 190, 230, 276, 330, 384, 576},
		[14]int{0, 4, 8, 12, 16, 22, 28, 38, 50, 64, 80, 100, 126, 192},
	},
	{
		[23]int{0, 4, 8, 12, 16, 20, 24, 30, 36, 44, 54, 66, 82, 102, 126, 156, 194, 240, 296, 364, 448, 550, 576},
		[14]int{0, 4, 8, 12, 16, 22, 30, 42, 58, 78, 104, 138, 180, 192},
	},
}

type header struct {
	rate, channels, size int
	bands                *bands
	ms, crc              bool
}

func parseHeader(p []byte) (header, error) {
	if len(p) < 4 || p[0] != 0xff || p[1]&0xfe != 0xfa {
		return header{}, errors.New("expected MPEG-1 Layer III frame")
	}
	rateIndex := p[2] >> 2 & 3
	kbps := [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}[p[2]>>4]
	if rateIndex == 3 || kbps == 0 || p[3]&3 != 0 {
		return header{}, errors.New("unsupported MP3 rate, bitrate or emphasis")
	}
	rate := [3]int{44100, 48000, 32000}[rateIndex]
	h := header{
		rate: rate, channels: 2, bands: &divisions[rateIndex],
		size: 144000*kbps/rate + int(p[2]>>1&1), crc: p[1]&1 == 0,
	}
	switch p[3] >> 6 {
	case 3:
		h.channels = 1
	case 1:
		if p[3]&0x10 != 0 {
			return header{}, errors.New("MP3 intensity stereo is unsupported")
		}
		h.ms = p[3]&0x20 != 0
	}
	return h, nil
}

type granule struct {
	length, pairs, gain, compress int
	block                         int
	mixed, pre                    bool
	subgain                       [3]int
	boundary                      [2]int
	table                         [3]int
	scaleShift, countTable        int
}

type sideInfo struct {
	back  int
	reuse [2]int
	data  [2][2]granule
}

func (h header) side(p []byte) (sideInfo, []byte, error) {
	var s sideInfo
	offset := 4
	if h.crc {
		offset += 2
	}
	size := 32
	if h.channels == 1 {
		size = 17
	}
	data := p[offset : offset+size]
	if h.crc && checksum(p[2:4], data) != binary.BigEndian.Uint16(p[4:6]) {
		return s, nil, errors.New("invalid MP3 frame CRC")
	}
	b := bits{data: data, end: size * 8}
	s.back = b.read(9)
	b.read(7 - 2*h.channels) // private bits
	for ch := range h.channels {
		s.reuse[ch] = b.read(4)
	}
	for gr := range s.data {
		for ch := range h.channels {
			g := &s.data[gr][ch]
			g.length = b.read(12)
			g.pairs = b.read(9)
			g.gain = b.read(8)
			g.compress = b.read(4)
			if g.pairs > 288 {
				return s, nil, errors.New("invalid MP3 big_values")
			}
			if b.read(1) != 0 {
				g.block = b.read(2)
				g.mixed = b.read(1) != 0
				if g.block == 0 || (g.mixed && g.block != 2) {
					return s, nil, errors.New("invalid MP3 window switching")
				}
				g.table[0], g.table[1] = b.read(5), b.read(5)
				for i := range g.subgain {
					g.subgain[i] = b.read(3)
				}
				g.boundary = [2]int{36, 576}
			} else {
				for i := range g.table {
					g.table[i] = b.read(5)
				}
				a := 1 + b.read(4)
				z := a + 1 + b.read(3)
				if z >= len(h.bands.long) {
					return s, nil, errors.New("invalid MP3 region lengths")
				}
				g.boundary = [2]int{h.bands.long[a], h.bands.long[z]}
			}
			for _, index := range g.table {
				if index == 4 || index == 14 {
					return s, nil, errors.New("reserved MP3 Huffman codebook")
				}
			}
			g.pre = b.read(1) != 0
			g.scaleShift = 1 + b.read(1)
			g.countTable = b.read(1)
			if g.block == 2 && s.reuse[ch] != 0 {
				return s, nil, errors.New("invalid MP3 short block scalefactor reuse")
			}
		}
		left, right := s.data[gr][0], s.data[gr][1]
		if h.ms && (left.block != right.block || left.mixed != right.mixed) {
			return s, nil, errors.New("inconsistent MP3 mid/side windows")
		}
	}
	return s, p[offset+size:], nil
}

// The MPEG audio CRC protects the last 16 header bits and the side
// information. Quantized samples in the main data are not covered.
func checksum(header, side []byte) uint16 {
	crc := uint16(0xffff)
	for _, part := range [][]byte{header, side} {
		for _, v := range part {
			crc ^= uint16(v) << 8
			for range 8 {
				if crc&0x8000 != 0 {
					crc = crc<<1 ^ 0x8005
				} else {
					crc <<= 1
				}
			}
		}
	}
	return crc
}
