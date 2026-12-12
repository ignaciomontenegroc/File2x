package nativewebp

import (
	"bufio"
	"bytes"
	"testing"
)

func testReader(p []byte) *bitReader {
	return &bitReader{in: bufio.NewReader(bytes.NewReader(p)), left: len(p)}
}

func (b *bitWriter) stream() []byte {
	if b.n != 0 {
		return append(b.data, byte(b.window))
	}
	return b.data
}

func TestPrefixes(t *testing.T) {
	for v := 1; v <= 1<<20; v++ {
		sym, extra := prefixCode(v)
		reader := bitReader{window: uint32(extra.value), n: extra.n}
		if sym < 0 || sym >= 40 || (v <= 4096 && sym >= 24) || reader.prefix(sym) != v || reader.n != 0 || reader.err != nil {
			t.Fatalf("failed to represent %d with prefix %d", v, sym)
		}
	}
}

func TestHuffman(t *testing.T) {
	var freq [greenAlphabet]int
	// Fibonacci frequencies force a depth adjustment on the writer and
	// exercise long codes outside the decoder's fast lookup table.
	freq[0], freq[1] = 1, 1
	for i := 2; i < 30; i++ {
		freq[i] = freq[i-1] + freq[i-2]
	}
	freq[279] = 2
	var b bitWriter
	table := b.tree(freq[:])
	for i, n := range freq {
		if n != 0 {
			b.emit(table[i])
		}
	}
	r := testReader(b.stream())
	tree, err := r.tree(len(freq))
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range freq {
		if n != 0 && tree.symbol(r) != i {
			t.Fatalf("symbol %d did not round trip", i)
		}
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, invalid := range [][]byte{{}, {0, 0}, {1, 1, 1}, {2}, {2, 2}, {1, 2, 2, 3}, {16}} {
		if _, err := buildTree(invalid); err == nil {
			t.Fatalf("accepted invalid tree %v", invalid)
		}
	}
}

func solidTrees(b *bitWriter, g, r, blue, a int) {
	for _, v := range []int{g, r, blue, a, 0} {
		b.simple(v, -1)
	}
}

func TestEntropyMap(t *testing.T) {
	var b bitWriter
	b.write(0, 2) // no transform or cache
	b.write(1, 1)
	b.write(0, 3) // two 4x4 blocks
	b.write(0, 1)
	b.simple(0, 1)
	for range 4 {
		b.simple(0, -1)
	}
	b.write(0, 1)
	b.write(1, 1)
	solidTrees(&b, 42, 11, 19, 0)
	solidTrees(&b, 5, 7, 13, 127)
	got, err := testReader(b.stream()).decode(8, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{11, 42, 19, 0, 7, 5, 13, 127}
	for x := 0; x < 8; x++ {
		i := (x / 4) * 4
		if !bytes.Equal(got.Pix[x*4:x*4+4], want[i:i+4]) {
			t.Fatalf("wrong group at %d", x)
		}
	}
}

func TestCacheAfterMatch(t *testing.T) {
	var b bitWriter
	b.write(0, 1)
	b.write(1, 1)
	b.write(2, 4)
	b.write(0, 1)
	p := pixel{32, 64, 128, 0}
	key := (uint32(0x1e35a7bd) * p.argb()) >> 30
	var freq [greenAlphabet + 4]int
	freq[p.g], freq[259], freq[greenAlphabet+key] = 1, 1, 1
	codes := b.tree(freq[:])
	for _, v := range []int{int(p.r), int(p.b), int(p.a), 1} {
		b.simple(v, -1)
	}
	b.emit(codes[p.g])
	b.emit(codes[259]) // length 4 at distance 1
	b.emit(codes[greenAlphabet+key])
	got, err := testReader(b.stream()).decode(6, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if raster(got.Pix).at(i) != p {
			t.Fatalf("wrong color at %d", i)
		}
	}
}

func TestMalformedStreams(t *testing.T) {
	reject := func(b bitWriter) {
		t.Helper()
		if _, err := testReader(b.stream()).decode(3, 1); err == nil {
			t.Fatalf("invalid VP8L accepted: %x", b.stream())
		}
	}
	for _, n := range []int{0, 12, 15} {
		var b bitWriter
		b.write(2, 2)
		b.write(n, 4)
		reject(b)
	}
	var dup bitWriter
	for range 2 {
		dup.write(1, 1)
		dup.write(subtractGreen, 2)
	}
	reject(dup)
	var invalidMode bitWriter
	invalidMode.write(1, 1)
	invalidMode.write(0, 6)
	solidTrees(&invalidMode, 14, 0, 0, 255)
	reject(invalidMode)
	for _, initialCopy := range []bool{false, true} {
		var b bitWriter
		b.write(0, 3)
		var freq [greenAlphabet]int
		freq[42], freq[259] = 1, 1
		table := b.tree(freq[:])
		for range 4 {
			b.simple(0, -1)
		}
		if !initialCopy {
			b.emit(table[42])
		}
		b.emit(table[259]) // starts before raster or runs past its end
		reject(b)
	}
	var badDistance bitWriter
	badDistance.simple(40, -1)
	if _, err := testReader(badDistance.stream()).tree(distanceAlphabet); err == nil {
		t.Fatal("distance out of range")
	}
	var longRun bitWriter
	longRun.write(0, 5)
	longRun.write(0, 3)
	longRun.write(1, 3) // only code-length repeat 18
	longRun.write(0, 7)
	longRun.write(127, 7) // repeat 138 into a 40-symbol alphabet
	if _, err := testReader(longRun.stream()).tree(distanceAlphabet); err == nil {
		t.Fatal("oversized repeat")
	}
}

func FuzzVP8L(f *testing.F) {
	f.Add([]byte{0, 0, 0})
	var b bitWriter
	b.write(0, 3)
	solidTrees(&b, 17, 29, 201, 0)
	f.Add(b.stream())
	f.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 8192 {
			t.Skip()
		}
		// Fixed dimensions keep mutated seeds from requesting large rasters.
		got, err := testReader(p).decode(17, 11)
		if err == nil && len(got.Pix) != 17*11*4 {
			t.Fatal("incorrect raster size")
		}
	})
}
