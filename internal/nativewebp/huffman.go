package nativewebp

import (
	"bufio"
	"io"
	"math/bits"
)

const (
	greenAlphabet    = 256 + 24
	distanceAlphabet = 40
)

var lengthOrder = [...]int{17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// left excludes the RIFF pad and any subsequent chunks. Reads use a sticky
// error so a partial symbol can never borrow bytes from the next chunk.
type bitReader struct {
	in     *bufio.Reader
	left   int
	window uint32
	n      uint
	err    error
}

func (b *bitReader) pull() {
	v, err := b.in.ReadByte()
	if err != nil {
		b.err = err
		return
	}
	b.left--
	b.window |= uint32(v) << b.n
	b.n += 8
}

func (b *bitReader) read(n uint) int {
	for b.n < n {
		if b.err != nil {
			return 0
		}
		if b.left == 0 {
			b.err = io.ErrUnexpectedEOF
			return 0
		}
		b.pull()
	}
	v := b.window & (1<<n - 1)
	b.window >>= n
	b.n -= n
	return int(v)
}

// The fast table stores symbol<<4 | length. Longer codes use the canonical
// interval for each length, keeping memory linear in the alphabet size even
// for a very unbalanced tree.
type huffman struct {
	fast               [256]uint16
	first, count, base [16]uint16
	symbols            []uint16
}

func buildTree(lengths []byte) (huffman, error) {
	var t huffman
	total := 0
	for _, n := range lengths {
		if n > 15 {
			return t, errInvalid
		}
		if n != 0 {
			t.count[n]++
			total++
		}
	}
	code, offset := 0, 0
	for n := 1; n <= 15; n++ {
		code <<= 1
		t.first[n], t.base[n] = uint16(code), uint16(offset)
		code += int(t.count[n])
		offset += int(t.count[n])
		if code > 1<<n {
			return t, errInvalid
		}
	}
	if code != 1<<15 && !(total == 1 && t.count[1] == 1) {
		return t, errInvalid
	}
	t.symbols = make([]uint16, total)
	next := t.base
	for sym, n := range lengths {
		if n == 0 {
			continue
		}
		i := next[n]
		next[n]++
		t.symbols[i] = uint16(sym)
		if n <= 8 {
			c := t.first[n] + i - t.base[n]
			for k := int(bits.Reverse8(byte(c)) >> (8 - n)); k < 256; k += 1 << n {
				t.fast[k] = uint16(sym<<4) | uint16(n)
			}
		}
	}
	return t, nil
}

func (t *huffman) symbol(b *bitReader) int {
	if len(t.symbols) == 1 {
		return int(t.symbols[0])
	}
	if b.n < 8 && b.left > 0 && b.err == nil {
		b.pull()
	}
	entry := t.fast[byte(b.window)]
	if n := uint(entry & 15); n != 0 && n <= b.n {
		b.window >>= n
		b.n -= n
		return int(entry >> 4)
	}
	// Canonical codes are read most significant bit first within the
	// otherwise least-significant-bit-first VP8L stream.
	code := 0
	for n := 1; n <= 15; n++ {
		code = code*2 + b.read(1)
		d := code - int(t.first[n])
		if d >= 0 && d < int(t.count[n]) {
			return int(t.symbols[int(t.base[n])+d])
		}
	}
	b.err = errInvalid
	return 0
}

func (b *bitReader) tree(size int) (huffman, error) {
	lengths := make([]byte, size)
	if b.read(1) != 0 {
		count := 1 + b.read(1)
		sym := b.read(uint(1 + 7*b.read(1)))
		for i := 0; i < count; i++ {
			if i != 0 {
				sym = b.read(8)
			}
			if sym >= size {
				return huffman{}, errInvalid
			}
			lengths[sym] = 1
		}
	} else {
		var meta [19]byte
		for _, sym := range lengthOrder[:4+b.read(4)] {
			meta[sym] = byte(b.read(3))
		}
		t, err := buildTree(meta[:])
		if err != nil {
			return huffman{}, err
		}
		// The optional limit counts encoded symbols. An individual repeat
		// can therefore fill more than one slot in the output alphabet.
		limit := size
		if b.read(1) != 0 {
			limit = 2 + b.read(uint(2+2*b.read(3)))
			if limit > size {
				return huffman{}, errInvalid
			}
		}
		prev := byte(8)
		for i := 0; i < size && limit > 0; limit-- {
			sym := t.symbol(b)
			if b.err != nil {
				return huffman{}, b.err
			}
			var v byte
			run := 1
			switch sym {
			case 16:
				v, run = prev, 3+b.read(2)
			case 17:
				run = 3 + b.read(3)
			case 18:
				run = 11 + b.read(7)
			default:
				v = byte(sym)
				if v != 0 {
					prev = v
				}
			}
			if run > size-i {
				return huffman{}, errInvalid
			}
			for ; run > 0; run-- {
				lengths[i] = v
				i++
			}
		}
	}
	if b.err != nil {
		return huffman{}, b.err
	}
	return buildTree(lengths)
}
