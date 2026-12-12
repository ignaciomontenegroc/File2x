package mp3decode

import "errors"

// MPEG codes are MSB first. Each part2_3_length is a hard boundary, even
// when consecutive channels share a byte. An exhausted reader is sticky.
type bits struct {
	data     []byte
	pos, end int
	failed   bool
}

func (b *bits) read(n int) int {
	if b.failed || b.pos+n > b.end {
		b.failed = true
		return 0
	}
	v := 0
	for n > 0 {
		left := 8 - (b.pos & 7)
		take := min(n, left)
		v = v<<take | (int(b.data[b.pos/8])>>(left-take))&((1<<take)-1)
		b.pos += take
		n -= take
	}
	return v
}

type codeword struct{ length, value int }

// Positive edges are node indices, negative edges are complemented
// symbols. No input bytes are used to construct the trees.
type tree [][2]int16

var books [34]tree
var linbits = [32]int{16: 1, 2, 3, 4, 6, 8, 10, 13, 4, 5, 6, 7, 8, 9, 11, 13}

func init() {
	for index, table := range codes {
		if len(table.words) == 0 {
			continue
		}
		t := make(tree, 1, len(table.words))
		for i, word := range table.words {
			node := int16(0)
			for j := word.length - 1; j > 0; j-- {
				bit := word.value >> j & 1
				if t[node][bit] == 0 {
					t[node][bit] = int16(len(t))
					t = append(t, [2]int16{})
				}
				node = t[node][bit]
			}
			symbol := i/table.width*16 + i%table.width
			t[node][word.value&1] = ^int16(symbol)
		}
		books[index] = t
	}
	for i := 17; i <= 23; i++ {
		books[i] = books[16]
	}
	for i := 25; i <= 31; i++ {
		books[i] = books[24]
	}
}

func (b *bits) symbol(t tree) int {
	node := int16(0)
	for node >= 0 {
		if b.pos == b.end {
			b.failed = true
			return 0
		}
		bit := b.data[b.pos/8] >> (7 - (b.pos & 7)) & 1
		b.pos++
		node = t[node][bit]
	}
	return int(^node)
}

func (b *bits) signed(value, escape int) int {
	if value == 15 {
		value += b.read(escape)
	}
	if value != 0 && b.read(1) != 0 {
		value = -value
	}
	return value
}

func (g *granule) unpack(b *bits, values *[576]int) error {
	i, region := 0, 0
	for ; i < 2*g.pairs; i += 2 {
		for region < 2 && i >= g.boundary[region] {
			region++
		}
		index := g.table[region]
		if index == 0 {
			continue
		}
		pair := b.symbol(books[index])
		values[i] = b.signed(pair>>4, linbits[index])
		values[i+1] = b.signed(pair&15, linbits[index])
		if b.failed {
			return errors.New("truncated MP3 Huffman pair")
		}
	}
	for i <= 572 && b.pos < b.end {
		mask := b.symbol(books[32+g.countTable])
		var quad [4]int
		for j := range quad {
			quad[j] = b.signed(mask>>(3-j)&1, 0)
		}
		// A partial final quad is stuffing. Never use the sign bits
		// from the next channel or write a partially decoded quad.
		if b.failed {
			break
		}
		copy(values[i:i+4], quad[:])
		i += 4
	}
	return nil
}
