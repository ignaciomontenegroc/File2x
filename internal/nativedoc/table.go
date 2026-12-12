package nativedoc

import (
	"fmt"
	"image/color"
)

func (d *document) wordWidth(n *node, available int) (int, error) {
	v := n.num("w", 0)
	if v < 0 {
		return 0, fmt.Errorf("negative table width")
	}
	switch n.attr("type") {
	case "dxa", "":
		return d.units(v, 1440), nil
	case "auto", "nil":
		return 0, nil
	case "pct":
		if v > 5000 {
			return 0, fmt.Errorf("table percentage out of bounds")
		}
		return int(int64(v) * int64(available) / 5000), nil
	default:
		return 0, fmt.Errorf("unsupported table width units")
	}
}

func gridSpan(tc *node) int { return tc.child("tcPr").child("gridSpan").num("val", 1) }

// Compute shared column boundaries, rounding cumulative positions to avoid
// drifting borders. A Word cell can cover multiple adjacent grid columns.
func (f *flow) tableGrid(table, firstRow *node) ([]int, int, error) {
	props := table.child("tblPr")
	indent, err := f.wordWidth(props.child("tblInd"), f.area.Dx())
	if err != nil {
		return nil, 0, err
	}
	available := f.area.Dx() - indent
	if available <= 0 {
		return nil, 0, fmt.Errorf("table indent outside page")
	}
	width, err := f.wordWidth(props.child("tblW"), available)
	if err != nil {
		return nil, 0, err
	}
	var weights []int
	for _, g := range table.child("tblGrid").all("gridCol") {
		if len(weights) >= 256 {
			return nil, 0, fmt.Errorf("table grid limit exceeded")
		}
		v := g.num("w", 0)
		if f.w == 0 {
			v = f.units(v, 914400)
		} else {
			v = f.units(v, 1440)
		}
		if v <= 0 {
			return nil, 0, fmt.Errorf("invalid table column width")
		}
		weights = append(weights, v)
	}
	automatic := false
	if len(weights) == 0 {
		for _, tc := range firstRow.all("tc") {
			span := gridSpan(tc)
			if span <= 0 || span > 256-len(weights) {
				return nil, 0, fmt.Errorf("invalid table span")
			}
			v, err := f.wordWidth(tc.child("tcPr").child("tcW"), available)
			if err != nil {
				return nil, 0, err
			}
			if v == 0 {
				automatic = true
			}
			for range span {
				weights = append(weights, v/span)
			}
		}
	}
	if len(weights) == 0 {
		return nil, 0, fmt.Errorf("empty table row")
	}
	if automatic {
		for i := range weights {
			if weights[i] == 0 {
				weights[i] = available / len(weights)
			}
		}
	}
	var total int64
	for _, v := range weights {
		total += int64(v)
	}
	if total <= 0 {
		return nil, 0, fmt.Errorf("invalid table width")
	}
	if width == 0 {
		width = available
		if !automatic && f.w != 0 {
			width = int(min(total, int64(available)))
		}
	}
	width = min(width, available)
	switch props.child("jc").attr("val") {
	case "center":
		indent += (available - width) / 2
	case "right", "end":
		indent += available - width
	}
	grid := make([]int, len(weights)+1)
	var x int64
	for i, v := range weights {
		x += int64(v)
		grid[i+1] = int((x*int64(width) + total/2) / total)
		if grid[i+1] <= grid[i] {
			return nil, 0, fmt.Errorf("table column too narrow")
		}
	}
	return grid, indent, nil
}

func (f *flow) officeTable(table *node, links relationships) error {
	rows := table.all("tr")
	if len(rows) == 0 {
		return fmt.Errorf("empty table")
	}
	grid, indent, err := f.tableGrid(table, rows[0])
	if err != nil {
		return err
	}
	// A copy keeps the original margins for the page header and footer.
	t := *f
	t.area.Min.X += indent
	for _, row := range rows {
		var cells []cell
		col := 0
		for _, tc := range row.all("tc") {
			if tc.find("tbl") != nil || tc.num("gridSpan", 1) != 1 || tc.num("rowSpan", 1) != 1 || enabled(tc.attr("hMerge")) || enabled(tc.attr("vMerge")) {
				return fmt.Errorf("unsupported nested table or cell merge")
			}
			span := gridSpan(tc)
			if span < 1 || span >= len(grid)-col {
				return fmt.Errorf("cell span exceeds table grid")
			}
			pr := tc.child("tcPr")
			c := cell{width: grid[col+span] - grid[col], vertical: pr.child("vAlign").attr("val")}
			col += span
			c.bg = rgb(pr.child("shd").attr("fill"), color.RGBA{})
			body := tc
			if f.w == 0 {
				body = tc.child("txBody")
				if body == nil {
					return fmt.Errorf("missing slide table text body")
				}
				c.bg = f.solid(pr)
				c.vertical = pr.attr("anchor")
			}
			for _, n := range body.children {
				switch n.name {
				case "", "tcPr", "bodyPr", "lstStyle", "bookmarkStart", "bookmarkEnd", "proofErr", "extLst":
					continue
				case "p":
				default:
					return fmt.Errorf("unsupported table cell element %q", n.name)
				}
				var p paragraph
				if f.w == 0 {
					p, err = f.slideParagraph(n, body, nil, links, f.normal(11))
				} else {
					p, err = f.wordParagraph(n, links, 0)
				}
				if err != nil {
					return err
				}
				if p.pageBefore {
					return fmt.Errorf("unsupported table page break")
				}
				c.paragraphs = append(c.paragraphs, p)
			}
			cells = append(cells, c)
		}
		if col != len(grid)-1 {
			return fmt.Errorf("row does not cover table grid")
		}
		h := f.units(row.child("trPr").child("trHeight").num("val", 0), 1440)
		if f.w == 0 {
			h = f.units(row.num("h", 0), 914400)
		}
		if err := t.row(cells, max(f.pt(16), h)); err != nil {
			return err
		}
	}
	f.dst, f.y = t.dst, t.y
	return nil
}
