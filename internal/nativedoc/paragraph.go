package nativedoc

import (
	"fmt"
	"strings"
)

// Paragraph dimensions are tenths of a point. Negative first offsets produce
// hanging indents. A negative leading value specifies a multiple in 240ths.
type paragraph struct {
	runs                                       []run
	align                                      string
	left, right, first, before, after, leading int
	pageBefore                                 bool
}

func (p paragraph) lines(d *document, width, height int) ([]line, error) {
	if p.left < 0 || p.right < 0 || p.left+p.first < 0 {
		return nil, fmt.Errorf("paragraph indentation outside its box")
	}
	lines, err := d.wrap(p.runs, width-p.left-p.right, height, p.align, p.first)
	if err != nil {
		return nil, err
	}
	for i := range lines {
		l := &lines[i]
		if l.pageBreak {
			continue
		}
		l.left, l.right = p.left, p.right
		if i == 0 {
			l.left += p.first
			l.before = p.before
		}
		if p.leading < 0 {
			l.after = max(0, int(int64(l.height())*int64(-p.leading)/240)-l.height())
		} else if i+1 < len(lines) {
			l.after = max(0, p.leading-l.height())
		}
		if i == len(lines)-1 {
			l.after += p.after
		}
	}
	return lines, nil
}

type wordStyle struct {
	paragraph
	text style
}

func (d *document) wordProperties(s wordStyle, p, pr *node) wordStyle {
	if a := p.child("jc").attr("val"); a != "" {
		s.align = a
	}
	s.pageBefore = toggle(p.child("pageBreakBefore"), s.pageBefore)
	ind := p.child("ind")
	twips := func(n *node, key string, prev int) int {
		if n.attr(key) == "" {
			return prev
		}
		return d.units(n.num(key, 0), 1440)
	}
	s.left = twips(ind, "start", twips(ind, "left", s.left))
	s.right = twips(ind, "end", twips(ind, "right", s.right))
	s.first = twips(ind, "firstLine", s.first)
	if ind.attr("hanging") != "" {
		s.first = -twips(ind, "hanging", 0)
	}
	sp := p.child("spacing")
	s.before = max(0, twips(sp, "before", s.before))
	s.after = max(0, twips(sp, "after", s.after))
	if sp.attr("line") != "" {
		if rule := sp.attr("lineRule"); rule == "" || rule == "auto" {
			s.leading = -min(24000, max(0, sp.num("line", 240)))
		} else {
			s.leading = max(0, twips(sp, "line", 0))
		}
	}
	s.text = d.textStyle(pr, s.text)
	return s
}

func (d *document) wordStyles(links relationships) error {
	name := links.byType["styles"]
	if name == "" {
		name = "word/styles.xml"
		if d.files[name] == nil {
			return nil
		}
	}
	root, err := d.xml(name, "styles")
	if err != nil {
		return err
	}
	defaults := root.child("docDefaults")
	base := d.wordProperties(wordStyle{text: d.normal(11)}, defaults.child("pPrDefault").child("pPr"), defaults.child("rPrDefault").child("rPr"))
	d.paragraphStyles = map[string]wordStyle{}
	raw := map[string]*node{}
	depths := map[string]int{}
	normal := ""
	for _, x := range root.all("style") {
		if typ := x.attr("type"); typ != "" && typ != "paragraph" {
			continue
		}
		key := x.attr("styleId")
		if key == "" || raw[key] != nil {
			return fmt.Errorf("invalid Word paragraph style")
		}
		raw[key] = x
		if enabled(x.attr("default")) {
			normal = key
		}
	}
	var resolveStyle func(string, int) (wordStyle, error)
	resolveStyle = func(key string, depth int) (wordStyle, error) {
		if depth+depths[key] > 32 {
			return base, fmt.Errorf("cyclic or excessive Word style inheritance")
		}
		if s, ok := d.paragraphStyles[key]; ok {
			return s, nil
		}
		x := raw[key]
		if x == nil {
			return base, nil
		}
		parentKey := x.child("basedOn").attr("val")
		parent, err := resolveStyle(parentKey, depth+1)
		if err != nil {
			return base, err
		}
		s := d.wordProperties(parent, x.child("pPr"), x.child("rPr"))
		depths[key] = depths[parentKey] + 1
		d.paragraphStyles[key] = s
		return s, nil
	}
	for key := range raw {
		if _, err := resolveStyle(key, 0); err != nil {
			return err
		}
	}
	d.paragraphStyles[""], err = resolveStyle(normal, 0)
	return err
}

func (d *document) wordParagraph(n *node, links relationships, gap int) (paragraph, error) {
	pr := n.child("pPr")
	key := pr.child("pStyle").attr("val")
	s, ok := d.paragraphStyles[key]
	if !ok {
		s, ok = d.paragraphStyles[""]
		if !ok {
			s.text = d.normal(11)
		}
		key = strings.ToLower(key)
		switch key {
		case "title":
			s.text.size = d.pt(26)
			s.text.bold = true
		case "subtitle":
			s.text.size = d.pt(16)
			s.text.italic = true
		default:
			if strings.HasPrefix(key, "heading") {
				s.text.size = d.pt(16)
				s.text.bold = true
				if key == "heading1" {
					s.text.size = d.pt(20)
				}
			}
		}
	}
	if d.paragraphStyles == nil {
		s.after = gap
	}
	s = d.wordProperties(s, pr, nil)
	var err error
	s.runs, err = d.officeRuns(n, links, s.text)
	return s.paragraph, err
}

// Direct run formatting can disable inherited emphasis as well as enable it.
func (d *document) textStyle(pr *node, s style) style {
	s.bold = toggle(pr.child("b"), s.bold)
	s.italic = toggle(pr.child("i"), s.italic)
	if pr.attr("b") != "" {
		s.bold = enabled(pr.attr("b"))
	}
	if pr.attr("i") != "" {
		s.italic = enabled(pr.attr("i"))
	}
	if u := pr.child("u"); u != nil {
		s.underline = u.attr("val") != "none" && u.attr("val") != "0"
	}
	if u := pr.attr("u"); u != "" {
		s.underline = u != "none"
	}
	if z := pr.child("sz"); z != nil {
		s.size = d.units(z.num("val", 22), 144)
	}
	if pr.attr("sz") != "" {
		s.size = d.units(pr.num("sz", 1800), 7200)
	}
	s.ink = rgb(pr.child("color").attr("val"), s.ink)
	if c := d.solid(pr); c.A != 0 {
		s.ink = c
	}
	if pr.child("hlinkClick") != nil {
		s.underline = true
		s.ink = rgb("1659A6", s.ink)
	}
	return s
}
