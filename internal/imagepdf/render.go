package imagepdf

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
)

const (
	defaultRenderDPI    = 144
	maxRenderDPI        = 1200
	maxPageProgram      = 4 << 20
	maxDocumentPrograms = 64 << 20
	maxGlyphs           = 2 << 20
	maxPathPoints       = 64_000
	maxCurveSteps       = 2 << 20
)

// ProbeRendered validates the complete page programs and their referenced
// images without allocating page canvases. Output limits apply at Render time.
func ProbeRendered(ctx context.Context, path string) (pages int, err error) {
	pages, _, _, err = readDocument(ctx, path, 0, defaultRenderDPI, false)
	return pages, err
}

// Render paints a one-based page onto white. Zero DPI selects 144. Like Decode,
// it validates every page, but only rasterizes the requested one. Simple Latin
// fonts use an original stroke face with PDF advances, not system font files.
func Render(ctx context.Context, path string, selection, dpi int) (image.Image, error) {
	return render(ctx, path, selection, dpi, false)
}

// RenderTransparent keeps unpainted areas clear for callers that supply their
// own background. Explicit white paint remains part of the page.
func RenderTransparent(ctx context.Context, path string, selection, dpi int) (image.Image, error) {
	return render(ctx, path, selection, dpi, true)
}

func render(ctx context.Context, path string, selection, dpi int, transparent bool) (image.Image, error) {
	if selection < 1 {
		return nil, fmt.Errorf("%w: page must be a positive one-based index", ErrInvalid)
	}
	if dpi == 0 {
		dpi = defaultRenderDPI
	}
	if dpi < 1 || dpi > maxRenderDPI {
		return nil, fmt.Errorf("%w: rendering DPI outside 1–%d", ErrUnsupported, maxRenderDPI)
	}
	_, img, _, err := readDocument(ctx, path, selection, dpi, transparent)
	return img, err
}

type point struct{ x, y float64 }

func (m matrix) apply(p point) point {
	return point{m[0]*p.x + m[2]*p.y + m[4], m[1]*p.x + m[3]*p.y + m[5]}
}

func (m matrix) valid() bool {
	for _, n := range m {
		if !(math.Abs(n) <= 1e7) {
			return false
		}
	}
	return true
}

var identity = matrix{1, 0, 0, 1, 0, 0}

type graphics struct {
	ctm          matrix
	fill, stroke color.RGBA
	width, miter float64
	cap, join    int
	clip         image.Rectangle
	textState
}

type pageProgram struct {
	reader *pageReader
	graphics
	stack                 []graphics
	fonts, images, states dict
	canvas                *surface
	inText                bool
	line, text            matrix
	paths                 []subpath
	pathSize              int
	clipping              bool
	nextClip              image.Rectangle
}

func (r *pageReader) renderPage(box [4]float64, rotation int64, resources dict, contents any) error {
	if err := allow(resources, "ProcSet", "XObject", "Font", "ExtGState"); err != nil {
		return err
	}
	p := pageProgram{reader: r}
	for _, entry := range []struct {
		key name
		dst *dict
	}{
		{"Font", &p.fonts}, {"XObject", &p.images}, {"ExtGState", &p.states},
	} {
		if val := resources[entry.key]; val != nil {
			var ok bool
			if *entry.dst, ok = r.doc.resolve(val).(dict); !ok {
				return fmt.Errorf("%w: invalid /%s resource dictionary", ErrInvalid, entry.key)
			}
		}
	}
	p.fill.A, p.stroke.A, p.width, p.miter, p.scale = 255, 255, 1, 10, 1
	// PDF coordinates start at the lower left. /Rotate is clockwise in
	// display space, and crop coordinates need not start at (0,0).
	s := float64(r.renderDPI) / 72
	w, h := box[2]-box[0], box[3]-box[1]
	switch rotation {
	case 0:
		p.ctm = matrix{s, 0, 0, -s, -s * box[0], s * box[3]}
	case 90:
		p.ctm = matrix{0, s, s, 0, -s * box[1], -s * box[0]}
	case 180:
		p.ctm = matrix{-s, 0, 0, s, s * box[2], -s * box[1]}
	case 270:
		p.ctm = matrix{0, -s, -s, 0, s * box[3], s * box[2]}
	}
	if rotation%180 != 0 {
		w, h = h, w
	}
	width, height := max(1, int(math.Round(w*s))), max(1, int(math.Round(h*s)))
	p.clip = image.Rect(0, 0, width, height)
	if r.target == r.pages {
		if !validDimensions(width, height) {
			return fmt.Errorf("%w: rendered page dimensions exceed limits", ErrUnsupported)
		}
		img := image.NewRGBA(p.clip)
		if !r.transparent {
			draw.Draw(img, p.clip, image.White, image.Point{}, draw.Src)
		}
		p.canvas = &surface{dst: img, ctx: r.doc.ctx, remaining: 200 << 20, delta: make([]float64, width+2)}
		r.decoded = img
	}
	if contents == nil {
		return nil
	}
	data, err := r.doc.content(contents, min(maxPageProgram, maxDocumentPrograms-r.programBytes))
	if err != nil {
		return err
	}
	r.programBytes += len(data)
	return p.run(data)
}

func (p *pageProgram) run(data []byte) error {
	l := lexer{data: data, budget: &p.reader.doc.budget}
	var operands []any
	for {
		if err := p.reader.doc.ctx.Err(); err != nil {
			return err
		}
		l.skip()
		if l.pos == len(data) {
			break
		}
		ch := data[l.pos]
		if ch == '/' || ch == '(' || ch == '<' || ch == '[' || ch == '.' || ch == '+' || ch == '-' || ch >= '0' && ch <= '9' {
			if len(operands) >= 6 {
				return ErrInvalid
			}
			v, err := l.value(0)
			if err != nil {
				return err
			}
			operands = append(operands, v)
			continue
		}
		*l.budget--
		if *l.budget < 0 {
			return fmt.Errorf("%w: PDF operation limit", ErrUnsupported)
		}
		op := l.word()
		if op == "" {
			return ErrInvalid
		}
		if err := p.operator(op, operands); err != nil {
			return fmt.Errorf("operator %q: %w", op, err)
		}
		operands = operands[:0]
	}
	if len(operands) != 0 || len(p.stack) != 0 || p.inText || len(p.paths) != 0 || p.clipping {
		return fmt.Errorf("%w: unfinished page program", ErrInvalid)
	}
	return nil
}

func numbers(args []any, count int) (matrix, error) {
	var ns matrix
	if len(args) != count {
		return ns, ErrInvalid
	}
	for i, v := range args {
		n, ok := number(v)
		if !ok {
			return ns, ErrInvalid
		}
		if math.Abs(n) > 1e6 {
			return ns, ErrUnsupported
		}
		ns[i] = n
	}
	return ns, nil
}

func (p *pageProgram) operator(op string, args []any) error {
	if p.clipping && !paintOperator(op) {
		return ErrInvalid
	}
	switch op {
	case "q", "Q", "cm", "Do", "BT":
		if p.inText || len(p.paths) > 0 {
			return ErrInvalid
		}
		switch op {
		case "q":
			if len(args) != 0 {
				return ErrInvalid
			}
			if len(p.stack) >= maxSyntaxDepth {
				return ErrUnsupported
			}
			p.stack = append(p.stack, p.graphics)
		case "Q":
			if len(args) != 0 || len(p.stack) == 0 {
				return ErrInvalid
			}
			p.graphics = p.stack[len(p.stack)-1]
			p.stack = p.stack[:len(p.stack)-1]
		case "cm":
			m, err := numbers(args, 6)
			if err != nil {
				return err
			}
			p.ctm = p.ctm.compose(m)
			if !p.ctm.valid() {
				return ErrUnsupported
			}
		case "Do":
			if len(args) != 1 {
				return ErrInvalid
			}
			key, ok := args[0].(name)
			if !ok || p.images[key] == nil {
				return ErrInvalid
			}
			return p.paintImage(p.images[key])
		case "BT":
			if len(args) != 0 {
				return ErrInvalid
			}
			p.inText, p.line, p.text = true, identity, identity
		}
		return nil
	case "g", "G", "rg", "RG", "k", "K":
		target := &p.fill
		if op[0] < 'a' {
			target = &p.stroke
		}
		count := 1
		if op == "rg" || op == "RG" {
			count = 3
		}
		if op == "k" || op == "K" {
			count = 4
		}
		n, err := numbers(args, count)
		if err != nil {
			return err
		}
		for i := range count {
			n[i] = min(1, max(0, n[i]))
		}
		if count == 1 {
			n[1], n[2] = n[0], n[0]
		}
		if count == 4 {
			for i := range 3 {
				n[i] = (1 - n[i]) * (1 - n[3])
			}
		}
		target.R, target.G, target.B = channel(n[0]), channel(n[1]), channel(n[2])
		return nil
	case "gs":
		if len(args) != 1 {
			return ErrInvalid
		}
		key, ok := args[0].(name)
		g, exists := p.reader.doc.resolve(p.states[key]).(dict)
		if !ok || !exists {
			return ErrInvalid
		}
		if err := allow(g, "Type", "ca", "CA", "BM", "SMask"); err != nil {
			return err
		}
		if g["BM"] != nil && g["BM"] != name("Normal") || g["SMask"] != nil && g["SMask"] != name("None") {
			return ErrUnsupported
		}
		for _, entry := range []struct {
			key name
			ink *color.RGBA
		}{{"ca", &p.fill}, {"CA", &p.stroke}} {
			if v := g[entry.key]; v != nil {
				a, ok := number(p.reader.doc.resolve(v))
				if !ok || a < 0 || a > 1 {
					return ErrInvalid
				}
				entry.ink.A = channel(a)
			}
		}
		return nil
	case "ET", "Tf", "Td", "TD", "Tm", "T*", "Tj", "TJ", "'", "\"", "Tc", "Tw", "Tz", "TL", "Ts", "Tr":
		return p.textOperator(op, args)
	case "w", "J", "j", "M":
		n, err := numbers(args, 1)
		if err != nil {
			return err
		}
		switch op {
		case "w":
			if n[0] < 0 {
				return ErrInvalid
			}
			p.width = n[0]
		case "M":
			if n[0] < 1 {
				return ErrInvalid
			}
			p.miter = n[0]
		default:
			if n[0] < 0 || n[0] > 2 || n[0] != math.Trunc(n[0]) {
				return ErrInvalid
			}
			if op == "J" {
				p.cap = int(n[0])
			} else {
				p.join = int(n[0])
			}
		}
		return nil
	case "d":
		if len(args) != 2 {
			return ErrInvalid
		}
		arr, ok := args[0].(array)
		if _, num := number(args[1]); !ok || !num {
			return ErrInvalid
		}
		if len(arr) > 0 {
			return fmt.Errorf("%w: dashed line", ErrUnsupported)
		}
		return nil
	}
	if p.inText {
		return fmt.Errorf("%w: text operator", ErrUnsupported)
	}
	return p.pathOperator(op, args)
}

func channel(f float64) byte { return byte(math.Round(f * 255)) }

func (p *pageProgram) paintImage(value any) error {
	r := p.reader
	m := p.ctm
	det := m[0]*m[3] - m[1]*m[2]
	if math.Abs(det) < 1e-12 {
		return fmt.Errorf("%w: singular image transform", ErrUnsupported)
	}
	src, err := r.doc.raster(value, false)
	if err != nil {
		return err
	}
	// Even a single-bit source expands to four bytes per pixel. Charge for
	// the expansion on every placement, including shared and clipped images.
	stride := 4
	if src.depth == 16 || src.mask != nil && src.mask.depth == 16 {
		stride = 8
	}
	r.total += int64(src.w) * int64(src.h) * int64(stride)
	if r.total > maxSampleBytes {
		return fmt.Errorf("%w: image work limit", ErrUnsupported)
	}
	img, err := src.decode(r.doc.ctx, p.canvas != nil)
	if err != nil || img == nil {
		return err
	}
	a, b, c, d := m.apply(point{}), m.apply(point{1, 0}), m.apply(point{1, 1}), m.apply(point{0, 1})
	box := image.Rect(int(math.Floor(min(a.x, b.x, c.x, d.x))), int(math.Floor(min(a.y, b.y, c.y, d.y))),
		int(math.Ceil(max(a.x, b.x, c.x, d.x))), int(math.Ceil(max(a.y, b.y, c.y, d.y)))).Intersect(p.clip)
	taps := int64(1)
	if src.interpolate {
		taps = 4
	}
	if err = p.canvas.spend(taps * int64(box.Dx()) * int64(box.Dy())); err != nil {
		return err
	}
	pixels, ok := img.(image.RGBA64Image)
	if !ok {
		return fmt.Errorf("%w: image pixel layout", ErrUnsupported)
	}
	// Sample at destination pixel centers using the inverse placement. PDF
	// stores rows top-to-bottom even though image space points upwards.
	for y := box.Min.Y; y < box.Max.Y; y++ {
		if err := r.doc.ctx.Err(); err != nil {
			return err
		}
		dy := float64(y) + .5 - m[5]
		for x := box.Min.X; x < box.Max.X; x++ {
			dx := float64(x) + .5 - m[4]
			u, v := (m[3]*dx-m[2]*dy)/det, (m[0]*dy-m[1]*dx)/det
			if u < 0 || u >= 1 || v < 0 || v >= 1 {
				continue
			}
			sx, sy := u*float64(src.w), (1-v)*float64(src.h)
			var sample color.RGBA64
			if src.interpolate {
				sample = interpolatePixel(pixels, sx-.5, sy-.5)
			} else {
				sample = pixels.RGBA64At(min(int(sx), src.w-1), min(int(sy), src.h-1))
			}
			red, green, blue, alpha := sample.RGBA()
			opacity := uint32(p.fill.A)
			pix := p.canvas.dst.Pix[p.canvas.dst.PixOffset(x, y):][:4]
			for i, sample := range [4]uint32{red, green, blue, alpha} {
				pix[i] = byte((sample*opacity + uint32(pix[i])*(65535-(alpha*opacity+127)/255) + 32767) / 65535)
			}
		}
	}
	return nil
}

// Interpolate premultiplied components to avoid halos where a soft mask
// borders fully transparent samples. Image decoders here use a zero origin.
func interpolatePixel(src image.RGBA64Image, x, y float64) color.RGBA64 {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	x, y = max(0, x), max(0, y)
	left, top := int(x), int(y)
	right, bottom := min(left+1, w-1), min(top+1, h-1)
	u, v := x-float64(left), y-float64(top)
	a, b := src.RGBA64At(left, top), src.RGBA64At(right, top)
	c, d := src.RGBA64At(left, bottom), src.RGBA64At(right, bottom)
	blend := func(a, b, c, d uint16) uint16 {
		return uint16(math.Round((1-v)*((1-u)*float64(a)+u*float64(b)) + v*((1-u)*float64(c)+u*float64(d))))
	}
	return color.RGBA64{R: blend(a.R, b.R, c.R, d.R), G: blend(a.G, b.G, c.G, d.G), B: blend(a.B, b.B, c.B, d.B), A: blend(a.A, b.A, c.A, d.A)}
}
