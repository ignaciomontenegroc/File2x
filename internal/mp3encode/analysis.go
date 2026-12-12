package mp3encode

import "math"

// First half of the ISO/IEC 11172-3 analysis window (C.1), in units of
// 2^-21. Mirroring reverses the sign except at multiples of 64.
var halfWindow = [...]int{
	0, -1, -1, -1, -1, -1, -1, -2,
	-2, -2, -2, -3, -3, -4, -4, -5,
	-5, -6, -7, -7, -8, -9, -10, -11,
	-13, -14, -16, -17, -19, -21, -24, -26,
	-29, -31, -35, -38, -41, -45, -49, -53,
	-58, -63, -68, -73, -79, -85, -91, -97,
	-104, -111, -117, -125, -132, -139, -147, -154,
	-161, -169, -176, -183, -190, -196, -202, -208,
	213, 218, 222, 225, 227, 228, 228, 227,
	224, 221, 215, 208, 200, 189, 177, 163,
	146, 127, 106, 83, 57, 29, -2, -36,
	-72, -111, -153, -197, -244, -294, -347, -401,
	-459, -519, -581, -645, -711, -779, -848, -919,
	-991, -1064, -1137, -1210, -1283, -1356, -1428, -1498,
	-1567, -1634, -1698, -1759, -1817, -1870, -1919, -1962,
	-2001, -2032, -2057, -2075, -2085, -2087, -2080, -2063,
	2037, 2000, 1952, 1893, 1822, 1739, 1644, 1535,
	1414, 1280, 1131, 970, 794, 605, 402, 185,
	-45, -288, -545, -814, -1095, -1388, -1692, -2006,
	-2330, -2663, -3004, -3351, -3705, -4063, -4425, -4788,
	-5153, -5517, -5879, -6237, -6589, -6935, -7271, -7597,
	-7910, -8209, -8491, -8755, -8998, -9219, -9416, -9585,
	-9727, -9838, -9916, -9959, -9966, -9935, -9863, -9750,
	-9592, -9389, -9139, -8840, -8492, -8092, -7640, -7134,
	6574, 5959, 5288, 4561, 3776, 2935, 2037, 1082,
	70, -998, -2122, -3300, -4533, -5818, -7154, -8540,
	-9975, -11455, -12980, -14548, -16155, -17799, -19478, -21189,
	-22929, -24694, -26482, -28289, -30112, -31947, -33791, -35640,
	-37489, -39336, -41176, -43006, -44821, -46617, -48390, -50137,
	-51853, -53534, -55178, -56778, -58333, -59838, -61289, -62684,
	-64019, -65290, -66494, -67629, -68692, -69679, -70590, -71420,
	-72169, -72835, -73415, -73908, -74313, -74630, -74856, -74992,
	75038,
}

var (
	window     [512]float64
	modulation [32][64]float64
	longBlock  [18][36]float64
	cs, ca     [8]float64
)

func init() {
	for i, v := range halfWindow {
		window[i] = float64(v) / (1 << 21)
		if i > 0 {
			window[512-i] = window[i]
			if i%64 != 0 {
				window[512-i] *= -1
			}
		}
	}
	for band := range modulation {
		for i := range modulation[band] {
			modulation[band][i] = math.Cos(math.Pi / 64 * float64((2*band+1)*(i-16)))
		}
	}
	// The decoder's unnormalized IMDCT needs a forward scale of 2/18.
	for k := range longBlock {
		for n := range longBlock[k] {
			w := math.Sin(math.Pi / 36 * (float64(n) + .5))
			longBlock[k][n] = w / 9 * math.Cos(math.Pi/72*float64((2*n+19)*(2*k+1)))
		}
	}
	// Alias reduction butterfly coefficients, table B.9.
	for i, v := range [...]float64{-.6, -.535, -.33, -.185, -.095, -.041, -.0142, -.0037} {
		cs[i] = 1 / math.Sqrt(1+v*v)
		ca[i] = cs[i] * v
	}
}

type analysis struct {
	history [512]float64
	subband [32][36]float64
}

// Feed the polyphase bank with the newest sample first. A granule provides
// 18 time slots, the other half of each MDCT comes from the previous call.
func (a *analysis) transform(pcm []float64, spectrum *[576]float64) {
	for slot := range 18 {
		copy(a.history[32:], a.history[:480])
		for i := range 32 {
			a.history[31-i] = pcm[slot*32+i]
		}
		var folded [64]float64
		for i, v := range a.history {
			folded[i%64] += v * window[i]
		}
		for band := range modulation {
			var sum float64
			for i, v := range folded {
				sum += v * modulation[band][i]
			}
			// Correct the spectral inversion of alternating subbands.
			if slot&band&1 != 0 {
				sum = -sum
			}
			a.subband[band][18+slot] = sum
		}
	}
	for band := range a.subband {
		h := &a.subband[band]
		for k := range longBlock {
			var sum float64
			for n, v := range h {
				sum += v * longBlock[k][n]
			}
			spectrum[band*18+k] = sum
		}
		copy(h[:18], h[18:])
	}
	// Apply the transpose of the decoder's alias reduction rotations.
	for edge := 18; edge < 576; edge += 18 {
		for i := range cs {
			l, r := edge-1-i, edge+i
			x, y := spectrum[l], spectrum[r]
			spectrum[l], spectrum[r] = cs[i]*x+ca[i]*y, cs[i]*y-ca[i]*x
		}
	}
}
