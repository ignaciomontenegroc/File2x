package nativeheic

// Collect the available border from bottom left through the corner to
// top right. Unavailable samples repeat the closest previous sample.
func (d *intra) border(src []byte, stride, x, y, n, scale int) (ref [129]int) {
	first := -1
	for i := 0; i <= 4*n; i++ {
		u, v := x-1+max(0, i-2*n), y-1+max(0, 2*n-i)
		if u >= 0 && u < stride && v >= 0 && v < d.ch/scale && d.modes[v*scale/4*(d.cw/4)+u*scale/4] != 0 {
			ref[i] = int(src[v*stride+u])
			if first < 0 {
				first = i
			}
		} else if first >= 0 {
			ref[i] = ref[i-1]
		}
	}
	if first < 0 {
		ref[4*n] = 128
		first = 4 * n
	}
	for i := range first {
		ref[i] = ref[first]
	}
	return
}

func smoothBorder(p *[129]int, n int, strong bool) {
	mid := 2 * n
	if n == 32 && strong && abs(p[0]+p[mid]-2*p[n]) < 8 && abs(p[mid]+p[4*n]-2*p[3*n]) < 8 {
		for i := 1; i < mid; i++ {
			p[i] = ((mid-i)*p[0] + i*p[mid] + 32) >> 6
			p[mid+i] = ((mid-i)*p[mid] + i*p[4*n] + 32) >> 6
		}
		return
	}
	prev := p[0]
	for i := 1; i < 4*n; i++ {
		p[i], prev = (prev+2*p[i]+p[i+1]+2)>>2, p[i]
	}
}

func (d *intra) predict(x, y, n, mode, plane int, residual []int) {
	src, stride, scale := d.dst.Y, d.cw, 1
	if plane != 0 {
		src, stride, scale = d.dst.Cb, d.cw/2, 2
		if plane == 2 {
			src = d.dst.Cr
		}
	}
	p := d.border(src, stride, x, y, n, scale)
	dist := min(abs(mode-10), abs(mode-26))
	if plane == 0 && mode != 1 && (n == 8 && dist > 7 || n == 16 && dist > 1 || n == 32 && dist > 0) {
		smoothBorder(&p, n, d.smooth)
	}
	var top, left [65]int
	for i := 0; i <= 2*n; i++ {
		top[i], left[i] = p[2*n+i], p[2*n-i]
	}
	dc := n
	if mode == 1 {
		for i := 1; i <= n; i++ {
			dc += top[i] + left[i]
		}
		dc /= 2 * n
	}
	main, side := &top, &left
	dir := mode - 26
	if mode < 18 {
		main, side = &left, &top
		dir = 10 - mode
	}
	angle, inv := 0, 0
	if mode >= 2 {
		angle = [9]int{0, 2, 5, 9, 13, 17, 21, 26, 32}[abs(dir)]
		if dir < 0 {
			angle = -angle
			inv = [9]int{0, 4096, 1638, 910, 630, 482, 390, 315, 256}[-dir]
		}
	}
	filter := plane == 0 && n < 32
	for j := range n {
		for i := range n {
			var v int
			switch mode {
			case 0:
				v = ((n-1-i)*left[j+1] + (i+1)*top[n+1] + (n-1-j)*top[i+1] + (j+1)*left[n+1] + n) / (2 * n)
			case 1:
				v = dc
				if filter {
					if i+j == 0 {
						v = (left[1] + 2*dc + top[1] + 2) >> 2
					} else if i == 0 {
						v = (left[j+1] + 3*dc + 2) >> 2
					} else if j == 0 {
						v = (top[i+1] + 3*dc + 2) >> 2
					}
				}
			default:
				a, b := i, j
				if mode < 18 {
					a, b = j, i
				}
				delta := (b + 1) * angle
				k, f := a+1+(delta>>5), delta&31
				get := func(t int) int {
					if t < 0 {
						return side[(-t*inv+128)>>8]
					}
					return main[t]
				}
				v = get(k)
				if f != 0 {
					v = ((32-f)*v + f*get(k+1) + 16) >> 5
				}
				if angle == 0 && a == 0 && filter {
					v = int(clip(v + ((side[b+1] - side[0]) >> 1)))
				}
			}
			src[(y+j)*stride+x+i] = clip(v + residual[j*n+i])
		}
	}
}
