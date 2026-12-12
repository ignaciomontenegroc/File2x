package nativewebp

import (
	"errors"
	"image"
)

// VP8L section 5.2.2 assigns the first 120 distances to (left, above)
// coordinates. Negative horizontal offsets address pixels to the right.
var nearby = [120]struct{ left, above int8 }{
	{0, 1}, {1, 0}, {1, 1}, {-1, 1}, {0, 2}, {2, 0}, {1, 2}, {-1, 2},
	{2, 1}, {-2, 1}, {2, 2}, {-2, 2}, {0, 3}, {3, 0}, {1, 3}, {-1, 3},
	{3, 1}, {-3, 1}, {2, 3}, {-2, 3}, {3, 2}, {-3, 2}, {0, 4}, {4, 0},
	{1, 4}, {-1, 4}, {4, 1}, {-4, 1}, {3, 3}, {-3, 3}, {2, 4}, {-2, 4},
	{4, 2}, {-4, 2}, {0, 5}, {3, 4}, {-3, 4}, {4, 3}, {-4, 3}, {5, 0},
	{1, 5}, {-1, 5}, {5, 1}, {-5, 1}, {2, 5}, {-2, 5}, {5, 2}, {-5, 2},
	{4, 4}, {-4, 4}, {3, 5}, {-3, 5}, {5, 3}, {-5, 3}, {0, 6}, {6, 0},
	{1, 6}, {-1, 6}, {6, 1}, {-6, 1}, {2, 6}, {-2, 6}, {6, 2}, {-6, 2},
	{4, 5}, {-4, 5}, {5, 4}, {-5, 4}, {3, 6}, {-3, 6}, {6, 3}, {-6, 3},
	{0, 7}, {7, 0}, {1, 7}, {-1, 7}, {5, 5}, {-5, 5}, {7, 1}, {-7, 1},
	{4, 6}, {-4, 6}, {6, 4}, {-6, 4}, {2, 7}, {-2, 7}, {7, 2}, {-7, 2},
	{3, 7}, {-3, 7}, {7, 3}, {-7, 3}, {5, 6}, {-5, 6}, {6, 5}, {-6, 5},
	{8, 0}, {4, 7}, {-4, 7}, {7, 4}, {-7, 4}, {8, 1}, {8, 2}, {6, 6},
	{-6, 6}, {8, 3}, {5, 7}, {-5, 7}, {7, 5}, {-7, 5}, {8, 4}, {6, 7},
	{-6, 7}, {7, 6}, {-7, 6}, {8, 5}, {7, 7}, {-7, 7}, {8, 6}, {8, 7},
}

func (b *bitReader) prefix(sym int) int {
	if sym < 4 {
		return sym + 1
	}
	n := uint(sym/2 - 1)
	return (2+sym%2)<<n + b.read(n) + 1
}

func distance(code, w int) int {
	if code > len(nearby) {
		return code - len(nearby)
	}
	d := nearby[code-1]
	return max(1, int(d.above)*w+int(d.left))
}

type group [5]huffman

func (b *bitReader) decode(w, h int) (*image.NRGBA, error) {
	width := w
	var transforms []transform
	var seen [4]bool
	for b.read(1) != 0 {
		kind := b.read(2)
		if seen[kind] {
			return nil, errInvalid
		}
		seen[kind] = true
		t, err := b.transform(kind, width, h)
		if err != nil {
			return nil, err
		}
		transforms = append(transforms, t)
		if kind == indexing {
			width = blocks(width, t.shift)
		}
	}
	p, err := b.raster(width, h, w)
	if err != nil {
		return nil, err
	}
	for i := len(transforms) - 1; i >= 0; i-- {
		transforms[i].inverse(p, h)
	}
	return &image.NRGBA{Pix: p, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}, nil
}

// outputWidth is zero for auxiliary rasters. They may use a color cache
// but cannot contain further transforms or entropy maps, bounding recursion.
func (b *bitReader) raster(w, h, outputWidth int) (raster, error) {
	cacheBits, cacheSize := 0, 0
	if b.read(1) != 0 {
		cacheBits = b.read(4)
		if cacheBits == 0 || cacheBits > 11 {
			return nil, errInvalid
		}
		cacheSize = 1 << cacheBits
	}
	var entropy raster
	var shift uint
	var columns int
	count := 1
	if outputWidth != 0 && b.read(1) != 0 {
		shift = uint(2 + b.read(3))
		columns = blocks(w, shift)
		var err error
		entropy, err = b.raster(columns, blocks(h, shift), 0)
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(entropy)/4; i++ {
			count = max(count, groupIndex(entropy.at(i))+1)
		}
		if count > maxGroups {
			return nil, errors.New("webp: too many prefix code groups")
		}
	}
	groups := make([]group, count)
	for i := range groups {
		for j, size := range [...]int{greenAlphabet + cacheSize, 256, 256, 256, distanceAlphabet} {
			t, err := b.tree(size)
			if err != nil {
				return nil, err
			}
			groups[i][j] = t
		}
	}

	cache := make([]pixel, cacheSize)
	out := make(raster, 4*max(w, outputWidth)*h)
	for i := 0; i < w*h; {
		g := &groups[0]
		if entropy != nil {
			block := ((i/w)>>shift)*columns + ((i % w) >> shift)
			g = &groups[groupIndex(entropy.at(block))]
		}
		start := i
		s := g[0].symbol(b)
		switch {
		case s < 256:
			r := g[1].symbol(b)
			blue := g[2].symbol(b)
			a := g[3].symbol(b)
			out.put(i, pixel{byte(r), byte(s), byte(blue), byte(a)})
			i++
		case s < greenAlphabet:
			length := b.prefix(s - 256)
			back := distance(b.prefix(g[4].symbol(b)), w)
			if back > i || length > w*h-i {
				return nil, errInvalid
			}
			// Matches can overlap, including runs with distance one.
			for end := i + length; i < end; i++ {
				out.put(i, out.at(i-back))
			}
		default:
			out.put(i, cache[s-greenAlphabet])
			i++
		}
		if b.err != nil {
			return nil, b.err
		}
		if cacheSize != 0 {
			for j := start; j < i; j++ {
				p := out.at(j)
				key := (uint32(0x1e35a7bd) * p.argb()) >> (32 - cacheBits)
				cache[key] = p
			}
		}
	}
	return out, nil
}

func groupIndex(p pixel) int {
	return int(p.r)<<8 | int(p.g)
}
