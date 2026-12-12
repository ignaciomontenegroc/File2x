package nativewebp

import (
	"encoding/binary"
	"image"
	"image/color"
	"io"
	"math"
	"math/bits"
	"slices"
)

// Encode writes a lossless WebP still image. VP8L stores 8-bit straight
// channels. Use image.NRGBA to retain arbitrary RGB under zero alpha.
func Encode(w io.Writer, img image.Image) error {
	if img == nil {
		return errDimensions
	}
	rect := img.Bounds()
	width, height := rect.Dx(), rect.Dy()
	if width < 1 || height < 1 || width > maxSide || height > maxSide || width*height > maxEncodePixels {
		return errDimensions
	}
	pixels, alpha, solid := source(img, rect)
	b := bitWriter{data: make([]byte, 25, 256)}
	copy(b.data, "RIFF")
	copy(b.data[8:], "WEBPVP8L")
	b.data[20] = 0x2f
	fields := uint32((width - 1) | (height-1)<<14)
	if alpha {
		fields |= 1 << 28
	}
	binary.LittleEndian.PutUint32(b.data[21:], fields)
	if solid {
		p := pixels.at(0)
		b.write(0, 3) // no transforms, cache or entropy map
		for _, v := range []byte{p.g, p.r, p.b, p.a, 0} {
			b.simple(int(v), -1)
		}
	} else {
		b.filter(pixels, width)
		b.write(0, 3)
		b.compress(pixels, width)
	}
	if b.n > 0 {
		b.data = append(b.data, byte(b.window))
	}
	binary.LittleEndian.PutUint32(b.data[16:], uint32(len(b.data)-20))
	if len(b.data)%2 != 0 {
		b.data = append(b.data, 0)
	}
	binary.LittleEndian.PutUint32(b.data[4:], uint32(len(b.data)-8))
	n, err := w.Write(b.data)
	if err == nil && n != len(b.data) {
		return io.ErrShortWrite
	}
	return err
}

func source(img image.Image, r image.Rectangle) (raster, bool, bool) {
	s := make(raster, r.Dx()*r.Dy()*4)
	if n, ok := img.(*image.NRGBA); ok {
		stride := 4 * r.Dx()
		for y := 0; y < r.Dy(); y++ {
			copy(s[y*stride:(y+1)*stride], n.Pix[y*n.Stride:y*n.Stride+stride])
		}
	} else {
		i := 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				switch c := img.At(x, y).(type) {
				case color.NRGBA64:
					s.put(i, pixel{byte(c.R >> 8), byte(c.G >> 8), byte(c.B >> 8), byte(c.A >> 8)})
				default:
					v := color.NRGBAModel.Convert(c).(color.NRGBA)
					s.put(i, pixel{v.R, v.G, v.B, v.A})
				}
				i++
			}
		}
	}
	first := s.at(0)
	alpha, solid := false, true
	for i := 0; i < len(s)/4; i++ {
		p := s.at(i)
		alpha = alpha || p.a != 255
		solid = solid && p == first
	}
	return s, alpha, solid
}

// Sample a bounded number of pixels to estimate the per-channel cost of
// several predictors, each with and without subtract-green. A single mode
// needs only a constant-color side image regardless of the number of tiles.
func (b *bitWriter) filter(s raster, w int) {
	size := len(s) / 4
	if size < 64 {
		return
	}
	step := 1 + (size-1)/8192
	samples := (size + step - 1) / step
	best := math.Inf(1)
	var mode byte
	var green bool
	for _, candidate := range []byte{0, 1, 2, 7, 12} {
		var hist [2][4][256]int
		for i := 0; i < size; i += step {
			p := s.at(i)
			if candidate != 0 {
				p = p.sub(prediction(s, i, w, candidate))
			}
			for k := 0; k < 2; k++ {
				hist[k][0][p.r]++
				hist[k][1][p.g]++
				hist[k][2][p.b]++
				hist[k][3][p.a]++
				p.r -= p.g
				p.b -= p.g
			}
		}
		for k := range hist {
			cost := 0.0
			for _, channel := range hist[k] {
				for _, n := range channel {
					if n != 0 {
						cost += float64(n) * math.Log2(float64(samples)/float64(n))
					}
				}
			}
			if candidate != 0 {
				cost += 48 / float64(step)
			}
			if cost < best {
				best, mode, green = cost, candidate, k == 1
			}
		}
	}
	if mode != 0 {
		b.write(1, 1)
		b.write(predictor, 2)
		b.write(7, 3) // 512-pixel tiles
		b.write(0, 1) // no color cache in the predictor image
		for _, v := range []byte{mode, 0, 0, 255, 0} {
			b.simple(int(v), -1)
		}
	}
	if green {
		b.write(1, 1)
		b.write(subtractGreen, 2)
	}
	if mode != 0 || green {
		// Walking backwards preserves the unfiltered neighbors.
		for i := size - 1; i >= 0; i-- {
			p := s.at(i)
			if mode != 0 {
				p = p.sub(prediction(s, i, w, mode))
			}
			if green {
				p.r -= p.g
				p.b -= p.g
			}
			s.put(i, p)
		}
	}
}

func prefixCode(value int) (int, code) {
	v := value - 1
	if v < 4 {
		return v, code{}
	}
	n := uint(bits.Len(uint(v)) - 2)
	return 2*int(n) + (v >> n), code{v & (1<<n - 1), n}
}

// Visit each literal or match twice, first to count frequencies and then
// to write it. A fixed hash table replaces a potentially large token list.
func (b *bitWriter) compress(s raster, w int) {
	freq := [5][]int{make([]int, greenAlphabet), make([]int, 256), make([]int, 256), make([]int, 256), make([]int, distanceAlphabet)}
	var table [5][]code
	dataBits := 0
	last := make([]int32, 1<<min(16, bits.Len(uint(len(s)/4))))
	walk(s, w, last, func(channel, sym int, extra code) {
		freq[channel][sym]++
		dataBits += int(extra.n)
	})
	for i, hist := range freq {
		table[i] = b.tree(hist)
		for sym, n := range hist {
			dataBits += n * int(table[i][sym].n)
		}
	}
	b.data = slices.Grow(b.data, (dataBits+7)/8+2)
	clear(last)
	walk(s, w, last, func(channel, sym int, extra code) {
		b.emit(table[channel][sym])
		if extra.n != 0 {
			b.emit(extra)
		}
	})
}

func walk(s raster, w int, last []int32, visit func(int, int, code)) {
	size := len(s) / 4
	for i := 0; i < size; {
		best, dist := 0, 0
		if size-i >= 4 {
			hash := s.at(i).argb()*0x9e3779b1 ^ s.at(i+1).argb()*0x85ebca77 ^ s.at(i+2).argb()
			key := int(hash^(hash>>16)) & (len(last) - 1)
			prev := int(last[key]) - 1
			last[key] = int32(i + 1)
			limit := min(4096, size-i)
			for _, back := range [...]int{1, w, i - prev} {
				if back > i || back > (1<<20)-len(nearby) || best == limit {
					continue
				}
				k := 0
				for k < limit && s.at(i+k) == s.at(i+k-back) {
					k++
				}
				if k > best {
					best, dist = k, back
				}
			}
		}
		if best >= 4 {
			sym, extra := prefixCode(best)
			visit(0, 256+sym, extra)
			d := dist + len(nearby)
			switch dist {
			case w:
				d = 1
			case 1:
				d = 2
			}
			sym, extra = prefixCode(d)
			visit(4, sym, extra)
			i += best
		} else {
			p := s.at(i)
			visit(0, int(p.g), code{})
			visit(1, int(p.r), code{})
			visit(2, int(p.b), code{})
			visit(3, int(p.a), code{})
			i++
		}
	}
}
