package nativedoc

import "image/color"

var themeNames = []string{"lt1", "dk1", "lt2", "dk2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"}

func (d *document) loadTheme(name string) error {
	d.theme = map[string]color.RGBA{}
	for i, hex := range []string{"FFFFFF", "000000", "E7E6E6", "44546A", "4472C4", "ED7D31", "A5A5A5", "FFC000", "5B9BD5", "70AD47", "0563C1", "954F72"} {
		d.theme[themeNames[i]] = rgb(hex, color.RGBA{})
	}
	if name == "" {
		return nil
	}
	root, err := d.xml(name, "theme")
	if err != nil {
		return err
	}
	scheme := root.child("themeElements").child("clrScheme")
	for _, k := range themeNames {
		n := scheme.child(k)
		d.theme[k] = rgb(n.child("srgbClr").attr("val"), rgb(n.child("sysClr").attr("lastClr"), d.theme[k]))
	}
	return nil
}

func (d *document) drawingColor(n *node) color.RGBA {
	key := n.child("schemeClr").attr("val")
	switch key {
	case "bg1":
		key = "lt1"
	case "bg2":
		key = "lt2"
	case "tx1":
		key = "dk1"
	case "tx2":
		key = "dk2"
	}
	return rgb(n.child("srgbClr").attr("val"), d.theme[key])
}
func (d *document) solid(n *node) color.RGBA { return d.drawingColor(n.child("solidFill")) }
