package nativeheic

import "math/bits"

// H.265 syntax elements are packed most significant bit first.
type bitWriter struct {
	buf []byte
	n   int
}

func (b *bitWriter) put(value, count int) {
	for i := count - 1; i >= 0; i-- {
		if b.n == 0 {
			b.buf = append(b.buf, 0)
		}
		b.buf[len(b.buf)-1] |= byte((value>>i)&1) << (7 - b.n)
		b.n = (b.n + 1) & 7
	}
}

func (b *bitWriter) ue(value int) {
	b.put(value+1, 2*bits.Len(uint(value+1))-1)
}

func (b *bitWriter) align() []byte {
	b.put(1, 1)
	b.n = 0
	return b.buf
}

// Insert emulation prevention after two zeros, even within PCM samples.
func escape(dst, src []byte) []byte {
	zeros := 0
	for _, v := range src {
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

func nal(kind byte, rbsp []byte) []byte {
	return escape([]byte{kind << 1, 1}, rbsp)
}

// data is privately owned by Decode. Unescape in place to keep the
// largest allocation bounded even for a full-resolution slice.
func rbsp(data []byte, kind byte) ([]byte, error) {
	if len(data) < 3 || data[0] != kind<<1 || data[1] != 1 {
		return nil, errInvalid
	}
	data = data[2:]
	n, zeros := 0, 0
	for i, v := range data {
		if zeros == 2 && v <= 3 {
			if v != 3 || i+1 == len(data) || data[i+1] > 3 {
				return nil, errInvalid
			}
			zeros = 0
			continue
		}
		data[n] = v
		n++
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return data[:n], nil
}

type bitReader struct {
	buf []byte
	pos int
	bad bool
}

func (b *bitReader) read(n int) int {
	if b.bad || n < 0 || n > len(b.buf)*8-b.pos {
		b.bad = true
		return 0
	}
	v := 0
	for range n {
		v = v<<1 | int(b.buf[b.pos/8]>>(7-b.pos%8)&1)
		b.pos++
	}
	return v
}

func (b *bitReader) flag() bool { return b.read(1) != 0 }

func (b *bitReader) ue() int {
	n := 0
	for !b.flag() {
		if b.bad || n == 28 {
			b.bad = true
			return 0
		}
		n++
	}
	return (1 << n) - 1 + b.read(n)
}

func (b *bitReader) se() int {
	u := b.ue()
	if u&1 == 0 {
		return -u / 2
	}
	return (u + 1) / 2
}

func (b *bitReader) align() bool {
	return b.flag() && b.read((-b.pos)&7) == 0 && !b.bad
}

func (b *bitReader) finished() bool { return b.align() && b.pos == 8*len(b.buf) }
