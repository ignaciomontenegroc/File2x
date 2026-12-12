package mp3decode

import "math"

// The hybrid filter overlaps adjacent blocks in each subband. The
// polyphase filter needs the 16 most recent matrix products per channel.
type synthesis struct {
	overlap [32][18]float64
	history [16][64]float64
	head    int
}

// Combine the fixed IMDCT and window products once (11172-3 §2.4.3.4).
var (
	longTransform      [4][36][18]float64
	shortTransform     [12][6]float64
	cosine             [64][32]float64
	aliasCos, aliasSin [8]float64
)

func init() {
	for i, c := range [...]float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037} {
		aliasCos[i] = 1 / math.Sqrt(1+c*c)
		aliasSin[i] = c * aliasCos[i]
	}
	for n := range shortTransform {
		window := math.Sin(math.Pi / 12 * (float64(n) + 0.5))
		for k := range shortTransform[n] {
			shortTransform[n][k] = window * math.Cos(math.Pi/12*float64(2*n+7)*(float64(k)+0.5))
		}
	}
	for n := range 36 {
		normal := math.Sin(math.Pi / 36 * (float64(n) + 0.5))
		start, stop := normal, normal
		switch {
		case n < 6:
			stop = 0
		case n < 12:
			stop = math.Sin(math.Pi / 12 * (float64(n) - 5.5))
		case n < 18:
			stop = 1
		case n < 24:
			start = 1
		case n < 30:
			start = math.Sin(math.Pi / 12 * (float64(n) - 17.5))
		default:
			start = 0
		}
		for k := range 18 {
			c := math.Cos(math.Pi / 36 * float64(2*n+19) * (float64(k) + 0.5))
			longTransform[0][n][k] = normal * c
			longTransform[1][n][k] = start * c
			longTransform[3][n][k] = stop * c
		}
	}
	for n := range cosine {
		for k := range cosine[n] {
			cosine[n][k] = math.Cos(math.Pi / 64 * float64((n+16)*(2*k+1)))
		}
	}
}

func (s *synthesis) render(g *granule, spectrum, pcm *[576]float64) {
	// Short windows need no alias reduction. A mixed block has just
	// one boundary between long-window subbands, at spectral line 18.
	longBands := 32
	if g.block == 2 {
		longBands = 0
		if g.mixed {
			longBands = 2
		}
	}
	for sb := 1; sb < longBands; sb++ {
		for j, c := range aliasCos {
			lo, hi := 18*sb-1-j, 18*sb+j
			a, b := spectrum[lo], spectrum[hi]
			spectrum[lo] = c*a - aliasSin[j]*b
			spectrum[hi] = c*b + aliasSin[j]*a
		}
	}
	var slots [18][32]float64
	for sb := range 32 {
		v := spectrum[sb*18 : sb*18+18]
		var time [36]float64
		if sb >= longBands {
			for w := range 3 {
				for n := range shortTransform {
					var sum float64
					for k, a := range shortTransform[n] {
						sum += a * v[3*k+w]
					}
					time[6+6*w+n] += sum
				}
			}
		} else {
			block := g.block
			if g.mixed {
				block = 0
			}
			transform := &longTransform[block]
			for n := range transform {
				var sum float64
				for k, a := range transform[n] {
					sum += a * v[k]
				}
				time[n] = sum
			}
		}
		for n := range 18 {
			x := s.overlap[sb][n] + time[n]
			s.overlap[sb][n] = time[n+18]
			if n&sb&1 != 0 {
				x = -x
			}
			slots[n][sb] = x
		}
	}
	for n := range slots {
		s.polyphase(&slots[n], pcm[32*n:32*n+32])
	}
}

func (s *synthesis) polyphase(x *[32]float64, pcm []float64) {
	s.head = (s.head + 15) & 15
	for n := range cosine {
		var sum float64
		for k, c := range cosine[n] {
			sum += c * x[k]
		}
		s.history[s.head][n] = sum
	}
	// Select alternating halves of consecutive 64-value blocks directly
	// from the ring. Combine the D window's 2^-16 and PCM's 2^15 scales.
	for i := range 32 {
		var sum float64
		for j := range 16 {
			sum += s.history[(s.head+j)&15][i+(j&1)*32] * synthesisWindow[32*j+i]
		}
		pcm[i] = sum * 0.5
	}
}
