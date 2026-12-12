package nativedoc

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

type workbook struct {
	*document
	strings              []string
	styles, fonts, fills []*node
	date1904             bool
	formats              map[int]string
	borders              []*node
}

func (d *document) workbook() error {
	const name = "xl/workbook.xml"
	book, err := d.xml(name, "workbook")
	if err != nil {
		return err
	}
	links, err := d.rels(name)
	if err != nil {
		return err
	}
	wb := workbook{document: d, date1904: enabled(book.child("workbookPr").attr("date1904"))}
	theme := links.byType["theme"]
	if theme == "" && d.files["xl/theme/theme1.xml"] != nil {
		theme = "xl/theme/theme1.xml"
	}
	if err = d.loadTheme(theme); err != nil {
		return err
	}
	if p := links.byType["sharedStrings"]; p != "" || d.files["xl/sharedStrings.xml"] != nil {
		if p == "" {
			p = "xl/sharedStrings.xml"
		}
		sst, err := d.xml(p, "sst")
		if err != nil {
			return err
		}
		for _, si := range sst.all("si") {
			wb.strings = append(wb.strings, richString(si))
		}
	}
	if p := links.byType["styles"]; p != "" || d.files["xl/styles.xml"] != nil {
		if p == "" {
			p = "xl/styles.xml"
		}
		styles, err := d.xml(p, "styleSheet")
		if err != nil {
			return err
		}
		wb.styles = styles.child("cellXfs").all("xf")
		wb.fonts = styles.child("fonts").all("font")
		wb.fills = styles.child("fills").all("fill")
		wb.borders = styles.child("borders").all("border")
		wb.formats = map[int]string{}
		for _, fmtNode := range styles.child("numFmts").all("numFmt") {
			id := fmtNode.num("numFmtId", -1)
			if _, ok := wb.formats[id]; ok || id < 0 {
				return fmt.Errorf("invalid number format ID %d", id)
			}
			wb.formats[id] = fmtNode.attr("formatCode")
		}
	}
	for _, sheet := range book.child("sheets").all("sheet") {
		if state := sheet.attr("state"); state == "hidden" || state == "veryHidden" {
			continue
		}
		name := links.byID[sheet.relID()]
		root, err := d.xml(name, "worksheet")
		if err != nil {
			return err
		}
		if err = wb.sheet(sheet.attr("name"), root); err != nil {
			return fmt.Errorf("sheet %q: %w", sheet.attr("name"), err)
		}
	}
	return nil
}
func richString(n *node) string {
	var b strings.Builder
	for _, part := range n.children {
		switch part.name {
		case "t":
			b.WriteString(part.value())
		case "r":
			b.WriteString(part.child("t").value())
		}
	}
	return b.String()
}
func (wb *workbook) sheetColor(n *node, def color.RGBA) color.RGBA {
	if i := n.num("theme", -1); i >= 0 && i < len(themeNames) {
		def = wb.theme[themeNames[i]]
	}
	return rgb(n.attr("rgb"), def)
}
func (wb *workbook) cell(n *node, defaultStyle int) (cell, error) {
	c := cell{vertical: "bottom"}
	s := wb.normal(10)
	index := n.num("s", defaultStyle)
	var xf *node
	if index < 0 || index >= len(wb.styles) && index != 0 {
		return c, fmt.Errorf("invalid cell style %d", index)
	}
	if len(wb.styles) > 0 {
		xf = wb.styles[index]
	}
	for _, property := range []struct {
		name  string
		count int
	}{{"fontId", len(wb.fonts)}, {"fillId", len(wb.fills)}, {"borderId", len(wb.borders)}} {
		i := xf.num(property.name, 0)
		if i < 0 || i != 0 && i >= property.count {
			return c, fmt.Errorf("invalid cell %s %d", property.name, i)
		}
	}
	if len(wb.fonts) > 0 {
		f := wb.fonts[xf.num("fontId", 0)]
		s.bold = toggle(f.child("b"), false)
		s.italic = toggle(f.child("i"), false)
		s.underline = f.child("u") != nil && f.child("u").attr("val") != "none"
		size, err := sheetDimension(f.child("sz"), "val", 10, 512)
		if err != nil {
			return c, err
		}
		s.size = int(math.Round(size * 10))
		s.ink = wb.sheetColor(f.child("color"), s.ink)
	}
	if len(wb.fills) > 0 {
		fill := wb.fills[xf.num("fillId", 0)].child("patternFill")
		if fill.attr("patternType") != "none" {
			c.bg = wb.sheetColor(fill.child("fgColor"), c.bg)
		}
	}
	if len(wb.borders) > 0 {
		b := wb.borders[xf.num("borderId", 0)]
		for i, key := range []string{"left", "right", "top", "bottom"} {
			edge := b.child(key)
			width := 6
			switch edge.attr("style") {
			case "", "none":
				continue
			case "medium", "mediumDashed", "mediumDashDot":
				width = 12
			case "thick", "double":
				width = 20
			}
			c.edges[i] = border{width, wb.sheetColor(edge.child("color"), color.RGBA{A: 255})}
		}
	}
	alignment := xf.child("alignment")
	c.align = alignment.attr("horizontal")
	if c.align == "general" {
		c.align = ""
	}
	if v := alignment.attr("vertical"); v != "" {
		c.vertical = v
	}
	if alignment.num("textRotation", 0) != 0 {
		return c, fmt.Errorf("rotated spreadsheet text is unsupported")
	}
	v := n.child("v").value()
	if n.child("f") != nil && v == "" {
		return c, fmt.Errorf("formula lacks cached result at %s", n.attr("r"))
	}
	switch n.attr("t") {
	case "s":
		i, err := strconv.Atoi(v)
		if err != nil || i < 0 || i >= len(wb.strings) {
			return c, fmt.Errorf("invalid shared string index %q", v)
		}
		v = wb.strings[i]
	case "inlineStr":
		if n.child("is") == nil {
			return c, fmt.Errorf("missing inline string")
		}
		v = richString(n.child("is"))
	case "b":
		switch v {
		case "1", "true":
			v = "TRUE"
		case "0", "false":
			v = "FALSE"
		default:
			return c, fmt.Errorf("invalid boolean %q", v)
		}
	case "", "n":
		if v != "" {
			x, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
				return c, fmt.Errorf("invalid numeric cell %q", v)
			}
			if c.align == "" {
				c.align = "right"
			}
			v, err = wb.number(&s, xf.num("numFmtId", 0), v, x)
			if err != nil {
				return c, err
			}
		}
	case "str", "e", "d":
	default:
		return c, fmt.Errorf("unsupported spreadsheet cell type %q", n.attr("t"))
	}
	c.runs = []run{{style: s, text: v}}
	return c, nil
}

func cellAddress(ref string) (int, int, error) {
	col, i := 0, 0
	for i < len(ref) && i < 3 && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = 26*col + int(ref[i]-'A') + 1
		i++
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || col < 1 || col > 16384 || row < 1 || row > 1048576 {
		return 0, 0, fmt.Errorf("invalid cell address %q", ref)
	}
	return col, row, nil
}

type sheetRow struct {
	cells  map[int]cell
	height int
}

func (wb *workbook) sheet(title string, root *node) error {
	if err := root.reject("drawing", "legacyDrawing", "oleObjects", "mergeCell", "picture", "control", "pivotTableParts", "AlternateContent"); err != nil {
		return err
	}
	data := root.child("sheetData")
	if data == nil {
		return fmt.Errorf("missing worksheet data")
	}
	widths := make([]int, 16385)
	colStyles := make([]int, 16385)
	defaults := root.child("sheetFormatPr")
	defWidth, err := sheetDimension(defaults, "defaultColWidth", 0, 255)
	if err != nil {
		return err
	}
	defHeight, err := sheetDimension(defaults, "defaultRowHeight", 18, 409)
	if err != nil {
		return err
	}
	columnWork := 100000
	for _, col := range root.child("cols").all("col") {
		a, b := col.num("min", 0), col.num("max", 0)
		if a < 1 || b < a || b > 16384 || b-a+1 > columnWork {
			return fmt.Errorf("invalid or excessive column range")
		}
		columnWork -= b - a + 1
		v, err := sheetDimension(col, "width", defWidth, 255)
		if err != nil {
			return err
		}
		width := sheetWidth(v)
		if enabled(col.attr("hidden")) || v == 0 && col.attr("width") != "" {
			width = -1
		}
		for i := a; i <= b; i++ {
			widths[i] = width
			colStyles[i] = col.num("style", 0)
		}
	}
	rows := []sheetRow{}
	lastRow, first, last := 0, 16385, 0
	for _, row := range data.all("row") {
		rowNum := row.num("r", lastRow+1)
		if rowNum <= lastRow || rowNum > 1048576 {
			return fmt.Errorf("invalid row order")
		}
		lastRow = rowNum
		if enabled(row.attr("hidden")) {
			continue
		}
		ht, err := sheetDimension(row, "ht", defHeight, 409)
		if err != nil {
			return err
		}
		rec := sheetRow{cells: map[int]cell{}, height: int(math.Round(ht * 10))}
		prev := 0
		for _, n := range row.all("c") {
			col := prev + 1
			if ref := n.attr("r"); ref != "" {
				x, y, err := cellAddress(ref)
				if err != nil {
					return err
				}
				if y != rowNum {
					return fmt.Errorf("mismatched row at %s", ref)
				}
				col = x
			}
			if col <= prev || col > 16384 {
				return fmt.Errorf("invalid cell order")
			}
			prev = col
			if widths[col] < 0 {
				continue
			}
			styleIndex := colStyles[col]
			if enabled(row.attr("customFormat")) {
				styleIndex = row.num("s", styleIndex)
			}
			c, err := wb.cell(n, styleIndex)
			if err != nil {
				return err
			}
			if c.runs[0].text == "" && c.bg.A == 0 && c.edges == [4]border{} {
				continue
			}
			first = min(first, col)
			last = max(last, col)
			rec.cells[col] = c
		}
		if len(rec.cells) > 0 {
			rows = append(rows, rec)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if last-first+1 > 256 || len(rows) > 100000/(last-first+1) {
		return fmt.Errorf("worksheet grid limit exceeded")
	}
	w, h, m := wb.pt(612), wb.pt(792), wb.pt(30)
	if last-first >= 6 || root.child("pageSetup").attr("orientation") == "landscape" {
		w, h = h, w
	}
	area := image.Rect(m, m, w-m, h-m)
	for start := first; start <= last; {
		end, total := start, 0
		for ; end <= last; end++ {
			if widths[end] < 0 {
				continue
			}
			if widths[end] == 0 {
				widths[end] = sheetWidth(defWidth)
			}
			widths[end] = min(widths[end], area.Dx())
			if total+widths[end] > area.Dx() {
				break
			}
			total += widths[end]
		}
		f, err := wb.paper(w, h, area)
		if err != nil {
			return err
		}
		if title != "" {
			s := wb.normal(14)
			s.bold = true
			if err = f.paragraph([]run{{style: s, text: title}}, "", wb.pt(8)); err != nil {
				return err
			}
		}
		for _, row := range rows {
			var cells []cell
			for i := start; i < end; i++ {
				if widths[i] < 0 {
					continue
				}
				c := row.cells[i]
				c.width = widths[i]
				cells = append(cells, c)
			}
			if err := f.row(cells, row.height); err != nil {
				return err
			}
		}
		start = end
	}
	return nil
}

func sheetDimension(n *node, key string, def, limit float64) (float64, error) {
	if n.attr(key) == "" {
		return def, nil
	}
	v, err := strconv.ParseFloat(n.attr(key), 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > limit {
		return 0, fmt.Errorf("invalid spreadsheet %s", key)
	}
	return v, nil
}

// Approximate Excel's maximum digit width at 96 dpi with seven pixels.
// Keep the existing default when the workbook does not specify one.
func sheetWidth(v float64) int {
	if v == 0 {
		return 800
	}
	return max(100, int(math.Round(v*7*7.5)))
}
