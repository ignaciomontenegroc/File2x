package nativedoc

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

type style struct {
	size                    int // tenths of a point
	bold, italic, underline bool
	ink                     color.RGBA
}

func rgb(s string, def color.RGBA) color.RGBA {
	if len(s) == 8 {
		s = s[2:]
	}
	if len(s) != 6 {
		return def
	}
	v, err := strconv.ParseUint(s, 16, 24)
	if err != nil {
		return def
	}
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
}
func (d *document) units(n, perInch int) int {
	return int(math.Round(float64(n) * 720 / float64(perInch)))
}
func (d *document) pt(n int) int { return d.units(n, 72) }
func (d *document) normal(size int) style {
	return style{size: d.pt(size), ink: color.RGBA{0, 0, 0, 255}}
}

type page struct {
	bounds  image.Rectangle
	content bytes.Buffer
	visible bool
}

func (p *page) Bounds() image.Rectangle { return p.bounds }
func (d *document) page(w, h int) (*page, error) {
	if err := d.Err(); err != nil {
		return nil, err
	}
	if w < 10 || h < 10 || w > 144000 || h > 144000 || len(d.pages) >= maxPages {
		return nil, fmt.Errorf("invalid page dimensions or document page limit exceeded")
	}
	dst := &page{bounds: image.Rect(0, 0, w, h)}
	dst.content.WriteString("0.1 0 0 0.1 0 0 cm\n")
	d.pages = append(d.pages, dst)
	return dst, nil
}

type run struct {
	style
	text      string
	img       *picture
	w, h      int
	pageBreak bool
}
type line struct {
	pieces                     []run
	width, ascent, descent     int
	pageBreak                  bool
	align                      string
	left, right, before, after int
}

func (l line) height() int { return l.ascent + l.descent }
func (l *line) add(p run, ascent, descent int) {
	l.pieces = append(l.pieces, p)
	l.width += p.w
	l.ascent = max(l.ascent, ascent)
	l.descent = max(l.descent, descent)
}

// Wrap at word boundaries first. Split unbroken strings on glyph boundaries
// so a long URL or a spreadsheet value cannot disappear beyond the right edge.
func (d *document) layout(runs []run, width, height int, align string) ([]line, error) {
	return d.wrap(runs, width, height, align, 0)
}

func (d *document) wrap(runs []run, bodyWidth, height int, align string, firstIndent int) ([]line, error) {
	width := bodyWidth - firstIndent
	if width <= 0 || bodyWidth <= 0 || height <= 0 {
		return nil, fmt.Errorf("no space for document content")
	}
	var lines []line
	var cur line
	flush := func() { cur.align = align; lines = append(lines, cur); cur = line{}; width = bodyWidth }
	for _, r := range runs {
		if err := d.Err(); err != nil {
			return nil, err
		}
		if r.pageBreak {
			if len(cur.pieces) > 0 {
				flush()
			}
			cur.pageBreak = true
			flush()
			continue
		}
		if r.img != nil {
			if r.w <= 0 || r.h <= 0 {
				return nil, fmt.Errorf("invalid picture dimensions")
			}
			scale := min(1.0, float64(min(width, bodyWidth))/float64(r.w), float64(height)/float64(r.h))
			r.w = max(1, int(float64(r.w)*scale))
			r.h = max(1, int(float64(r.h)*scale))
			if cur.width+r.w > width || r.h+cur.descent > height {
				flush()
			}
			cur.add(r, r.h, 0)
			continue
		}
		if r.text == "" {
			continue
		}
		d.textLeft -= len(r.text)
		if d.textLeft < 0 || len(r.text) > 256<<10 {
			return nil, fmt.Errorf("document text limit exceeded")
		}
		if r.size < 10 || r.size > 5120 {
			return nil, fmt.Errorf("unsupported font size")
		}
		ascent, descent := r.size, (r.size*3+9)/10
		add := func(s string, w int) { p := r; p.text = s; p.w = w; cur.add(p, ascent, descent) }
		s, err := encode(r.text)
		if err != nil {
			return nil, err
		}
		for len(s) > 0 {
			if len(lines) > 10000 || len(cur.pieces) > 8192 {
				return nil, fmt.Errorf("paragraph layout limit exceeded")
			}
			if s[0] == '\n' {
				if len(cur.pieces) == 0 {
					add("", 0)
				}
				flush()
				s = s[1:]
				continue
			}
			end := strings.IndexAny(s, " \n")
			if end < 0 {
				end = len(s)
			} else if end == 0 {
				end = 1
			}
			word := s[:end]
			s = s[end:]
			w := r.width(word)
			if cur.width+w > width && len(cur.pieces) > 0 {
				flush()
				if word == " " {
					continue
				}
			}
			if w <= width {
				add(word, w)
				continue
			}
			for len(word) > 0 {
				n, used := 0, 0
				for n < len(word) {
					next := r.width(word[n : n+1])
					if used+next > width {
						break
					}
					used += next
					n++
				}
				if n == 0 {
					return nil, fmt.Errorf("column too narrow for text")
				}
				add(word[:n], used)
				word = word[n:]
				if len(word) > 0 {
					flush()
				}
				if len(lines) > 10000 {
					return nil, fmt.Errorf("paragraph layout limit exceeded")
				}
			}
		}
	}
	if len(cur.pieces) > 0 {
		flush()
	}
	return lines, nil
}

func fill(dst *page, box image.Rectangle, c color.RGBA) {
	fmt.Fprintf(&dst.content, "%.4f %.4f %.4f rg %d %d %d %d re f\n", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255, box.Min.X, dst.bounds.Dy()-box.Max.Y, box.Dx(), box.Dy())
}
func (d *document) paint(dst *page, box image.Rectangle, img *picture) error {
	if !box.In(dst.bounds) || box.Empty() {
		return fmt.Errorf("picture outside page")
	}
	if err := d.charge(); err != nil {
		return err
	}
	fmt.Fprintf(&dst.content, "q %d 0 0 %d %d %d cm /Im%d Do Q\n", box.Dx(), box.Dy(), box.Min.X, dst.bounds.Dy()-box.Max.Y, img.id)
	dst.visible = true
	return nil
}
func (d *document) charge() error {
	d.paintLeft--
	if d.paintLeft < 0 {
		return fmt.Errorf("document rendering work limit exceeded")
	}
	return d.Err()
}
func (d *document) drawLine(dst *page, l line, x, y, width int) error {
	x += l.left
	width -= l.left + l.right
	y += l.before
	if l.pageBreak || l.width > width || x < 0 || x+width > dst.bounds.Dx() || y < 0 || y+l.height() > dst.bounds.Dy() {
		return fmt.Errorf("text outside page or unsupported break")
	}
	switch l.align {
	case "right", "r":
		x += width - l.width
	case "center", "ctr":
		x += (width - l.width) / 2
	}
	baseline := y + l.ascent
	for i := 0; i < len(l.pieces); {
		p := l.pieces[i]
		i++
		if p.img != nil {
			if err := d.paint(dst, image.Rect(x, baseline-p.h, x+p.w, baseline), p.img); err != nil {
				return err
			}
		} else {
			if err := d.charge(); err != nil {
				return err
			}
			// Keep adjacent pieces of the same style in one searchable string.
			var text strings.Builder
			text.WriteString(p.text)
			for i < len(l.pieces) && l.pieces[i].img == nil && l.pieces[i].style == p.style {
				text.WriteString(l.pieces[i].text)
				p.w += l.pieces[i].w
				i++
			}
			if strings.TrimSpace(text.String()) != "" {
				dst.visible = true
			}
			fmt.Fprintf(&dst.content, "BT /F%d %d Tf %.4f %.4f %.4f rg %d %d Td (%s) Tj ET\n", p.variant(), p.size, float64(p.ink.R)/255, float64(p.ink.G)/255, float64(p.ink.B)/255, x, dst.bounds.Dy()-baseline, escape.Replace(text.String()))
			if p.underline {
				fill(dst, image.Rect(x, baseline+max(1, p.size/10), x+p.w, baseline+max(1, p.size/10)+max(1, p.size/18)), p.ink)
			}
		}
		x += p.w
	}
	return nil
}

// A flow has either a repeatable page template or a fixed slide rectangle.
type flow struct {
	*document
	dst      *page
	area     image.Rectangle
	w, h, y  int
	decorate func(*page) error
}

func (d *document) paper(w, h int, area image.Rectangle) (*flow, error) {
	if area.Empty() || !area.In(image.Rect(0, 0, w, h)) || w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid page margins")
	}
	f := &flow{document: d, w: w, h: h, area: area}
	return f, f.next()
}
func (f *flow) next() error {
	if f.w == 0 {
		return fmt.Errorf("content exceeds slide bounds")
	}
	page, err := f.page(f.w, f.h)
	if err != nil {
		return err
	}
	f.dst = page
	f.y = f.area.Min.Y
	if f.decorate != nil {
		return f.decorate(page)
	}
	return nil
}
func (f *flow) space(h int) error {
	if h > f.area.Dy() {
		return fmt.Errorf("content exceeds printable height")
	}
	if f.y+h > f.area.Max.Y {
		return f.next()
	}
	return nil
}
func (f *flow) paragraph(runs []run, align string, gap int) error {
	lines, err := f.layout(runs, f.area.Dx(), f.area.Dy(), align)
	if err != nil {
		return err
	}
	return f.drawParagraph(lines, gap)
}
func (l line) advance() int { return l.before + l.height() + l.after }

func (f *flow) drawParagraph(lines []line, gap int) error {
	for _, l := range lines {
		if l.pageBreak {
			if err := f.next(); err != nil {
				return err
			}
			continue
		}
		if err := f.space(l.before + l.height()); err != nil {
			return err
		}
		if err := f.drawLine(f.dst, l, f.area.Min.X, f.y, f.area.Dx()); err != nil {
			return err
		}
		f.y += l.advance()
	}
	if len(lines) == 0 {
		f.y += f.pt(12)
	}
	if len(lines) == 0 || !lines[len(lines)-1].pageBreak {
		f.y += gap
	}
	return nil
}

type cell struct {
	runs       []run
	paragraphs []paragraph
	align      string
	vertical   string
	bg         color.RGBA
	width      int
	edges      [4]border
}

type border struct {
	width int
	ink   color.RGBA
}

func (f *flow) row(cells []cell, minHeight int) error {
	if len(cells) == 0 || len(cells) > 256 {
		return fmt.Errorf("invalid table width")
	}
	pad := max(1, f.pt(2))
	lines := make([][]line, len(cells))
	height := max(minHeight, 2*pad+1)
	total := 0
	for i, c := range cells {
		width := c.width
		if width == 0 {
			width = f.area.Dx() / len(cells)
			cells[i].width = width
		}
		total += width
		if width <= 2*pad || total > f.area.Dx() {
			return fmt.Errorf("table exceeds printable width")
		}
		if len(c.paragraphs) == 0 {
			c.paragraphs = []paragraph{{runs: c.runs, align: c.align}}
		}
		for _, p := range c.paragraphs {
			ls, err := p.lines(f.document, width-2*pad, f.area.Dy()-2*pad)
			if err != nil {
				return err
			}
			lines[i] = append(lines[i], ls...)
		}
		h := 2 * pad
		for _, l := range lines[i] {
			h += l.advance()
		}
		height = max(height, h)
	}
	if err := f.space(height); err != nil {
		return err
	}
	x := f.area.Min.X
	for i, c := range cells {
		box := image.Rect(x, f.y, x+c.width, f.y+height)
		if err := f.charge(); err != nil {
			return err
		}
		fill(f.dst, box, color.RGBA{178, 185, 193, 255})
		bg := c.bg
		if bg.A == 0 {
			bg = color.RGBA{255, 255, 255, 255}
		}
		fill(f.dst, box.Inset(4), bg)
		for side, b := range c.edges {
			if b.width <= 0 {
				continue
			}
			if err := f.charge(); err != nil {
				return err
			}
			r := box
			switch side {
			case 0:
				r.Max.X = r.Min.X + b.width
			case 1:
				r.Min.X = r.Max.X - b.width
			case 2:
				r.Max.Y = r.Min.Y + b.width
			case 3:
				r.Min.Y = r.Max.Y - b.width
			}
			fill(f.dst, r.Intersect(box), b.ink)
		}
		y := f.y + pad
		slack := height - 2*pad
		for _, l := range lines[i] {
			slack -= l.advance()
		}
		switch c.vertical {
		case "center", "ctr":
			y += slack / 2
		case "bottom", "b":
			y += slack
		}
		for _, l := range lines[i] {
			if err := f.drawLine(f.dst, l, x+pad, y, c.width-2*pad); err != nil {
				return err
			}
			y += l.advance()
		}
		x += c.width
	}
	f.y += height
	return nil
}
