package mp3decode

import (
	"errors"
	"math"
)

// The largest escape value is 15 + (2^13 - 1).
var powers [8207]float64
var preemphasis = [22]int{11: 1, 1, 1, 1, 2, 2, 3, 3, 3, 2}

func init() {
	for i := range powers {
		powers[i] = math.Pow(float64(i), 4.0/3)
	}
}

type factors struct {
	long  [22]int
	short [13][3]int
}

func (g *granule) scales(b *bits, reuse int, f *factors) error {
	low := [16]int{0, 0, 0, 0, 3, 1, 1, 1, 2, 2, 2, 3, 3, 3, 4, 4}[g.compress]
	high := [16]int{0, 1, 2, 3, 0, 1, 2, 3, 1, 2, 3, 1, 2, 3, 2, 3}[g.compress]
	if g.block == 2 {
		start := 0
		if g.mixed {
			for i := range 8 {
				f.long[i] = b.read(low)
			}
			start = 3
		}
		for i := start; i < 12; i++ {
			n := low
			if i >= 6 {
				n = high
			}
			for w := range 3 {
				f.short[i][w] = b.read(n)
			}
		}
	} else {
		first := 0
		for group, end := range [...]int{6, 11, 16, 21} {
			n := low
			if group >= 2 {
				n = high
			}
			if reuse&(8>>group) == 0 {
				for i := first; i < end; i++ {
					f.long[i] = b.read(n)
				}
			}
			first = end
		}
	}
	if b.failed {
		return errors.New("truncated MP3 scalefactors")
	}
	return nil
}

func requantize(v int, gain float64) float64 {
	if v < 0 {
		return -gain * powers[-v]
	}
	return gain * powers[v]
}

// Requantize in transmission order, writing short-window coefficients
// directly into the interleaved order required by the hybrid filter.
func (g *granule) spectrum(bands *bands, f *factors, q *[576]int, out *[576]float64) {
	longCount, firstShort := 22, 13
	if g.block == 2 {
		longCount, firstShort = 0, 0
		if g.mixed {
			longCount, firstShort = 8, 3
		}
	}
	index := 0
	for i := range longCount {
		scale := f.long[i]
		if g.pre {
			scale += preemphasis[i]
		}
		gain := math.Exp2(float64(g.gain-210-(scale<<g.scaleShift)) / 4)
		for ; index < bands.long[i+1]; index++ {
			out[index] = requantize(q[index], gain)
		}
	}
	for i := firstShort; i < 13; i++ {
		for w := range 3 {
			gain := math.Exp2(float64(g.gain-210-8*g.subgain[w]-(f.short[i][w]<<g.scaleShift)) / 4)
			for j := bands.short[i]; j < bands.short[i+1]; j++ {
				out[3*j+w] = requantize(q[index], gain)
				index++
			}
		}
	}
}

func (d *decoder) frame(h header, side *sideInfo, payload []byte) error {
	if side.back > d.available {
		return errors.New("MP3 bit reservoir underflow")
	}
	// main_data_begin counts backward from this payload, excluding frame
	// headers and side information. Retain only bytes still available.
	start := d.available - side.back
	end := d.available + len(payload)
	copy(d.main[d.available:end], payload)
	data := d.main[start:end]
	pos := 0
	var scale [2]factors
	for gr := range 2 {
		var spectral [2][576]float64
		for ch := range h.channels {
			g := &side.data[gr][ch]
			b := bits{data: data, pos: pos, end: pos + g.length}
			if b.end > 8*len(data) {
				return errors.New("truncated MP3 main data")
			}
			reuse := 0
			if gr == 1 {
				reuse = side.reuse[ch]
			}
			if err := g.scales(&b, reuse, &scale[ch]); err != nil {
				return err
			}
			var values [576]int
			if err := g.unpack(&b, &values); err != nil {
				return err
			}
			pos = b.end
			if d.out != nil {
				g.spectrum(h.bands, &scale[ch], &values, &spectral[ch])
			}
		}
		if d.out == nil {
			continue
		}
		if h.ms {
			for i, m := range spectral[0] {
				s := spectral[1][i]
				spectral[0][i] = (m + s) / math.Sqrt2
				spectral[1][i] = (m - s) / math.Sqrt2
			}
		}
		var pcm [2][576]float64
		for ch := range h.channels {
			d.filter[ch].render(&side.data[gr][ch], &spectral[ch], &pcm[ch])
		}
		if err := d.writePCM(&pcm, h.channels); err != nil {
			return err
		}
	}
	d.available = min(511, len(data)-(pos+7)/8)
	copy(d.main[:d.available], d.main[end-d.available:end])
	return nil
}
