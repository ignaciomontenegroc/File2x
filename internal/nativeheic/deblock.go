package nativeheic

// All prediction units here are intra, so every eligible CU boundary
// has boundary strength 2. Filter vertical edges before horizontal ones.
func (d *intra) deblock() {
	for pass := range 2 {
		for plane, pix := range [][]byte{d.dst.Y, d.dst.Cb, d.dst.Cr} {
			scale := 1
			if plane != 0 {
				scale = 2
			}
			stride := d.cw / scale
			across, along, width, height, prev := 1, stride, stride, d.ch/scale, 1
			if pass != 0 {
				across, along, width, height, prev = stride, 1, height, width, d.cw/8
			}
			for x := 8; x < width; x += 8 {
				for y := 0; y < height; y += 4 {
					pos := x*across + y*along
					idx := pos/stride*scale/8*(d.cw/8) + (pos%stride)*scale/8
					q, p := d.units[idx], d.units[idx-prev]
					if x*scale%(32>>q.depth) != 0 {
						continue
					}
					qp := (q.qp + p.qp + 1) >> 1
					if plane != 0 {
						qp = chromaScale(qp + d.chromaQP)
					}
					tc := tcTable[max(0, min(53, qp+2+d.tc))]
					if tc == 0 {
						continue
					}
					if plane == 0 {
						betaQP := max(0, min(51, qp+d.beta))
						if betaQP < 16 {
							continue
						}
						beta := betaQP - 10 + max(0, betaQP-28)
						lumaEdge(pix, pos, across, along, beta, tc)
					} else {
						for range 4 {
							p0, q0 := int(pix[pos-across]), int(pix[pos])
							delta := limit((4*(q0-p0)+int(pix[pos-2*across])-int(pix[pos+across])+4)>>3, tc)
							pix[pos-across], pix[pos] = clip(p0+delta), clip(q0-delta)
							pos += along
						}
					}
				}
			}
		}
	}
}

var tcTable = [54]int{18: 1, 1, 1, 1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 5, 5, 6, 6, 7, 8, 9, 10, 11, 13, 14, 16, 18, 20, 22, 24}

func limit(v, n int) int { return max(-n, min(n, v)) }

func lumaEdge(pix []byte, pos, step, along, beta, tc int) {
	at := func(i int) [8]int {
		var s [8]int
		for j := range s {
			s[j] = int(pix[i+(j-4)*step])
		}
		return s
	}
	dp, dq := 0, 0
	strong := true
	for _, i := range []int{pos, pos + 3*along} {
		s := at(i)
		a, b := abs(s[1]-2*s[2]+s[3]), abs(s[4]-2*s[5]+s[6])
		dp += a
		dq += b
		if 2*(a+b) >= beta>>2 || abs(s[0]-s[3])+abs(s[4]-s[7]) >= beta>>3 || abs(s[3]-s[4]) >= (5*tc+1)>>1 {
			strong = false
		}
	}
	if dp+dq >= beta {
		return
	}
	threshold := (beta + beta/2) >> 3
	for range 4 {
		s := at(pos)
		if strong {
			for _, dir := range []int{-1, 1} {
				k := 4
				if dir < 0 {
					k = 3
				}
				p0, p1, p2, p3, q0, q1 := s[k], s[k+dir], s[k+2*dir], s[k+3*dir], s[k-dir], s[k-2*dir]
				values := [3]int{(p2 + 2*p1 + 2*p0 + 2*q0 + q1 + 4) >> 3, (p2 + p1 + p0 + q0 + 2) >> 2, (2*p3 + 3*p2 + p1 + p0 + q0 + 4) >> 3}
				for j, v := range values {
					i := k + j*dir
					pix[pos+(i-4)*step] = byte(s[i] + limit(v-s[i], 2*tc))
				}
			}
		} else {
			delta := (9*(s[4]-s[3]) - 3*(s[5]-s[2]) + 8) >> 4
			if abs(delta) < 10*tc {
				delta = limit(delta, tc)
				pix[pos-step], pix[pos] = clip(s[3]+delta), clip(s[4]-delta)
				if dp < threshold {
					pix[pos-2*step] = clip(s[2] + limit((((s[1]+s[3]+1)>>1)-s[2]+delta)>>1, tc/2))
				}
				if dq < threshold {
					pix[pos+step] = clip(s[5] + limit((((s[6]+s[4]+1)>>1)-s[5]-delta)>>1, tc/2))
				}
			}
		}
		pos += along
	}
}
