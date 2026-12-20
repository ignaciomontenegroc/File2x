package nativeheic

import "image"

// H.265 (08/2021), Tables 9-52 and 9-53. State 63 is reserved for
// termination and never used for a regular context-coded decision.
var rangeLPS = [63][4]int{
	{128, 176, 208, 240}, {128, 167, 197, 227}, {128, 158, 187, 216}, {123, 150, 178, 205},
	{116, 142, 169, 195}, {111, 135, 160, 185}, {105, 128, 152, 175}, {100, 122, 144, 166},
	{95, 116, 137, 158}, {90, 110, 130, 150}, {85, 104, 123, 142}, {81, 99, 117, 135},
	{77, 94, 111, 128}, {73, 89, 105, 122}, {69, 85, 100, 116}, {66, 80, 95, 110},
	{62, 76, 90, 104}, {59, 72, 86, 99}, {56, 69, 81, 94}, {53, 65, 77, 89},
	{51, 62, 73, 85}, {48, 59, 69, 80}, {46, 56, 66, 76}, {43, 53, 63, 72},
	{41, 50, 59, 69}, {39, 48, 56, 65}, {37, 45, 54, 62}, {35, 43, 51, 59},
	{33, 41, 48, 56}, {32, 39, 46, 53}, {30, 37, 43, 50}, {29, 35, 41, 48},
	{27, 33, 39, 45}, {26, 31, 37, 43}, {24, 30, 35, 41}, {23, 28, 33, 39},
	{22, 27, 32, 37}, {21, 26, 30, 35}, {20, 24, 29, 33}, {19, 23, 27, 31},
	{18, 22, 26, 30}, {17, 21, 25, 28}, {16, 20, 23, 27}, {15, 19, 22, 25},
	{14, 18, 21, 24}, {14, 17, 20, 23}, {13, 16, 19, 22}, {12, 15, 18, 21},
	{12, 14, 17, 20}, {11, 14, 16, 19}, {11, 13, 15, 18}, {10, 12, 15, 17},
	{10, 12, 14, 16}, {9, 11, 13, 15}, {9, 11, 12, 14}, {8, 10, 12, 14},
	{8, 9, 11, 13}, {7, 9, 11, 12}, {7, 9, 10, 12}, {7, 8, 10, 11},
	{6, 8, 9, 11}, {6, 7, 9, 10}, {6, 7, 8, 9},
}

var nextLPS = [63]int{
	0, 0, 1, 2, 2, 4, 4, 5, 6, 7, 8, 9, 9, 11, 11, 12,
	13, 13, 15, 15, 16, 16, 18, 18, 19, 19, 21, 21, 22, 22, 23, 24,
	24, 25, 26, 26, 27, 27, 28, 29, 29, 30, 30, 30, 31, 32, 32, 33,
	33, 33, 34, 34, 35, 35, 35, 36, 36, 36, 37, 37, 37, 38, 38,
}

type context struct {
	state int
	mps   bool
}

func initContext(value, qp int) context {
	slope, offset := 5*(value>>4)-45, 8*(value&15)-16
	n := max(1, min(126, ((slope*qp)>>4)+offset))
	if n >= 64 {
		return context{n - 64, true}
	}
	return context{63 - n, false}
}

type cabac struct {
	bitReader
	span, offset int
}

func (c *cabac) restart() {
	c.span, c.offset = 510, c.read(9)
	if c.offset >= c.span {
		c.bad = true
	}
}

func (c *cabac) normalize() {
	for c.span < 256 {
		c.span *= 2
		c.offset = 2*c.offset + c.read(1)
	}
}

func (c *cabac) bin(ctx *context) bool {
	lps := rangeLPS[ctx.state][(c.span>>6)&3]
	c.span -= lps
	value := ctx.mps
	if c.offset >= c.span {
		value = !value
		c.offset -= c.span
		c.span = lps
		if ctx.state == 0 {
			ctx.mps = !ctx.mps
		}
		ctx.state = nextLPS[ctx.state]
	} else {
		ctx.state = min(ctx.state+1, 62)
	}
	c.normalize()
	return value
}

// A positive termination bin ends at a one bit already consumed by
// CABAC. Both PCM and end-of-slice require zero alignment after it.
func (c *cabac) terminate() bool {
	c.span -= 2
	if c.offset < c.span {
		c.normalize()
		return false
	}
	if c.bad || c.buf[(c.pos-1)/8]&(0x80>>((c.pos-1)&7)) == 0 || c.read((-c.pos)&7) != 0 {
		c.bad = true
	}
	return true
}

type decoder struct {
	stream
	cabac
	split [3]context
	part  context
	depth []byte
	dst   *image.YCbCr
}

func (s stream) decode(data []byte) (image.Image, error) {
	if s.minPCM == 0 {
		return s.decodeIntra(data)
	}
	d := decoder{stream: s}
	d.buf = data
	d.restart()
	if d.bad {
		return nil, errInvalid
	}
	for i, v := range []int{139, 141, 157} {
		d.split[i] = initContext(v, s.qp)
	}
	d.part = initContext(184, s.qp)
	d.depth = make([]byte, (s.cw/s.minCU)*(s.ch/s.minCU))
	d.dst = image.NewYCbCr(image.Rect(0, 0, s.width, s.height), image.YCbCrSubsampleRatio420)
	for y := 0; y < s.ch; y += s.ctu {
		for x := 0; x < s.cw; x += s.ctu {
			if err := d.tree(x, y, s.ctu, 0); err != nil {
				return nil, err
			}
			last := x+s.ctu >= s.cw && y+s.ctu >= s.ch
			if d.terminate() != last || d.bad {
				return nil, errInvalid
			}
		}
	}
	if d.pos != len(data)*8 {
		return nil, errInvalid
	}
	return d.dst, nil
}

// Decode coding_quadtree in Z order. At picture edges a split is
// implicit. Else, left and upper neighbours select the split context.
func (d *decoder) tree(x, y, size int, level byte) error {
	stride := d.cw / d.minCU
	index := (y/d.minCU)*stride + x/d.minCU
	split := x+size > d.cw || y+size > d.ch
	if !split && size > d.minCU {
		ctx := 0
		if x != 0 && d.depth[index-1] > level {
			ctx++
		}
		if y != 0 && d.depth[index-stride] > level {
			ctx++
		}
		split = d.bin(&d.split[ctx])
	}
	if d.bad {
		return errInvalid
	}
	if split {
		if size <= d.minCU {
			return errInvalid
		}
		half := size / 2
		for quadrant := 0; quadrant < 4; quadrant++ {
			nx, ny := x+(quadrant%2)*half, y+(quadrant/2)*half
			if nx < d.cw && ny < d.ch {
				if err := d.tree(nx, ny, half, level+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if size < d.minPCM || size > d.maxPCM || size == d.minCU && !d.bin(&d.part) || !d.terminate() {
		return errUnsupported
	}
	if d.bad {
		return errInvalid
	}
	for i := 0; i < size/d.minCU; i++ {
		row := index + i*stride
		for j := 0; j < size/d.minCU; j++ {
			d.depth[row+j] = level
		}
	}
	n := size * size
	start := d.pos / 8
	if len(d.buf)-start < n*3/2+2 {
		return errInvalid
	}
	src := d.buf[start : start+n*3/2]
	copyPlane(d.dst.Y, d.dst.YStride, src, x, y, size)
	copyPlane(d.dst.Cb, d.dst.CStride, src[n:], x/2, y/2, size/2)
	copyPlane(d.dst.Cr, d.dst.CStride, src[n+n/4:], x/2, y/2, size/2)
	d.pos += n * 12
	d.restart()
	if d.bad {
		return errInvalid
	}
	return nil
}

func copyPlane(dst []byte, stride int, src []byte, x, y, size int) {
	if x >= stride {
		return
	}
	width := min(size, stride-x)
	for row := 0; row < size && y+row < len(dst)/stride; row++ {
		start := (y+row)*stride + x
		copy(dst[start:start+width], src[row*size:row*size+width])
	}
}
