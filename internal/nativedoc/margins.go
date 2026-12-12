package nativedoc

import "fmt"

type marginBand struct {
	lines    []line
	y, bytes int
}

// Lay out each static header/footer once. Reserve the body margins and
// charge the same drawing and text budgets on every repeat.
func (f *flow) wordBand(name, key string, dist int) (marginBand, error) {
	b := marginBand{y: dist}
	space := f.area.Min.Y - dist
	rootName := "hdr"
	if key == "footer" {
		space = f.h - f.area.Max.Y - dist
		rootName = "ftr"
	}
	root, err := f.xml(name, rootName)
	if err != nil {
		return b, err
	}
	if err = checkWordContent(root); err != nil {
		return b, err
	}
	rels, err := f.rels(name)
	if err != nil {
		return b, err
	}
	height := 0
	start := f.textLeft
	for _, n := range root.children {
		switch n.name {
		case "", "bookmarkStart", "bookmarkEnd", "proofErr":
			continue
		case "p":
		default:
			return b, fmt.Errorf("unsupported Word %s element %q", key, n.name)
		}
		p, err := f.wordParagraph(n, rels, 0)
		if err != nil {
			return b, err
		}
		if p.pageBefore {
			return b, fmt.Errorf("page break in %s", key)
		}
		ls, err := p.lines(f.document, f.area.Dx(), space)
		if err != nil {
			return b, err
		}
		if len(ls) == 0 {
			ls = []line{{ascent: f.pt(12), before: p.before, after: p.after}}
		}
		for _, l := range ls {
			if l.pageBreak {
				return b, fmt.Errorf("page break in %s", key)
			}
			height += l.advance()
		}
		b.lines = append(b.lines, ls...)
	}
	if height > space || dist < 0 {
		return b, fmt.Errorf("Word %s exceeds page margin", key)
	}
	b.bytes = start - f.textLeft
	if key == "footer" {
		b.y = f.h - dist - height
	}
	return b, nil
}

func (f *flow) wordMargins(sect *node, links relationships) error {
	mar := sect.child("pgMar")
	bands := [2]map[string]marginBand{{}, {}}
	even := false
	for side, key := range []string{"header", "footer"} {
		for _, ref := range sect.all(key + "Reference") {
			typ := ref.attr("type")
			if typ == "" {
				typ = "default"
			}
			if typ != "default" && typ != "first" && typ != "even" {
				return fmt.Errorf("invalid Word %s type", key)
			}
			if _, ok := bands[side][typ]; ok {
				return fmt.Errorf("duplicate Word %s", key)
			}
			b, err := f.wordBand(links.byID[ref.relID()], key, f.units(mar.num(key, 720), 1440))
			if err != nil {
				return err
			}
			bands[side][typ] = b
		}
	}
	if len(bands[0])+len(bands[1]) == 0 {
		return nil
	}
	settings := links.byType["settings"]
	if settings == "" && f.files["word/settings.xml"] != nil {
		settings = "word/settings.xml"
	}
	if settings != "" {
		root, err := f.xml(settings, "settings")
		if err != nil {
			return err
		}
		even = toggle(root.child("evenAndOddHeaders"), false)
	}
	first := toggle(sect.child("titlePg"), false)
	f.decorate = func(dst *page) error {
		typ := "default"
		if first && len(f.pages) == 1 {
			typ = "first"
		} else if even && len(f.pages)%2 == 0 {
			typ = "even"
		}
		for _, variants := range bands {
			b := variants[typ]
			f.textLeft -= b.bytes
			if f.textLeft < 0 {
				return fmt.Errorf("repeated Word text limit exceeded")
			}
			y := b.y
			for _, l := range b.lines {
				if err := f.drawLine(dst, l, f.area.Min.X, y, f.area.Dx()); err != nil {
					return err
				}
				y += l.advance()
			}
		}
		return nil
	}
	return f.decorate(f.dst)
}
