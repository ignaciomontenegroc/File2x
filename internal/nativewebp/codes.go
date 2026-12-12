package nativewebp

import (
	"math/bits"
	"sort"
)

type bitWriter struct {
	data   []byte
	window uint32
	n      uint
}

func (b *bitWriter) write(v int, n uint) {
	b.window |= uint32(v) << b.n
	b.n += n
	for b.n >= 8 {
		b.data = append(b.data, byte(b.window))
		b.window >>= 8
		b.n -= 8
	}
}

type code struct {
	value int
	n     uint
}

func (b *bitWriter) emit(c code) {
	b.write(c.value, c.n)
}

// Construct a Huffman tree by merging two sorted queues, one for leaves
// and one for internal nodes. If rare symbols would exceed the format's
// depth limit, raise their minimum weight and rebuild.
func codeLengths(freq []int, limit byte) []byte {
	var leaves []int
	for i, f := range freq {
		if f > 0 {
			leaves = append(leaves, i)
		}
	}
	sort.SliceStable(leaves, func(i, j int) bool { return freq[leaves[i]] < freq[leaves[j]] })
	lengths := make([]byte, len(freq))
	if len(leaves) <= 1 {
		if len(leaves) == 0 {
			lengths[0] = 1
		} else {
			lengths[leaves[0]] = 1
		}
		return lengths
	}
	size := len(leaves)
	weights := make([]int, 2*size-1)
	parents := make([]int, len(weights))
	depth := make([]byte, len(weights))
	for floor := 1; ; floor *= 2 {
		for i, sym := range leaves {
			weights[i] = max(floor, freq[sym])
		}
		leaf, other := 0, size
		take := func(end int) int {
			if leaf < size && (other == end || weights[leaf] <= weights[other]) {
				leaf++
				return leaf - 1
			}
			other++
			return other - 1
		}
		for i := size; i < len(weights); i++ {
			x, y := take(i), take(i)
			weights[i] = weights[x] + weights[y]
			parents[x], parents[y] = i, i
		}
		var longest byte
		for i := len(weights) - 2; i >= 0; i-- {
			depth[i] = depth[parents[i]] + 1
			longest = max(longest, depth[i])
		}
		if longest <= limit {
			for i, sym := range leaves {
				lengths[sym] = depth[i]
			}
			return lengths
		}
	}
}

func canonical(lengths []byte) []code {
	var counts, next [16]int
	used := 0
	for _, n := range lengths {
		if n != 0 {
			counts[n]++
			used++
		}
	}
	out := make([]code, len(lengths))
	if used == 1 {
		return out // implicit leaf uses zero bits
	}
	for i := 1; i < len(next); i++ {
		next[i] = (next[i-1] + counts[i-1]) * 2
	}
	for i, n := range lengths {
		if n != 0 {
			out[i] = code{int(bits.Reverse16(uint16(next[n])) >> (16 - n)), uint(n)}
			next[n]++
		}
	}
	return out
}

type run struct {
	symbol int
	extra  code
}

func lengthRuns(lengths []byte) []run {
	var runs []run
	for len(lengths) > 0 {
		v := lengths[0]
		n := 1
		for n < len(lengths) && lengths[n] == v {
			n++
		}
		lengths = lengths[n:]
		if v != 0 {
			runs = append(runs, run{symbol: int(v)})
			n--
		}
		for n >= 3 {
			switch {
			case v != 0:
				k := min(n, 6)
				runs = append(runs, run{16, code{k - 3, 2}})
				n -= k
			case n >= 11:
				k := min(n, 138)
				runs = append(runs, run{18, code{k - 11, 7}})
				n -= k
			default:
				runs = append(runs, run{17, code{n - 3, 3}})
				n = 0
			}
		}
		for ; n > 0; n-- {
			runs = append(runs, run{symbol: int(v)})
		}
	}
	return runs
}

func (b *bitWriter) simple(first, second int) {
	b.write(1, 1)
	if second < 0 {
		b.write(0, 1)
	} else {
		b.write(1, 1)
	}
	if first < 2 {
		b.write(0, 1)
		b.write(first, 1)
	} else {
		b.write(1, 1)
		b.write(first, 8)
	}
	if second >= 0 {
		b.write(second, 8)
	}
}

func (b *bitWriter) tree(freq []int) []code {
	lengths := codeLengths(freq, 15)
	first, last, count := -1, -1, 0
	for sym, n := range lengths {
		if n != 0 {
			if first < 0 {
				first = sym
			} else {
				last = sym
			}
			count++
		}
	}
	if count <= 2 && first < 256 && last < 256 {
		b.simple(first, last)
		return canonical(lengths)
	}
	runs := lengthRuns(lengths)
	var hist [19]int
	for _, r := range runs {
		hist[r.symbol]++
	}
	meta := codeLengths(hist[:], 7)
	table := canonical(meta)
	n := len(lengthOrder)
	for n > 4 && meta[lengthOrder[n-1]] == 0 {
		n--
	}
	b.write(0, 1)
	b.write(n-4, 4)
	for _, i := range lengthOrder[:n] {
		b.write(int(meta[i]), 3)
	}
	b.write(0, 1) // full alphabet
	for _, r := range runs {
		b.emit(table[r.symbol])
		b.emit(r.extra)
	}
	return canonical(lengths)
}
