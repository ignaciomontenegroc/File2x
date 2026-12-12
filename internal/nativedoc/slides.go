package nativedoc

import (
	"fmt"
	"image"
	"image/color"
	"math"
)

func (d *document) presentation() error {
	const name = "ppt/presentation.xml"
	pres, err := d.xml(name, "presentation")
	if err != nil {
		return err
	}
	links, err := d.rels(name)
	if err != nil {
		return err
	}
	theme := links.byType["theme"]
	if theme == "" && d.files["ppt/theme/theme1.xml"] != nil {
		theme = "ppt/theme/theme1.xml"
	}
	if err = d.loadTheme(theme); err != nil {
		return err
	}
	size := pres.child("sldSz")
	w, h := d.units(size.num("cx", 9144000), 914400), d.units(size.num("cy", 6858000), 914400)
	for _, id := range pres.child("sldIdLst").all("sldId") {
		name := links.byID[id.relID()]
		slide, err := d.xml(name, "sld")
		if err != nil {
			return err
		}
		if slide.attr("show") == "0" || slide.attr("show") == "false" {
			continue
		}
		if err := slide.reject("cxnSp", "oleObj", "chart", "relIds", "AlternateContent", "videoFile", "audioFile", "custGeom", "contentPart", "timing", "oMath", "buBlip", "buAutoNum"); err != nil {
			return err
		}
		rels, err := d.rels(name)
		if err != nil {
			return err
		}
		dst, err := d.page(w, h)
		if err != nil {
			return err
		}
		cs := slide.child("cSld")
		tree := cs.child("spTree")
		if tree == nil {
			return fmt.Errorf("missing slide shape tree")
		}
		bg := cs.child("bg")
		if bg.find("blip") != nil {
			if err := checkPicture(bg); err != nil {
				return err
			}
			img, err := d.picture(rels.byID[bg.find("blip").attr("embed")])
			if err != nil {
				return err
			}
			if err = d.paint(dst, dst.Bounds(), img); err != nil {
				return err
			}
		} else if col := d.solid(bg.child("bgPr")); col.A != 0 {
			fill(dst, dst.Bounds(), col)
		} else if col := d.drawingColor(bg.child("bgRef")); col.A != 0 {
			fill(dst, dst.Bounds(), col)
		}
		var placeholders map[int]*node
		if name := rels.byType["slideLayout"]; name != "" && tree.find("ph") != nil {
			layout, err := d.xml(name, "sldLayout")
			if err != nil {
				return err
			}
			placeholders = map[int]*node{}
			for _, placeholder := range layout.find("spTree").all("sp") {
				if p := placeholder.find("ph"); p != nil {
					placeholders[p.num("idx", 0)] = placeholder
				}
			}
		}
		if err = d.shapeTree(dst, tree, rels, placeholders, slideTransform{sx: 1.0 / 1270, sy: 1.0 / 1270}); err != nil {
			return err
		}
	}
	return nil
}

// Group offsets and child coordinate spaces are in EMUs. Keep the transform
// unrounded through nested groups and round only the final rectangle edges.
type slideTransform struct{ x, y, sx, sy float64 }

func (t slideTransform) point(x, y int) image.Point {
	return image.Pt(int(math.Round(t.x+float64(x)*t.sx)), int(math.Round(t.y+float64(y)*t.sy)))
}
func (d *document) shapeTree(dst *page, tree *node, rels relationships, placeholders map[int]*node, t slideTransform) error {
	w, h := dst.bounds.Dx(), dst.bounds.Dy()
	for _, shape := range tree.children {
		switch shape.name {
		case "", "nvGrpSpPr", "grpSpPr", "extLst":
			continue
		case "sp", "pic", "graphicFrame", "grpSp":
		default:
			return fmt.Errorf("unsupported slide element %q", shape.name)
		}
		properties := shape.child("nvGrpSpPr").child("cNvPr")
		if shape.name != "grpSp" {
			properties = shape.find("cNvPr")
		}
		if enabled(properties.attr("hidden")) {
			continue
		}
		xfrm := shape.child("xfrm")
		if xfrm == nil {
			xfrm = shape.child("spPr").child("xfrm")
		}
		var ph, inherited *node
		if shape.name == "grpSp" {
			xfrm = shape.child("grpSpPr").child("xfrm")
		} else if ph = shape.find("ph"); ph != nil {
			inherited = placeholders[ph.num("idx", 0)]
			if xfrm == nil {
				xfrm = inherited.find("xfrm")
			}
		}
		if xfrm.num("rot", 0) != 0 || enabled(xfrm.attr("flipV")) || enabled(xfrm.attr("flipH")) {
			return fmt.Errorf("unsupported slide transform")
		}
		off, ext := xfrm.child("off"), xfrm.child("ext")
		x, y := off.num("x", 0), off.num("y", 0)
		dx, dy := ext.num("cx", 0), ext.num("cy", 0)
		var box image.Rectangle
		if shape.name == "grpSp" {
			childOff, childExt := xfrm.child("chOff"), xfrm.child("chExt")
			cx, cy := childExt.num("cx", 0), childExt.num("cy", 0)
			if dx <= 0 || dy <= 0 || cx <= 0 || cy <= 0 {
				return fmt.Errorf("invalid slide group bounds")
			}
			sx, sy := t.sx*float64(dx)/float64(cx), t.sy*float64(dy)/float64(cy)
			group := slideTransform{t.x + t.sx*float64(x) - sx*float64(childOff.num("x", 0)), t.y + t.sy*float64(y) - sy*float64(childOff.num("y", 0)), sx, sy}
			if sx > 1e6 || sy > 1e6 || sx < 1e-12 || sy < 1e-12 {
				return fmt.Errorf("excessive slide group scaling")
			}
			if err := d.shapeTree(dst, shape, rels, placeholders, group); err != nil {
				return err
			}
			continue
		} else if xfrm != nil {
			box = image.Rectangle{Min: t.point(x, y), Max: t.point(x+dx, y+dy)}
		} else if ph != nil && tree.name == "spTree" {
			switch ph.attr("type") {
			case "title", "ctrTitle":
				box = image.Rect(w/20, h/20, 19*w/20, h/4)
			case "subTitle":
				box = image.Rect(w/10, h/2, 9*w/10, 4*h/5)
			default:
				box = image.Rect(w/16, h/4, 15*w/16, 19*h/20)
			}
		} else {
			return fmt.Errorf("missing slide shape position")
		}
		if box.Empty() || !box.In(dst.Bounds()) {
			return fmt.Errorf("slide shape outside page")
		}
		if err := d.shape(dst, shape, inherited, box, rels); err != nil {
			return err
		}
	}
	return nil
}

func checkPicture(n *node) error {
	if crop := n.find("srcRect"); crop != nil && len(crop.attrs) != 0 {
		return fmt.Errorf("cropped pictures are unsupported")
	}
	if x := n.find("xfrm"); x.num("rot", 0) != 0 || enabled(x.attr("flipV")) || enabled(x.attr("flipH")) {
		return fmt.Errorf("transformed pictures are unsupported")
	}
	return n.reject("tile", "svgBlip", "duotone", "grayscl", "alphaModFix")
}

func (d *document) shape(dst *page, n, inherited *node, box image.Rectangle, links relationships) error {
	if n.name == "pic" {
		if err := checkPicture(n); err != nil {
			return err
		}
		img, err := d.picture(links.byID[n.find("blip").attr("embed")])
		if err != nil {
			return err
		}
		return d.paint(dst, box, img)
	}
	f := &flow{document: d, dst: dst, area: box, y: box.Min.Y}
	if n.name == "graphicFrame" {
		if table := n.find("tbl"); table != nil {
			return f.officeTable(table, links)
		}
		return fmt.Errorf("unsupported slide graphic")
	}
	props := n.child("spPr")
	geom := props.child("prstGeom").attr("prst")
	if geom != "" && geom != "rect" && geom != "roundRect" {
		return fmt.Errorf("unsupported slide geometry %q", geom)
	}
	if err := props.reject("blipFill", "gradFill", "pattFill"); err != nil {
		return err
	}
	bg := d.solid(props)
	if bg.A == 0 && props.child("noFill") == nil {
		ref := n.child("style").child("fillRef")
		if ref.num("idx", 0) > 0 {
			bg = d.drawingColor(ref)
		} else if ref == nil {
			bg = d.solid(inherited.child("spPr"))
		}
	}
	if bg.A != 0 {
		if err := d.charge(); err != nil {
			return err
		}
		fill(dst, box, bg)
		dst.visible = true
	}
	body := n.child("txBody")
	if body.find("t") == nil {
		if bg.A == 0 && n.find("ph") == nil {
			return fmt.Errorf("unsupported non-text slide shape")
		}
		return nil
	}
	if vert := body.child("bodyPr").attr("vert"); vert != "" && vert != "horz" {
		return fmt.Errorf("unsupported vertical slide text")
	}
	pad := min(d.pt(3), box.Dx()/8, box.Dy()/8)
	bp := body.child("bodyPr")
	inheritedBody := inherited.child("txBody")
	inset := func(k string) int { return d.units(bp.num(k, inheritedBody.child("bodyPr").num(k, pad*1270)), 914400) }
	inner := image.Rectangle{Min: box.Min.Add(image.Pt(inset("lIns"), inset("tIns"))), Max: box.Max.Sub(image.Pt(inset("rIns"), inset("bIns")))}
	if inner.Empty() || !inner.In(box) {
		return fmt.Errorf("invalid slide text insets")
	}
	box = inner
	base := d.normal(18)
	if typ := n.find("ph").attr("type"); typ == "title" || typ == "ctrTitle" {
		base = d.normal(32)
		base.bold = true
	}
	if int(bg.R)+int(bg.G)+int(bg.B) < 340 && bg.A != 0 {
		base.ink = color.RGBA{255, 255, 255, 255}
	}
	if ink := d.drawingColor(n.child("style").child("fontRef")); ink.A != 0 {
		base.ink = ink
	}
	var lines []line
	height := 0
	for _, n := range body.all("p") {
		p, err := d.slideParagraph(n, body, inheritedBody, links, base)
		if err != nil {
			return err
		}
		ls, err := p.lines(d, box.Dx(), box.Dy())
		if err != nil {
			return err
		}
		for _, l := range ls {
			height += l.advance()
		}
		lines = append(lines, ls...)
	}
	if height > box.Dy() {
		return fmt.Errorf("slide text exceeds its box")
	}
	y := box.Min.Y
	anchor := bp.attr("anchor")
	if anchor == "" {
		anchor = inheritedBody.child("bodyPr").attr("anchor")
	}
	switch anchor {
	case "ctr":
		y += (box.Dy() - height) / 2
	case "b":
		y += box.Dy() - height
	}
	for _, l := range lines {
		if err := d.drawLine(dst, l, box.Min.X, y, box.Dx()); err != nil {
			return err
		}
		y += l.advance()
	}
	return nil
}

func (d *document) slideParagraph(n, body, inherited *node, links relationships, base style) (paragraph, error) {
	pr := n.child("pPr")
	level := fmt.Sprintf("lvl%dpPr", pr.num("lvl", 0)+1)
	var p paragraph
	for _, s := range []*node{inherited.child("lstStyle").child(level), body.child("lstStyle").child(level), pr} {
		base = d.textStyle(s.child("defRPr"), base)
		if a := s.attr("algn"); a != "" {
			p.align = a
		}
		if s.attr("marL") != "" {
			p.left = d.units(s.num("marL", 0), 914400)
		}
		if s.attr("marR") != "" {
			p.right = d.units(s.num("marR", 0), 914400)
		}
		if s.attr("indent") != "" {
			p.first = d.units(s.num("indent", 0), 914400)
		}
		if b := s.child("spcBef").child("spcPts"); b != nil {
			p.before = max(0, d.units(b.num("val", 0), 7200))
		}
		if a := s.child("spcAft").child("spcPts"); a != nil {
			p.after = max(0, d.units(a.num("val", 0), 7200))
		}
		if l := s.child("lnSpc").child("spcPts"); l != nil {
			p.leading = max(0, d.units(l.num("val", 0), 7200))
		}
	}
	var err error
	p.runs, err = d.officeRuns(n, links, base)
	return p, err
}
