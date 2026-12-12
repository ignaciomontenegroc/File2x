package nativedoc

import (
	"fmt"
	"image"
)

func enabled(s string) bool { return s == "1" || s == "on" || s == "true" }
func toggle(n *node, previous bool) bool {
	if n == nil {
		return previous
	}
	value := n.attr("val")
	return value == "" || enabled(value)
}

func (d *document) word() error {
	const name = "word/document.xml"
	root, err := d.xml(name, "document")
	if err != nil {
		return err
	}
	body := root.child("body")
	if body == nil {
		return fmt.Errorf("missing Word body")
	}
	if err := checkWordContent(body); err != nil {
		return err
	}
	links, err := d.rels(name)
	if err != nil {
		return err
	}
	sect := body.child("sectPr")
	if sect.child("cols").num("num", 1) > 1 {
		return fmt.Errorf("multiple text columns are unsupported")
	}
	size, mar := sect.child("pgSz"), sect.child("pgMar")
	twips := func(n *node, key string, def int) int { return d.units(n.num(key, def), 1440) }
	w, h := twips(size, "w", 12240), twips(size, "h", 15840)
	area := image.Rectangle{Min: image.Pt(twips(mar, "left", 1440), twips(mar, "top", 1440)), Max: image.Pt(w-twips(mar, "right", 1440), h-twips(mar, "bottom", 1440))}
	f, err := d.paper(w, h, area)
	if err != nil {
		return err
	}
	if err = d.wordStyles(links); err != nil {
		return err
	}
	if err = f.wordMargins(sect, links); err != nil {
		return err
	}
	for _, n := range body.children {
		switch n.name {
		case "p":
			if n.child("pPr").child("sectPr") != nil {
				return fmt.Errorf("multiple Word sections are unsupported")
			}
			p, err := d.wordParagraph(n, links, d.pt(6))
			if err != nil {
				return err
			}
			if p.pageBefore && f.y > area.Min.Y {
				if err = f.next(); err != nil {
					return err
				}
			}
			ls, err := p.lines(d, area.Dx(), area.Dy())
			if err != nil {
				return err
			}
			if len(ls) == 0 {
				f.y += p.before + p.after
			}
			if err = f.drawParagraph(ls, 0); err != nil {
				return err
			}
		case "tbl":
			if err = f.officeTable(n, links); err != nil {
				return err
			}
			f.y += d.pt(6)
		case "", "sectPr", "bookmarkStart", "bookmarkEnd", "proofErr", "permStart", "permEnd":
		default:
			return fmt.Errorf("unsupported Word body element %q", n.name)
		}
	}
	return nil
}
func (d *document) officeRuns(n *node, links relationships, base style) ([]run, error) {
	var out []run
	var visit func(*node, style) error
	visit = func(x *node, s style) error {
		switch x.name {
		case "p":
			p := x.child("pPr")
			if p.child("numPr") != nil {
				out = append(out, run{style: s, text: "•  "})
			}
			if b := p.child("buChar"); b != nil {
				out = append(out, run{style: s, text: b.attr("char") + " "})
			}
		case "r", "fld":
			pr := x.child("rPr")
			if toggle(pr.child("vanish"), false) || toggle(pr.child("webHidden"), false) {
				return nil
			}
			s = d.textStyle(pr, s)
		case "hyperlink":
			s.underline = true
			s.ink = rgb("1659A6", s.ink)
		case "t":
			out = append(out, run{style: s, text: x.value()})
			return nil
		case "tab":
			out = append(out, run{style: s, text: "\t"})
			return nil
		case "br", "cr":
			if x.attr("type") == "page" {
				out = append(out, run{pageBreak: true})
			} else {
				out = append(out, run{style: s, text: "\n"})
			}
			return nil
		case "noBreakHyphen":
			out = append(out, run{style: s, text: "-"})
			return nil
		case "drawing":
			if err := checkPicture(x); err != nil {
				return err
			}
			img, err := d.picture(links.byID[x.find("blip").attr("embed")])
			if err != nil {
				return err
			}
			extent := x.find("extent")
			w, h := d.units(extent.num("cx", img.Bounds().Dx()*9525), 914400), d.units(extent.num("cy", img.Bounds().Dy()*9525), 914400)
			out = append(out, run{img: img, w: w, h: h})
			return nil
		case "rPr", "pPr", "del", "moveFrom", "instrText", "endParaRPr", "extLst":
			return nil
		}
		for _, child := range x.children {
			if err := visit(child, s); err != nil {
				return err
			}
		}
		return nil
	}
	err := visit(n, base)
	return out, err
}

func checkWordContent(n *node) error {
	return n.reject("altChunk", "object", "pict", "txbxContent", "oMath", "footnoteReference", "endnoteReference", "sym", "AlternateContent", "subDoc", "chart", "anchor", "vMerge", "hMerge", "sdt", "fldChar", "fldSimple", "instrText", "ruby", "textDirection")
}
