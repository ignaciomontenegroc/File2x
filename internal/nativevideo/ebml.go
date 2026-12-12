package nativevideo

import (
	"math"
	"math/bits"
)

// EBML IDs include their leading marker. Size values and block track
// numbers do not. Unknown lengths are deliberately unsupported.
func vint(b []byte, id bool) (uint64, int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	n := bits.LeadingZeros8(b[0]) + 1
	if n > len(b) || (id && n > 4) {
		return 0, 0
	}
	v := uint64(b[0])
	if !id {
		v ^= 1 << (8 - n)
	}
	for _, x := range b[1:n] {
		v = v<<8 | uint64(x)
	}
	return v, n
}

func ebmlHeader(b []byte) (uint64, int, int64, error) {
	id, i := vint(b, true)
	size, j := vint(b[i:], false)
	if i == 0 || j == 0 || size == (uint64(1)<<(7*j))-1 {
		return 0, 0, 0, errInvalid
	}
	return id, i + j, int64(size), nil
}

func (s *source) elementAt(pos int64) (uint64, int64, int64, error) {
	b, err := s.read(pos, min(int64(12), s.size-pos), 12)
	if err != nil {
		return 0, 0, 0, err
	}
	id, n, size, err := ebmlHeader(b)
	start := pos + int64(n)
	if err != nil || size > s.size-start {
		return 0, 0, 0, errInvalid
	}
	return id, start, start + size, nil
}

func elements(b []byte, visit func(uint64, []byte) error) error {
	for count := 0; len(b) > 0; count++ {
		id, n, size, err := ebmlHeader(b)
		if err != nil || size > int64(len(b)-n) || count >= 1000000 {
			return errInvalid
		}
		end := n + int(size)
		if id != 0xec && id != 0xbf { // Void and CRC-32 are excluded when rebuilding.
			if err := visit(id, b[n:end:end]); err != nil {
				return err
			}
		}
		b = b[end:]
	}
	return nil
}

type fields map[uint64][]byte

func unique(b []byte) (fields, error) {
	f := fields{}
	err := elements(b, func(id uint64, p []byte) error {
		if f[id] != nil || len(f) >= 128 {
			return errInvalid
		}
		f[id] = p
		return nil
	})
	return f, err
}

func uintValue(b []byte) uint64 {
	if len(b) > 8 {
		return 0
	}
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return v
}

func floatValue(b []byte) float64 {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(be.Uint32(b)))
	case 8:
		return math.Float64frombits(be.Uint64(b))
	}
	return math.NaN()
}

func integer(v uint64) []byte {
	b := be.AppendUint64(nil, v)
	return b[min(7, bits.LeadingZeros64(v)/8):]
}

func ebmlSize(size int, n int) []byte {
	for uint64(size) >= (uint64(1)<<(7*n))-1 {
		n++
	}
	return be.AppendUint64(nil, uint64(size)|(1<<(7*n)))[8-n:]
}

func put(dst []byte, id uint64, payload []byte) []byte {
	dst = append(dst, integer(id)...)
	dst = append(dst, ebmlSize(len(payload), 1)...)
	return append(dst, payload...)
}

func element(id uint64, parts ...[]byte) []byte {
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	b := append(integer(id), ebmlSize(size, 1)...)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}
