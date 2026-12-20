package nativeheic

import (
	"bytes"
	"image"
)

type layout struct {
	width, height, cols, rotation int
	tiles                         []picture
}

func (all items) references(data []byte) error {
	if data == nil {
		return nil
	}
	c := cursor{data: data}
	v := c.number(4)
	if v != 0 && v != 1<<24 {
		return errUnsupported
	}
	refs, err := boxes(c.data)
	if c.bad || err != nil {
		return errInvalid
	}
	n := 2 + 2*int(v>>24)
	for _, ref := range refs {
		b := cursor{data: ref.body}
		it := all[b.number(n)]
		count := b.number(2)
		if it == nil || count == 0 || count > uint64(len(all)) {
			return errInvalid
		}
		switch ref.kind {
		case "auxl":
			// Render only the SDR base image. Never silently drop alpha.
			if !bytes.Equal(it.props.one("auxC"), []byte("\x00\x00\x00\x00urn:com:apple:photo:2020:aux:hdrgainmap\x00")) {
				return errUnsupported
			}
		case "dimg":
			if it.kind != "grid" || len(it.inputs) > 0 {
				return errInvalid
			}
		case "cdsc", "thmb":
		default:
			return errUnsupported
		}
		for range count {
			id := b.number(n)
			if all[id] == nil {
				return errInvalid
			}
			if ref.kind == "dimg" {
				it.inputs = append(it.inputs, id)
			}
		}
		if !b.done() {
			return errInvalid
		}
	}
	return nil
}

func (all items) primary(id uint64) (layout, error) {
	var out layout
	it := all[id]
	if it == nil {
		return out, errInvalid
	}
	if it.kind == "hvc1" {
		if len(all) != 1 {
			return out, errUnsupported
		}
		var p picture
		if err := p.readProperties(it); err != nil {
			return out, err
		}
		return layout{p.width, p.height, 1, p.rotation, []picture{p}}, nil
	}
	if it.kind != "grid" {
		return out, errUnsupported
	}
	var grid picture
	if err := grid.readProperties(it); err != nil {
		return out, err
	}
	g := cursor{data: it.sample}
	if g.number(1) != 0 {
		return out, errUnsupported
	}
	flags := g.number(1)
	rows, cols := int(g.number(1))+1, int(g.number(1))+1
	n := 2 + 2*int(flags&1)
	w, h := int(g.number(n)), int(g.number(n))
	if flags > 1 || !g.done() || w != grid.w || h != grid.h || rows*cols != len(it.inputs) {
		return out, errInvalid
	}
	if grid.rotation != 0 && (w%2 != 0 || h%2 != 0) {
		return out, errUnsupported
	}
	out = layout{width: w, height: h, cols: cols, rotation: grid.rotation}
	seen := map[uint64]bool{}
	total := 0
	for _, tid := range it.inputs {
		tile := all[tid]
		if tile.kind != "hvc1" || seen[tid] {
			return out, errUnsupported
		}
		seen[tid] = true
		var p picture
		if err := p.readProperties(tile); err != nil {
			return out, err
		}
		total += len(p.sample)
		if total > maxFileSize || p.rotation != 0 || p.width%2 != 0 || p.height%2 != 0 {
			return out, errUnsupported
		}
		if len(out.tiles) == 0 {
			if (cols-1)*p.width >= w || cols*p.width < w || (rows-1)*p.height >= h || rows*p.height < h {
				return out, errDimensions
			}
		} else if p.width != out.tiles[0].width || p.height != out.tiles[0].height {
			return out, errDimensions
		}
		out.tiles = append(out.tiles, p)
	}
	return out, nil
}

func (l layout) bounds() image.Rectangle {
	if l.rotation%2 == 1 {
		return image.Rect(0, 0, l.height, l.width)
	}
	return image.Rect(0, 0, l.width, l.height)
}

// HEIF lists tiles in raster order. Clip the padded edges before applying
// the primary item's counterclockwise quarter turns.
func (l layout) place(dst, src *image.YCbCr, i int) {
	x0, y0 := i%l.cols*src.Rect.Dx(), i/l.cols*src.Rect.Dy()
	for y := y0; y < min(y0+src.Rect.Dy(), l.height); y++ {
		for x := x0; x < min(x0+src.Rect.Dx(), l.width); x++ {
			u, v := x, y
			switch l.rotation {
			case 1:
				u, v = y, l.width-1-x
			case 2:
				u, v = l.width-1-x, l.height-1-y
			case 3:
				u, v = l.height-1-y, x
			}
			c := src.YCbCrAt(x-x0, y-y0)
			dst.Y[dst.YOffset(u, v)] = c.Y
			j := dst.COffset(u, v)
			dst.Cb[j], dst.Cr[j] = c.Cb, c.Cr
		}
	}
}
