package nativedoc

import (
	"fmt"
	"image"
	"strings"
	"unicode"
)

func (d *document) book() error {
	container, err := d.xml("META-INF/container.xml", "container")
	if err != nil {
		return err
	}
	opf, err := resolve("", container.find("rootfile").attr("full-path"))
	if err != nil {
		return err
	}
	pkg, err := d.xml(opf, "package")
	if err != nil {
		return err
	}
	manifest := map[string]*node{}
	for _, item := range pkg.child("manifest").all("item") {
		id := item.attr("id")
		if id == "" || manifest[id] != nil {
			return fmt.Errorf("invalid EPUB manifest ID")
		}
		manifest[id] = item
	}
	for _, ref := range pkg.child("spine").all("itemref") {
		item := manifest[ref.attr("idref")]
		if item == nil {
			return fmt.Errorf("missing EPUB spine item %q", ref.attr("idref"))
		}
		if typ := item.attr("media-type"); typ != "application/xhtml+xml" && typ != "text/html" {
			return fmt.Errorf("unsupported EPUB spine media type %q", typ)
		}
		name, err := resolve(opf, item.attr("href"))
		if err != nil {
			return err
		}
		html, err := d.xml(name, "html")
		if err != nil {
			return err
		}
		body := html.child("body")
		if body == nil {
			return fmt.Errorf("missing EPUB chapter body")
		}
		if err := body.reject("svg", "math", "object", "video", "audio", "iframe", "canvas", "picture", "switch", "script"); err != nil {
			return err
		}
		w, h, m := d.pt(432), d.pt(648), d.pt(36)
		f, err := d.paper(w, h, image.Rect(m, m, w-m, h-m))
		if err != nil {
			return err
		}
		c := chapter{flow: f, name: name}
		if err := c.visit(body, d.normal(12), false); err != nil {
			return err
		}
		if err := c.flush(); err != nil {
			return err
		}
	}
	return nil
}

type chapter struct {
	*flow
	name         string
	runs         []run
	spacePending bool
	inCell       bool
}

func (c *chapter) flush() error {
	c.spacePending = false
	if len(c.runs) == 0 {
		return nil
	}
	if c.inCell {
		c.spacePending = true
		return nil
	}
	err := c.paragraph(c.runs, "", c.pt(6))
	c.runs = nil
	return err
}

func (c *chapter) visit(n *node, s style, pre bool) error {
	if n.attr("hidden") != "" || n.attr("aria-hidden") == "true" {
		return nil
	}
	block := false
	switch n.name {
	case "":
		if pre {
			c.runs = append(c.runs, run{style: s, text: n.text})
			return nil
		}
		t := strings.Join(strings.Fields(n.text), " ")
		if t != "" {
			if len(c.runs) > 0 && (c.spacePending || strings.TrimLeftFunc(n.text, unicode.IsSpace) != n.text) {
				t = " " + t
			}
			c.runs = append(c.runs, run{style: s, text: t})
		}
		c.spacePending = strings.TrimRightFunc(n.text, unicode.IsSpace) != n.text
		return nil
	case "img":
		name, err := resolve(c.name, n.attr("src"))
		if err != nil {
			return err
		}
		img, err := c.picture(name)
		if err != nil {
			return err
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		width, height := n.num("width", w), n.num("height", h)
		if n.attr("height") == "" {
			height = int(float64(h) * float64(width) / float64(w))
		}
		if n.attr("width") == "" {
			width = int(float64(w) * float64(height) / float64(h))
		}
		c.runs = append(c.runs, run{img: img, w: c.units(width, 96), h: c.units(height, 96)})
		return nil
	case "br":
		c.runs = append(c.runs, run{style: s, text: "\n"})
		return nil
	case "strong", "b", "th":
		s.bold = true
	case "em", "i", "cite":
		s.italic = true
	case "u":
		s.underline = true
	case "a":
		if n.attr("href") != "" {
			s.ink = rgb("1755A4", s.ink)
			s.underline = true
		}
	case "h1", "h2", "h3", "h4", "h5", "h6":
		block = true
		s.bold = true
		s.size = c.pt(24 - 2*int(n.name[1]-'1'))
	case "p", "div", "section", "article", "blockquote", "header", "footer", "li", "aside", "figure", "figcaption", "dt", "dd", "address", "caption":
		block = true
	case "pre":
		block = true
		pre = true
	case "table":
		if c.inCell {
			return fmt.Errorf("nested EPUB table is unsupported")
		}
		if err := c.flush(); err != nil {
			return err
		}
		return c.table(n, s)
	case "style", "title":
		return nil
	}
	if block {
		if err := c.flush(); err != nil {
			return err
		}
	}
	if n.name == "li" {
		c.runs = append(c.runs, run{style: s, text: "• "})
	}
	for _, child := range n.children {
		if err := c.visit(child, s, pre); err != nil {
			return err
		}
	}
	if block {
		return c.flush()
	}
	return nil
}
func (c *chapter) table(n *node, s style) error {
	for _, r := range n.children {
		switch r.name {
		case "thead", "tbody", "tfoot":
			if err := c.table(r, s); err != nil {
				return err
			}
		case "caption":
			if err := c.visit(r, s, false); err != nil {
				return err
			}
		case "tr":
			var cells []cell
			for _, td := range r.children {
				if td.name == "" {
					continue
				}
				if td.name != "td" && td.name != "th" || td.num("colspan", 1) != 1 || td.num("rowspan", 1) != 1 {
					return fmt.Errorf("unsupported EPUB table cell")
				}
				sub := chapter{flow: c.flow, name: c.name, inCell: true}
				if err := sub.visit(td, s, false); err != nil {
					return err
				}
				cells = append(cells, cell{runs: sub.runs})
			}
			if err := c.row(cells, c.pt(18)); err != nil {
				return err
			}
		case "", "colgroup", "col":
		default:
			return fmt.Errorf("unsupported EPUB table element %q", r.name)
		}
	}
	return nil
}
