package vp8encode

import "math/bits"

// A VP8 partition encodes binary decisions by successive subdivision of an
// interval. Keep its width normalized to [128,255] and buffer the low endpoint
// with eight bits of precision plus up to seven bits awaiting emission.
type partition struct {
	data       []byte
	low, width uint32
	pending    int
}

func (p *partition) bit(probZero uint8, one bool) {
	split := 1 + ((p.width - 1) * uint32(probZero) >> 8)
	if one {
		p.low += split
		p.width -= split
	} else {
		p.width = split
	}

	shift := bits.LeadingZeros8(uint8(p.width))
	p.width <<= shift
	p.low <<= shift
	p.pending += shift
	if p.pending >= 8 {
		p.emit(p.low >> p.pending)
		p.low &= 1<<p.pending - 1
		p.pending -= 8
	}
}

// A carry can cross the byte boundary even after a byte was emitted. The
// interval stays below one, so the carry always stops within this partition.
func (p *partition) emit(v uint32) {
	if v > 255 {
		for i := len(p.data) - 1; i >= 0; i-- {
			p.data[i]++
			if p.data[i] != 0 {
				break
			}
		}
	}
	p.data = append(p.data, byte(v))
}

func (p *partition) finish() []byte {
	p.emit(p.low >> p.pending)
	return append(p.data, byte(p.low<<(8-p.pending)), 0)
}

func (p *partition) literal(v, count int) {
	for i := count - 1; i >= 0; i-- {
		p.bit(128, v&(1<<i) != 0)
	}
}

func (p *partition) header(q int) {
	p.literal(0, 3)  // YUV, normal clamping, no segmentation
	p.literal(0, 11) // no loop filter or filter deltas
	p.literal(0, 2)  // one coefficient partition
	p.literal(q, 7)
	p.literal(0, 6) // five absent quantizer deltas, no entropy refresh
	for _, prob := range updateProb {
		p.bit(prob, false)
	}
	p.bit(128, false) // no per-macroblock skip flags
}

// RFC 6386 section 11. The root of the luma tree selects whole-block
// prediction. The chroma mode is shared between the two chroma planes.
func (p *partition) predictionModes(y, uv int) {
	p.bit(145, true)
	p.bit(156, y >= horizontal)
	if y >= horizontal {
		p.bit(128, y == trueMotion)
	} else {
		p.bit(163, y == vertical)
	}
	p.bit(142, uv != dc)
	if uv != dc {
		p.bit(114, uv != vertical)
		if uv != vertical {
			p.bit(183, uv == trueMotion)
		}
	}
}

const (
	yAC = iota
	yDC
	chroma
)

var zigzag = [16]int{0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15}
var band = [16]int{0, 1, 2, 3, 6, 4, 5, 6, 6, 6, 6, 6, 6, 6, 6, 7}

// For the first token the context counts nonempty neighbors. Subsequent
// tokens use the previous magnitude, capped at two. A zero token implies
// a later nonzero token, so it removes the next end-of-block decision.
func (p *partition) coefficients(b *block, kind int, top, left *int) {
	start := 0
	if kind == yAC {
		start = 1 // luma DC values are coded separately in the Y2 block
	}
	end := 16
	for end > start && b[zigzag[end-1]] == 0 {
		end--
	}

	ctx := *top + *left
	*top, *left = 0, 0
	if end > start {
		*top, *left = 1, 1
	}
	for i := start; i < end; i++ {
		prob := &coeffProb[kind][band[i]][ctx]
		if i == start || ctx != 0 {
			p.bit(prob[0], true)
		}
		v := b[zigzag[i]]
		p.bit(prob[1], v != 0)
		if v == 0 {
			ctx = 0
			continue
		}
		mag := max(v, -v)
		p.bit(prob[2], mag != 1)
		if mag > 1 {
			p.magnitude(prob, mag)
		}
		p.bit(128, v < 0)
		ctx = min(2, mag)
	}
	if end < 16 {
		p.bit(coeffProb[kind][band[end]][ctx][0], false)
	}
}

var categoryBase = [...]int{5, 7, 11, 19, 35, 67}
var categoryProb = [...][]uint8{
	{159},
	{165, 145},
	{173, 148, 140},
	{176, 155, 140, 135},
	{180, 157, 141, 134, 130},
	{254, 254, 243, 230, 196, 177, 153, 140, 133, 130, 129},
}

func (p *partition) magnitude(prob *[11]uint8, mag int) {
	p.bit(prob[3], mag >= 5)
	if mag < 5 {
		p.bit(prob[4], mag != 2)
		if mag != 2 {
			p.bit(prob[5], mag == 4)
		}
		return
	}
	// The first five categories double in size. The last one has 11
	// additional bits and covers all remaining legal magnitudes.
	cat := min(5, bits.Len(uint(mag-3))-2)
	p.bit(prob[6], cat >= 2)
	if cat < 2 {
		p.bit(prob[7], cat == 1)
	} else {
		p.bit(prob[8], cat >= 4)
		p.bit(prob[9+cat/4], cat&1 != 0)
	}
	extra := mag - categoryBase[cat]
	probs := categoryProb[cat]
	for i, pr := range probs {
		p.bit(pr, (extra>>(len(probs)-1-i))&1 != 0)
	}
}
