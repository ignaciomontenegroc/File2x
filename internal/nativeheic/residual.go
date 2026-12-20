package nativeheic

import "math/bits"

// H.265 sections 7.3.8 and 9.3. Each wavefront row inherits the
// probability states after the second CTU of the preceding row.
type models struct {
	merge, saoType, part, prev, chroma context
	split                              [3]context
	delta                              [2]context
	luma                               [2]context
	cbf                                [2]context
	lastX, lastY                       [18]context
	group                              [4]context
	sig                                [42]context
	greater1                           [24]context
	greater2                           [6]context
}

func initialModels(qp int) models {
	var m models
	init := func(dst []context, values ...int) {
		for i, v := range values {
			dst[i] = initContext(v, qp)
		}
	}
	m.merge = initContext(153, qp)
	m.saoType = initContext(200, qp)
	m.prev = initContext(184, qp)
	m.part = initContext(184, qp)
	m.chroma = initContext(63, qp)
	init(m.split[:], 139, 141, 157)
	init(m.delta[:], 154, 154)
	init(m.luma[:], 111, 141)
	init(m.cbf[:], 94, 138)
	init(m.lastX[:], 110, 110, 124, 125, 140, 153, 125, 127, 140, 109, 111, 143, 127, 111, 79, 108, 123, 63)
	m.lastY = m.lastX
	init(m.group[:], 91, 171, 134, 141)
	init(m.sig[:], 111, 111, 125, 110, 110, 94, 124, 108, 124, 107, 125, 141, 179, 153, 125, 107,
		125, 141, 179, 153, 125, 107, 125, 141, 179, 153, 125, 140, 139, 182, 182, 152, 136, 152, 136, 153, 136, 139, 111, 136, 139, 111)
	init(m.greater1[:], 140, 92, 137, 138, 140, 152, 138, 139, 153, 74, 149, 92, 139, 107, 122, 152, 140, 179, 166, 182, 140, 227, 122, 197)
	init(m.greater2[:], 138, 153, 136, 167, 152, 152)
	return m
}

func (c *cabac) bypass(n int) int {
	v := 0
	for range n {
		c.offset = c.offset*2 + c.read(1)
		v *= 2
		if c.offset >= c.span {
			c.offset -= c.span
			v++
		}
	}
	return v
}

func (c *cabac) unary(limit int) int {
	i := 0
	for i < limit && c.bypass(1) != 0 {
		i++
	}
	return i
}

func (c *cabac) remainder(rice int) int {
	prefix := c.unary(18)
	if prefix < 3 {
		return prefix<<rice | c.bypass(rice)
	}
	if prefix+rice > 18 {
		c.bad = true
		return 0
	}
	return ((1<<(prefix-3))+2)<<rice + c.bypass(prefix-3+rice)
}

type point struct{ x, y int }

// Coefficients and their 4x4 groups use the same scan order.
func scan(n, order int) (p [64]point) {
	i := 0
	for y := range n {
		for x := range n {
			switch order {
			case 1:
				p[i] = point{x, y}
			case 2:
				p[i] = point{y, x}
			default:
				// Visit diagonals from bottom left to top right.
				sum := x + y
				start := sum * (sum + 1) / 2
				if sum >= n {
					start = n*n - (2*n-1-sum)*(2*n-sum)/2
				}
				p[start+x-max(0, sum-n+1)] = point{x, y}
			}
			i++
		}
	}
	return
}

func (d *intra) prefix(ctx *[18]context, log int, chroma bool) int {
	off, shift := 3*(log-2)+((log-1)>>2), (log+1)>>2
	if chroma {
		off, shift = 15, log-2
	}
	i := 0
	for i < 2*log-1 && d.bin(&ctx[off+(i>>shift)]) {
		i++
	}
	return i
}

func (c *cabac) suffix(i int) int {
	if i < 4 {
		return i
	}
	n := (i >> 1) - 1
	return (2+i%2)<<n | c.bypass(n)
}

func sigContext(p point, group, neighbors, n, order int, chroma bool) int {
	base := 0
	if chroma {
		base = 27
	}
	if n == 4 {
		return base + [16]int{0, 1, 4, 5, 2, 3, 4, 5, 6, 6, 8, 8, 7, 7, 8, 8}[4*p.y+p.x]
	}
	if group == 0 && p.x+p.y == 0 {
		return base
	}
	v := 2
	switch neighbors {
	case 0:
		if p.x+p.y >= 3 {
			v = 0
		} else if p.x+p.y > 0 {
			v = 1
		}
	case 1:
		v = max(0, 2-p.y)
	case 2:
		v = max(0, 2-p.x)
	}
	if chroma {
		if n == 8 {
			return base + 9 + v
		}
		return base + 12 + v
	}
	if group > 0 {
		v += 3
	}
	if n > 8 {
		return 21 + v
	}
	if order != 0 {
		return 15 + v
	}
	return 9 + v
}

// Decode residual_coding in reverse scan order, starting at the last
// significant position. Each coded group contains up to 16 levels.
func (d *intra) residual(coeff []int, n, mode int, chroma bool) {
	log := bits.Len(uint(n)) - 1
	order := 0
	if n == 4 || n == 8 && !chroma {
		if mode >= 6 && mode <= 14 {
			order = 2
		}
		if mode >= 22 && mode <= 30 {
			order = 1
		}
	}
	px, py := d.prefix(&d.lastX, log, chroma), d.prefix(&d.lastY, log, chroma)
	x, y := d.suffix(px), d.suffix(py)
	if order == 2 {
		x, y = y, x
	}
	groups, local := scan(n/4, order), scan(4, order)
	last := 0
	for groups[last] != (point{x / 4, y / 4}) {
		last++
	}
	var coded [9][9]bool
	prevLarge := false
	for i := last; i >= 0; i-- {
		g := groups[i]
		neighbors := 0
		if coded[g.x+1][g.y] {
			neighbors++
		}
		if coded[g.x][g.y+1] {
			neighbors += 2
		}
		ctx := min(neighbors, 1)
		if chroma {
			ctx += 2
		}
		if i != 0 && i != last && !d.bin(&d.group[ctx]) {
			continue
		}
		coded[g.x][g.y] = true
		var positions [16]int
		count, high, low := 0, 0, 0
		for j := 15; j >= 0; j-- {
			p := local[j]
			if i == last && count == 0 {
				if p.x != x%4 || p.y != y%4 {
					continue
				}
			} else if !(j == 0 && i != 0 && count == 0) && !d.bin(&d.sig[sigContext(p, i, neighbors, n, order, chroma)]) {
				continue
			}
			if count == 0 {
				high = j
			}
			low = j
			positions[count] = (4*g.y+p.y)*n + 4*g.x + p.x
			count++
		}
		if count == 0 {
			continue
		}
		set := 0
		if chroma {
			set = 4
		} else if i != 0 {
			set = 2
		}
		if prevLarge {
			set++
		}
		first, c1 := -1, 1
		for k := range min(8, count) {
			if d.bin(&d.greater1[4*set+c1]) {
				coeff[positions[k]] = 1
				if first < 0 {
					first = k
				}
				c1 = 0
			} else if c1 > 0 {
				c1 = min(3, c1+1)
			}
		}
		prevLarge = first >= 0
		if first >= 0 && d.bin(&d.greater2[set]) {
			coeff[positions[first]]++
		}
		hide := d.signHide && high-low >= 4
		var signs int
		if hide {
			signs = d.bypass(count-1) << 1
		} else {
			signs = d.bypass(count)
		}
		rice, sum := 0, 0
		for k, pos := range positions[:count] {
			level := 1 + coeff[pos]
			if k >= 8 || k == first && level == 3 || k != first && level == 2 {
				level += d.remainder(rice)
				if level > 3<<rice {
					rice = min(4, rice+1)
				}
			}
			if level > 32768 {
				d.bad = true
				return
			}
			sum += level
			if hide && k == count-1 {
				signs = sum
			}
			if signs>>(count-1-k)&1 != 0 {
				level = -level
			}
			coeff[pos] = level
		}
	}
}
