package nativeheic

import (
	"fmt"
	"image"
)

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
func clip(v int) byte { return byte(max(0, min(255, v))) }

// State for a Main Still Picture IDR tile with 32x32 CTUs and
// 8x8 minimum coding units. Each CU has one transform per prediction unit.
type intra struct {
	stream
	cabac
	models
	dst               *image.YCbCr
	modes             []byte // luma prediction mode + 1 per reconstructed 4x4 block
	units             []unit // per 8x8 minimum CU
	offsets           [][3]saoParams
	prevQP, currentQP int
	needDelta         bool
}

type unit struct{ depth, qp int }

func (s stream) decodeIntra(data []byte) (image.Image, error) {
	d := intra{stream: s, models: initialModels(s.qp), prevQP: s.qp, currentQP: s.qp}
	d.dst = image.NewYCbCr(image.Rect(0, 0, s.cw, s.ch), image.YCbCrSubsampleRatio420)
	d.modes = make([]byte, s.cw*s.ch/16)
	d.units = make([]unit, s.cw*s.ch/64)
	d.offsets = make([][3]saoParams, s.cw*s.ch/1024)
	d.buf = data
	d.restart()
	var saved models
	for y := 0; y < s.ch; y += 32 {
		if s.wpp && y != 0 {
			d.models = saved
			d.prevQP = s.qp
			d.restart()
		}
		for x := 0; x < s.cw; x += 32 {
			d.readOffsets(x, y)
			d.codingTree(x, y, 32, 0)
			if x == 32 {
				saved = d.models
			}
			last := x+32 == s.cw && y+32 == s.ch
			if d.bad || d.terminate() != last || d.bad {
				return nil, fmt.Errorf("CTU %d,%d bit %d: %w", x, y, d.pos, errInvalid)
			}
		}
		if s.wpp && y+32 < s.ch {
			if !d.terminate() || d.bad || d.pos/8 != s.rowEnds[y/32] {
				return nil, fmt.Errorf("row %d bit %d: %w", y, d.pos, errInvalid)
			}
		}
	}
	if d.pos != len(data)*8 {
		return nil, errInvalid
	}
	if !s.deblockOff {
		d.deblock()
	}
	d.applyOffsets()
	return d.dst.SubImage(image.Rect(0, 0, s.width, s.height)), nil
}

func (d *intra) codingTree(x, y, n, depth int) {
	if d.bad {
		return
	}
	stride := d.cw / 8
	pos := y/8*stride + x/8
	if n > 8 {
		ctx := 0
		if x > 0 && d.units[pos-1].depth > depth {
			ctx++
		}
		if y > 0 && d.units[pos-stride].depth > depth {
			ctx++
		}
		if d.bin(&d.split[ctx]) {
			for i := range 4 {
				d.codingTree(x+i%2*n/2, y+i/2*n/2, n/2, depth+1)
			}
			return
		}
	}
	// At minimum-CU granularity, each CU starts a quantization group.
	if d.qg != 0 {
		left, up := d.prevQP, d.prevQP
		if x%32 != 0 {
			left = d.units[pos-1].qp
		}
		if y%32 != 0 {
			up = d.units[pos-stride].qp
		}
		d.currentQP = (left + up + 1) / 2
		d.needDelta = true
	}
	sub := n == 8 && !d.bin(&d.part)
	count, size, lumaCtx := 1, n, 1
	if sub {
		count, size, lumaCtx = 4, 4, 0
	}
	var predicted [4]bool
	var modes [4]int
	for i := range count {
		predicted[i] = d.bin(&d.prev)
	}
	for i := range count {
		u, v := x+i%2*size, y+i/2*size
		modes[i] = d.lumaMode(u, v, predicted[i])
		// Earlier sub-partitions already participate in mode prediction.
		d.modes[v/4*(d.cw/4)+u/4] = byte(modes[i] + 1)
	}
	for i := range count {
		u, v := x+i%2*size, y+i/2*size
		d.modes[v/4*(d.cw/4)+u/4] = 0
	}
	chromaMode := modes[0]
	if d.bin(&d.chroma) {
		chromaMode = [4]int{0, 26, 10, 1}[d.bypass(2)]
		if chromaMode == modes[0] {
			chromaMode = 34
		}
	}
	cb, cr := d.bin(&d.cbf[0]), d.bin(&d.cbf[0])
	for i := range count {
		u, v := x+i%2*size, y+i/2*size
		coded := d.bin(&d.luma[lumaCtx])
		if d.needDelta && (coded || cb || cr) {
			d.readDelta()
		}
		d.block(u, v, size, modes[i], 0, coded)
		for j := range size / 4 {
			start := (v/4+j)*(d.cw/4) + u/4
			for k := range size / 4 {
				d.modes[start+k] = byte(modes[i] + 1)
			}
		}
	}
	d.block(x/2, y/2, n/2, chromaMode, 1, cb)
	d.block(x/2, y/2, n/2, chromaMode, 2, cr)
	for j := range n / 8 {
		for k := range n / 8 {
			d.units[pos+j*stride+k] = unit{depth, d.currentQP}
		}
	}
	d.prevQP = d.currentQP
}

func (d *intra) readDelta() {
	v := 0
	for v < 5 && d.bin(&d.delta[min(v, 1)]) {
		v++
	}
	if v == 5 {
		n := d.unary(5)
		v += (1 << n) - 1 + d.bypass(n)
	}
	if v != 0 && d.bypass(1) != 0 {
		v = -v
	}
	if v < -26 || v > 25 {
		d.bad = true
		return
	}
	d.currentQP = (d.currentQP + v + 52) % 52
	d.needDelta = false
}

func (d *intra) lumaMode(x, y int, predicted bool) int {
	a, b := 1, 1
	stride := d.cw / 4
	pos := y/4*stride + x/4
	if x != 0 {
		a = int(d.modes[pos-1]) - 1
	}
	if y%32 != 0 {
		b = int(d.modes[pos-stride]) - 1
	}
	candidates := [3]int{0, 1, 26}
	if a == b {
		if a > 1 {
			candidates = [3]int{a, 2 + (a+29)%32, 2 + (a-1)%32}
		}
	} else {
		candidates[0], candidates[1] = a, b
		if a != 0 && b != 0 {
			candidates[2] = 0
		} else if a+b != 1 {
			candidates[2] = 1
		}
	}
	if predicted {
		return candidates[d.unary(2)]
	}
	v := d.bypass(5)
	for i := range 3 {
		for j := i + 1; j < 3; j++ {
			if candidates[j] < candidates[i] {
				candidates[i], candidates[j] = candidates[j], candidates[i]
			}
		}
		if v >= candidates[i] {
			v++
		}
	}
	return v
}

func chromaScale(q int) int {
	if q < 30 {
		return max(q, 0)
	}
	if q > 43 {
		return min(q, 57) - 6
	}
	return [...]int{29, 30, 31, 32, 33, 33, 34, 34, 35, 35, 36, 36, 37, 37}[q-30]
}

func (d *intra) block(x, y, n, mode, plane int, coded bool) {
	if d.bad {
		return
	}
	var residual [1024]int
	qp := d.currentQP
	if plane > 0 {
		qp = chromaScale(qp + d.chromaQP)
	}
	if coded {
		d.residual(residual[:n*n], n, mode, plane > 0)
		if d.bad {
			return
		}
		inverse(residual[:n*n], n, qp, d.scaling, n == 4 && plane == 0)
	}
	d.predict(x, y, n, mode, plane, residual[:n*n])
}
