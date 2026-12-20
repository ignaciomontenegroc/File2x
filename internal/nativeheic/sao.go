package nativeheic

import "bytes"

// Sample adaptive offset (H.265 8.7.3). The two chroma planes share
// the offset type and edge direction, but not their offset values.
type saoParams struct {
	kind, dir, band int
	offsets         [4]int
}

func (d *intra) readOffsets(x, y int) {
	if !d.saoY && !d.saoC {
		return
	}
	stride := d.cw / 32
	i := y/32*stride + x/32
	if x > 0 && d.bin(&d.merge) {
		d.offsets[i] = d.offsets[i-1]
		return
	}
	if y > 0 && d.bin(&d.merge) {
		d.offsets[i] = d.offsets[i-stride]
		return
	}
	for plane := range 3 {
		if plane == 0 && !d.saoY || plane != 0 && !d.saoC {
			continue
		}
		p := &d.offsets[i][plane]
		if plane == 2 {
			p.kind, p.dir = d.offsets[i][1].kind, d.offsets[i][1].dir
		} else if d.bin(&d.saoType) {
			p.kind = 1 + d.bypass(1)
		}
		if p.kind == 0 {
			continue
		}
		for k := range 4 {
			p.offsets[k] = d.unary(7)
		}
		if p.kind == 1 {
			for k, v := range p.offsets {
				if v > 0 && d.bypass(1) != 0 {
					p.offsets[k] = -v
				}
			}
			p.band = d.bypass(5)
		} else {
			p.offsets[2] *= -1
			p.offsets[3] *= -1
			if plane != 2 {
				p.dir = d.bypass(2)
			}
		}
	}
}

func (d *intra) applyOffsets() {
	for plane, dst := range [][]byte{d.dst.Y, d.dst.Cb, d.dst.Cr} {
		if plane == 0 && !d.saoY || plane != 0 && !d.saoC {
			continue
		}
		src := bytes.Clone(dst)
		n, w, h := 32, d.cw, d.ch
		if plane > 0 {
			n, w, h = 16, w/2, h/2
		}
		for i, ctu := range d.offsets {
			p := ctu[plane]
			if p.kind == 0 {
				continue
			}
			x0, y0 := i%(w/n)*n, i/(w/n)*n
			dx, dy := [4]int{1, 0, 1, 1}[p.dir], [4]int{0, 1, 1, -1}[p.dir]
			step := dx + w*dy
			for y := y0; y < y0+n; y++ {
				for x := x0; x < x0+n; x++ {
					j := y*w + x
					v := int(src[j])
					k := ((v >> 3) - p.band) & 31
					if p.kind == 2 {
						if x < dx || x+dx >= w || y < abs(dy) || y+abs(dy) >= h {
							continue
						}
						sign := func(a int) int { return max(-1, min(1, a)) }
						edge := sign(v-int(src[j-step])) + sign(v-int(src[j+step]))
						if edge == 0 {
							continue
						}
						k = edge + 2
						if edge > 0 {
							k = edge + 1
						}
					}
					if k < 4 {
						dst[j] = clip(v + p.offsets[k])
					}
				}
			}
		}
	}
}
