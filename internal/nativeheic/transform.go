package nativeheic

import "math/bits"

// H.265 8.6.4, default intra scaling factors in raster order.
var weights = [64]int{
	16, 16, 16, 16, 17, 18, 21, 24,
	16, 16, 16, 16, 17, 19, 22, 25,
	16, 16, 17, 18, 20, 22, 25, 29,
	16, 16, 18, 21, 24, 27, 31, 36,
	17, 17, 20, 24, 30, 35, 41, 47,
	18, 19, 22, 27, 35, 44, 54, 65,
	21, 22, 25, 31, 41, 54, 70, 88,
	24, 25, 29, 36, 47, 65, 88, 115,
}

// The 4, 8 and 16 point DCTs use every eighth, fourth and second
// row of the 32 point matrix. Reflect the first quadrant to build it.
var cosine = func() (m [32][32]int) {
	values := [...]int{90, 90, 90, 90, 89, 88, 87, 85, 83, 82, 80, 78, 75, 73, 70, 67, 64, 61, 57, 54, 50, 46, 43, 38, 36, 31, 25, 22, 18, 13, 9, 4, 0}
	for k := range 32 {
		for x := range 32 {
			a := (2*x + 1) * k % 128
			if a > 64 {
				a = 128 - a
			}
			if k == 0 {
				m[k][x] = 64
			} else if a > 32 {
				m[k][x] = -values[64-a]
			} else {
				m[k][x] = values[a]
			}
		}
	}
	return
}()

var sine = [4][4]int{{29, 55, 74, 84}, {74, 74, 0, -74}, {84, -29, -74, 55}, {55, -84, 74, -29}}

func inverse(coeff []int, n, qp int, scaling, dst bool) {
	shift := bits.Len(uint(n)) + 2
	scale := [6]int64{40, 45, 51, 57, 64, 72}[qp%6] << (qp / 6)
	for i, v := range coeff {
		if v == 0 {
			continue
		}
		weight := 16
		if scaling && n >= 8 {
			weight = weights[(i/n*8/n)*8+i%n*8/n]
		}
		value := (int64(v*weight)*scale + (1 << (shift - 1))) >> shift
		coeff[i] = int(max(-32768, min(32767, value)))
	}
	// Inverse vertical then horizontal transform, transposing between passes.
	var tmp [1024]int
	for pass := range 2 {
		src, out := coeff, tmp[:]
		if pass == 1 {
			src, out = tmp[:], coeff
		}
		for col := range n {
			var sums [32]int
			for k := range n {
				v := src[k*n+col]
				if v == 0 {
					continue
				}
				if dst {
					for x, f := range sine[k] {
						sums[x] += v * f
					}
				} else {
					row := &cosine[k*32/n]
					for x := range n {
						sums[x] += v * row[x]
					}
				}
			}
			for x := range n {
				if pass == 0 {
					out[col*n+x] = max(-32768, min(32767, (sums[x]+64)>>7))
				} else {
					out[col*n+x] = (sums[x] + 2048) >> 12
				}
			}
		}
	}
}
