package mp3encode

import (
	"math"
	"math/bits"
)

// Long-block scalefactor band boundaries from ISO/IEC 11172-3 table B.8,
// in the same order as the frame header's sampling_frequency field.
var boundaries = [3][23]int{
	{0, 4, 8, 12, 16, 20, 24, 30, 36, 44, 52, 62, 74, 90, 110, 134, 162, 196, 238, 288, 342, 418, 576},
	{0, 4, 8, 12, 16, 20, 24, 30, 36, 42, 50, 60, 72, 88, 106, 128, 156, 190, 230, 276, 330, 384, 576},
	{0, 4, 8, 12, 16, 20, 24, 30, 36, 44, 54, 66, 82, 102, 126, 156, 194, 240, 296, 364, 448, 550, 576},
}

var linbits = [...]int{1, 2, 3, 4, 6, 8, 10, 13, 4, 5, 6, 7, 8, 9, 11, 13}

type granule struct {
	gain, length, pairs int
	scale               [21]int
	table               [3]int
	q                   [576]int
}

type quantizer struct {
	bands     *[23]int
	magnitude [576]float64
	minGain   [22]int
	tilt      int
}

var multiplier [256]float64

func init() {
	// Invert the Layer III requantizer, including the 3/4 power.
	for g := range multiplier {
		multiplier[g] = math.Exp2(float64(210-g) * 3 / 16)
	}
}

const (
	// Each of the first two Huffman regions covers eight bands.
	regionBands = 8
	scaleBits   = 21 * 3 // scalefac_compress 13, slen1 = slen2 = 3
)

// A transform peak can set a lower bound on the step size long before
// we exhaust the bit budget. Find this bound per band so quiet harmonics
// can still use finer steps than the peak.
func (z *quantizer) analyze(spectrum *[576]float64) int {
	lower := 0
	var total, high float64
	for b := range z.minGain {
		var peak float64
		for i := z.bands[b]; i < z.bands[b+1]; i++ {
			x := math.Abs(spectrum[i])
			total += x * x
			if b == 21 {
				high += x * x
			}
			z.magnitude[i] = math.Sqrt(x * math.Sqrt(x))
			peak = max(peak, z.magnitude[i])
		}
		if peak > 0 {
			// 15 plus the largest 13-bit escape extension.
			z.minGain[b] = max(0, 210+int(math.Ceil(math.Log2(peak/8206)*16/3)))
			lower = max(lower, z.minGain[b])
		}
	}
	// The last band has no scalefactor. Only raise the relative precision
	// of lower bands if the energy per line falls towards Nyquist.
	if total > 0 {
		ratio := total / max(high, total*1e-12) * float64(576-z.bands[21]) / 576
		z.tilt = min(6, max(0, int(math.Round(.4*math.Log2(ratio)))))
	}
	return lower
}

// Fit a whole channel/granule, measuring the actual code lengths. At 255
// even a full-scale input rounds to zero, so the upper bound always fits.
func quantize(spectrum *[576]float64, index, budget int) granule {
	z := quantizer{bands: &boundaries[index]}
	lo, hi := z.analyze(spectrum), 255
	var g granule
	for lo < hi {
		mid := (lo + hi) / 2
		z.trial(&g, mid)
		if g.length > budget {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	z.trial(&g, lo)
	return g
}

func (z *quantizer) trial(g *granule, gain int) {
	g.gain = gain
	end := 0
	for b := range z.minGain {
		step := gain
		if b < len(g.scale) {
			precision := z.tilt
			if b < 12 && z.tilt > 0 {
				precision++
			}
			g.scale[b] = min(precision, (gain-z.minGain[b])/2)
			step -= 2 * g.scale[b]
		}
		factor := multiplier[step]
		for i := z.bands[b]; i < z.bands[b+1]; i++ {
			// The first threshold is near (1/2)^(3/4), the midpoint
			// between reconstructed zero and one in the linear domain.
			q := int(z.magnitude[i]*factor + .4054)
			g.q[i] = q
			if q != 0 {
				end = i + 1
			}
		}
	}
	g.pairs = (end + 1) / 2
	g.length = scaleBits
	for r := range g.table {
		a, b := g.region(r, z.bands)
		table, cost := chooseTable(g.q[a:b])
		g.table[r] = table
		g.length += cost
	}
}

func (g *granule) region(r int, bands *[23]int) (int, int) {
	end := 2 * g.pairs
	return min(end, bands[r*regionBands]), min(end, bands[min(22, (r+1)*regionBands)])
}

func codeword(table, x, y int) uint32 {
	switch table {
	case 1:
		return book1[2*x+y]
	case 5:
		return book5[4*x+y]
	case 6:
		return book6[4*x+y]
	}
	idx := min(15, x)*16 + min(15, y)
	if table < 24 {
		return book16[idx]
	}
	return book24[idx]
}

func chooseTable(q []int) (int, int) {
	peak, signs, escapes := 0, 0, 0
	for _, v := range q {
		peak = max(peak, v)
		if v != 0 {
			signs++
		}
		if v >= 15 {
			escapes++
		}
	}
	if peak == 0 {
		return 0, 0
	}
	// In either escape family use the shortest sufficient extension.
	a, b := 16, 24
	for peak-15 >= 1<<linbits[a-16] {
		a++
	}
	for peak-15 >= 1<<linbits[b-16] {
		b++
	}
	best, cost := 0, math.MaxInt
	for _, table := range [...]int{1, 5, 6, a, b} {
		if (table == 1 && peak > 1) || (table < 16 && peak > 3) {
			continue
		}
		n := signs
		if table >= 16 {
			n += escapes * linbits[table-16]
		}
		for i := 0; i < len(q); i += 2 {
			n += bits.Len32(codeword(table, q[i], q[i+1])) - 1
		}
		if n < cost {
			best, cost = table, n
		}
	}
	return best, cost
}
