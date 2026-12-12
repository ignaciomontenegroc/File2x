package vp8encode

const (
	dc = iota
	vertical
	horizontal
	trueMotion
)

// Keep only the edges of reconstructed macroblocks and the coefficient
// contexts that can still be referenced. Chroma uses half the side length.
type edge struct {
	pixels  [16]byte
	nonzero [4]int
}

type border struct {
	y, u, v edge
	y2      int
}

type samples struct {
	y    [16 * 16]byte
	u, v [8 * 8]byte
}

func clamp(value int) byte {
	return byte(max(0, min(255, value)))
}

type predictions [4][16 * 16]byte

// Accumulating errors into a caller-provided array lets U and V vote on
// their common mode. At the frame boundary only consider available edges.
func (pred *predictions) build(src []byte, n int, top, left *edge, corner byte, hasTop, hasLeft bool, errors *[4]int) {
	sum, count := 0, 0
	if hasTop {
		for _, v := range top.pixels[:n] {
			sum += int(v)
		}
		count += n
	}
	if hasLeft {
		for _, v := range left.pixels[:n] {
			sum += int(v)
		}
		count += n
	}
	avg := byte(128)
	if count > 0 {
		avg = byte((sum + count/2) / count)
	}

	for y := range n {
		l := left.pixels[y]
		for x := range n {
			t := top.pixels[x]
			i := y*n + x
			pred[dc][i] = avg
			pred[vertical][i] = t
			pred[horizontal][i] = l
			pred[trueMotion][i] = clamp(int(t) + int(l) - int(corner))
			for mode := range 4 {
				d := int(src[i]) - int(pred[mode][i])
				errors[mode] += max(d, -d)
			}
		}
	}
}

func bestMode(errors [4]int, hasTop, hasLeft bool) int {
	best := dc
	if hasTop && errors[vertical] < errors[best] {
		best = vertical
	}
	if hasLeft && errors[horizontal] < errors[best] {
		best = horizontal
	}
	if hasTop && hasLeft && errors[trueMotion] < errors[best] {
		best = trueMotion
	}
	return best
}

type encoder struct {
	modes, tokens partition
	steps         [3]steps
}

func (e *encoder) macroblock(src *samples, top, left, corner *border, hasTop, hasLeft bool) {
	var y, u, v predictions
	var yError, uvError [4]int
	y.build(src.y[:], 16, &top.y, &left.y, corner.y.pixels[15], hasTop, hasLeft, &yError)
	u.build(src.u[:], 8, &top.u, &left.u, corner.u.pixels[7], hasTop, hasLeft, &uvError)
	v.build(src.v[:], 8, &top.v, &left.v, corner.v.pixels[7], hasTop, hasLeft, &uvError)
	ym := bestMode(yError, hasTop, hasLeft)
	uvm := bestMode(uvError, hasTop, hasLeft)
	e.modes.predictionModes(ym, uvm)

	*corner = *top
	e.plane(src.y[:], y[ym][:], 16, &top.y, &left.y, &top.y2, &left.y2)
	e.plane(src.u[:], u[uvm][:], 8, &top.u, &left.u, nil, nil)
	e.plane(src.v[:], v[uvm][:], 8, &top.v, &left.v, nil, nil)
}

// Transform each 4x4 block of the plane. VP8 orders the macroblock's
// coefficients as Y2, sixteen luma blocks, four U blocks, four V blocks.
func (e *encoder) plane(src, pred []byte, n int, top, left *edge, topY2, leftY2 *int) {
	var blocks [16]block
	var y2 block
	side := n / 4
	for i := range side * side {
		b := &blocks[i]
		offset := (i/side)*4*n + (i%side)*4
		for row := range 4 {
			for col := range 4 {
				j := offset + row*n + col
				b[4*row+col] = int(src[j]) - int(pred[j])
			}
		}
		b.dct()
		y2[i] = b[0]
	}

	kind := chroma
	if n == 16 {
		kind = yAC
		y2.wht(false)
		e.tokens.residual(&y2, yDC, e.steps[yDC], topY2, leftY2)
		y2.wht(true)
	}
	for i := range side * side {
		b := &blocks[i]
		x, y := i%side, i/side
		if kind == yAC {
			b[0] = y2[i]
		}
		e.tokens.residual(b, kind, e.steps[kind], &top.nonzero[x], &left.nonzero[y])

		// Interior pixels cannot contribute to the next prediction.
		if x == side-1 || y == side-1 {
			b.idct()
			for k := range 4 {
				if x == side-1 {
					row := 4*y + k
					left.pixels[row] = clamp(int(pred[row*n+n-1]) + b[k*4+3])
				}
				if y == side-1 {
					col := 4*x + k
					top.pixels[col] = clamp(int(pred[(n-1)*n+col]) + b[12+k])
				}
			}
		}
	}
}
