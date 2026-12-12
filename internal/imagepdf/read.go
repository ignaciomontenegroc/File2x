package imagepdf

import (
	"context"
	"fmt"
	"image"
	"math"
)

// Probe validates the whole image PDF and returns the number of pages.
func Probe(ctx context.Context, path string) (pages int, err error) {
	pages, _, _, err = readDocument(ctx, path, 0, 0, false)
	return pages, err
}

// Decode extracts the native pixels and rounded physical DPI of a one-based
// page. All pages must be supported and valid, even when only one is returned.
func Decode(ctx context.Context, path string, page int) (img image.Image, dpi int, err error) {
	if page < 1 {
		return nil, 0, fmt.Errorf("%w: page must be a positive one-based index", ErrInvalid)
	}
	_, img, dpi, err = readDocument(ctx, path, page, 0, false)
	return img, dpi, err
}

type pageProperties struct {
	mediaBox, cropBox, resources any
	rotation                     any
}

type pageReader struct {
	doc                  *pdfDocument
	seen                 map[ref]bool
	target               int
	pages                int
	total                int64
	decoded              image.Image
	dpi                  int
	renderDPI            int // zero selects the lossless extraction path
	transparent          bool
	programBytes, glyphs int
	curveSteps           int
}

func readDocument(ctx context.Context, path string, target, renderDPI int, transparent bool) (int, image.Image, int, error) {
	doc, trailer, err := openPDF(ctx, path)
	if err != nil {
		return 0, nil, 0, err
	}
	doc.rendering = renderDPI != 0
	root, ok := trailer["Root"].(ref)
	if !ok {
		return 0, nil, 0, ErrInvalid
	}
	catalog, ok := doc.resolve(root).(dict)
	if !ok || catalog["Type"] != name("Catalog") {
		return 0, nil, 0, ErrInvalid
	}
	keys := []name{"Type", "Pages", "Version", "Lang", "Metadata", "PageLayout", "PageMode", "ViewerPreferences"}
	if renderDPI != 0 {
		// An initial view (destination array) has no effect on the printed
		// page. Action dictionaries, including scripts, remain unsupported.
		if dest, ok := doc.resolve(catalog["OpenAction"]).(array); ok && len(dest) >= 2 {
			if _, ok := dest[0].(ref); !ok {
				return 0, nil, 0, ErrUnsupported
			}
			switch dest[1] {
			case name("Fit"), name("FitH"), name("FitV"), name("FitB"), name("FitBH"), name("FitBV"), name("FitR"), name("XYZ"):
			default:
				return 0, nil, 0, ErrUnsupported
			}
			keys = append(keys, "OpenAction")
		}
	}
	if err := allow(catalog, keys...); err != nil {
		return 0, nil, 0, err
	}
	tree, ok := catalog["Pages"].(ref)
	if !ok {
		return 0, nil, 0, ErrInvalid
	}
	reader := pageReader{doc: doc, seen: make(map[ref]bool), target: target, renderDPI: renderDPI, transparent: transparent}
	if err := reader.walk(tree, ref{}, pageProperties{}, 0); err != nil {
		return 0, nil, 0, err
	}
	if target > reader.pages {
		return 0, nil, 0, fmt.Errorf("%w: page %d is outside 1–%d", ErrInvalid, target, reader.pages)
	}
	if err := ctx.Err(); err != nil {
		return 0, nil, 0, err
	}
	return reader.pages, reader.decoded, reader.dpi, nil
}

func (r *pageReader) walk(node, parent ref, properties pageProperties, depth int) error {
	if err := r.doc.ctx.Err(); err != nil {
		return err
	}
	if depth > maxSyntaxDepth {
		return fmt.Errorf("%w: page tree depth", ErrUnsupported)
	}
	if r.seen[node] {
		return fmt.Errorf("%w: repeated page tree node", ErrInvalid)
	}
	r.seen[node] = true
	values, ok := r.doc.resolve(node).(dict)
	if !ok {
		return ErrInvalid
	}
	if parent.id == 0 && values["Parent"] != nil || parent.id != 0 && values["Parent"] != parent {
		return fmt.Errorf("%w: wrong page tree parent", ErrInvalid)
	}
	for _, entry := range []struct {
		key    name
		target *any
	}{
		{"MediaBox", &properties.mediaBox}, {"CropBox", &properties.cropBox},
		{"Resources", &properties.resources}, {"Rotate", &properties.rotation},
	} {
		if value := values[entry.key]; value != nil {
			*entry.target = r.doc.resolve(value)
		}
	}
	switch values["Type"] {
	case name("Pages"):
		if err := allow(values, "Type", "Parent", "Kids", "Count", "Resources", "MediaBox", "CropBox", "Rotate"); err != nil {
			return err
		}
		count, ok1 := r.doc.resolve(values["Count"]).(int64)
		kids, ok2 := r.doc.resolve(values["Kids"]).(array)
		if !ok1 || !ok2 || count < 1 || len(kids) == 0 {
			return fmt.Errorf("%w: invalid page tree", ErrInvalid)
		}
		if count > maxPages || len(kids) > maxPages {
			return fmt.Errorf("%w: page count exceeds limit", ErrUnsupported)
		}
		before := r.pages
		for _, kid := range kids {
			ref, ok := kid.(ref)
			if !ok {
				return ErrInvalid
			}
			if err := r.walk(ref, node, properties, depth+1); err != nil {
				return err
			}
		}
		if int64(r.pages-before) != count {
			return fmt.Errorf("%w: page count does not match the tree", ErrInvalid)
		}
	case name("Page"):
		if depth == 0 {
			return ErrInvalid
		}
		r.pages++
		if r.pages > maxPages {
			return fmt.Errorf("%w: page count exceeds limit", ErrUnsupported)
		}
		if err := r.page(values, properties); err != nil {
			return fmt.Errorf("page %d: %w", r.pages, err)
		}
	default:
		return fmt.Errorf("%w: invalid page tree node type", ErrInvalid)
	}
	return nil
}

func (r *pageReader) page(values dict, properties pageProperties) error {
	keys := []name{"Type", "Parent", "Resources", "MediaBox", "CropBox", "Rotate", "Contents", "UserUnit", "Metadata", "Group"}
	if r.renderDPI != 0 {
		keys = append(keys, "TrimBox", "ArtBox", "BleedBox", "Tabs", "StructParents")
		if annots, ok := r.doc.resolve(values["Annots"]).(array); ok && len(annots) == 0 {
			keys = append(keys, "Annots")
		}
	}
	if err := allow(values, keys...); err != nil {
		return err
	}
	var rotation int64
	if properties.rotation != nil {
		angle, ok := properties.rotation.(int64)
		if !ok || angle%90 != 0 || r.renderDPI == 0 && angle%360 != 0 {
			return fmt.Errorf("%w: rotated page", ErrUnsupported)
		}
		rotation = (angle%360 + 360) % 360
	}
	if unit := r.doc.resolve(values["UserUnit"]); unit != nil {
		n, ok := number(unit)
		if !ok || n != 1 {
			return fmt.Errorf("%w: custom page units", ErrUnsupported)
		}
	}
	if group := r.doc.resolve(values["Group"]); group != nil {
		g, ok := group.(dict)
		if !ok || g["S"] != name("Transparency") || g["CS"] != nil && g["CS"] != name("DeviceRGB") {
			return fmt.Errorf("%w: page transparency group", ErrUnsupported)
		}
		if err := allow(g, "Type", "S", "CS", "I", "K"); err != nil {
			return err
		}
		if g["Type"] != nil && g["Type"] != name("Group") || !optionalBool(g["I"]) || !optionalBool(g["K"]) {
			return ErrInvalid
		}
		if r.renderDPI != 0 && g["K"] == true {
			return fmt.Errorf("%w: knockout group", ErrUnsupported)
		}
	}
	pageBox, err := r.doc.box(properties.mediaBox)
	if err != nil {
		return err
	}
	if properties.cropBox != nil {
		crop, err := r.doc.box(properties.cropBox)
		if err != nil {
			return err
		}
		if crop != pageBox && r.renderDPI == 0 {
			return fmt.Errorf("%w: cropped page", ErrUnsupported)
		}
		for i := range 2 {
			pageBox[i] = max(pageBox[i], crop[i])
			pageBox[i+2] = min(pageBox[i+2], crop[i+2])
			if pageBox[i] >= pageBox[i+2] {
				return fmt.Errorf("%w: empty page crop", ErrInvalid)
			}
		}
	}
	resources, ok := properties.resources.(dict)
	if r.renderDPI != 0 && properties.resources == nil {
		// Blank and path-only pages do not look up any named resources.
		resources, ok = dict{}, true
	}
	if !ok {
		return fmt.Errorf("%w: missing page resources", ErrInvalid)
	}
	if r.renderDPI != 0 {
		return r.renderPage(pageBox, rotation, resources, values["Contents"])
	}
	if err := allow(resources, "ProcSet", "XObject"); err != nil {
		return err
	}
	xobjs, ok := r.doc.resolve(resources["XObject"]).(dict)
	if !ok {
		return fmt.Errorf("%w: expected image resources", ErrUnsupported)
	}
	content, err := r.doc.content(values["Contents"], maxContentSize)
	if err != nil {
		return err
	}
	key, placed, err := singleImagePlacement(content)
	if err != nil {
		return err
	}
	w, h := pageBox[2]-pageBox[0], pageBox[3]-pageBox[1]
	if placed[0] <= 0 || placed[3] <= 0 || placed[1] != 0 || placed[2] != 0 ||
		!samePoint(placed[0], w) || !samePoint(placed[3], h) ||
		!samePoint(placed[4], pageBox[0]) || !samePoint(placed[5], pageBox[1]) {
		return fmt.Errorf("%w: image does not cover the entire page without rotation or reflection", ErrUnsupported)
	}
	samples, err := r.doc.raster(xobjs[key], false)
	if err != nil {
		return err
	}
	xDPI, yDPI := 72*float64(samples.w)/w, 72*float64(samples.h)/h
	if math.Abs(xDPI-yDPI) > 0.0001*max(xDPI, yDPI) {
		return fmt.Errorf("%w: nonuniform image DPI", ErrUnsupported)
	}
	dpi := math.Round((xDPI + yDPI) / 2)
	if dpi < 1 || dpi > maxDPI {
		return fmt.Errorf("%w: image DPI outside supported limits", ErrUnsupported)
	}
	r.total += samples.size()
	if samples.mask != nil {
		r.total += samples.mask.size()
	}
	if r.total > maxSampleBytes {
		return fmt.Errorf("%w: document exceeds sample limit", ErrUnsupported)
	}
	img, err := samples.decode(r.doc.ctx, r.pages == r.target)
	if err != nil {
		return err
	}
	if img != nil {
		r.decoded, r.dpi = img, int(dpi)
	}
	return nil
}

func optionalBool(value any) bool {
	_, ok := value.(bool)
	return value == nil || ok
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func (d *pdfDocument) box(value any) ([4]float64, error) {
	var box [4]float64
	arr, ok := value.(array)
	if !ok || len(arr) != len(box) {
		return box, fmt.Errorf("%w: expected four page box coordinates", ErrInvalid)
	}
	for i, v := range arr {
		n, ok := number(d.resolve(v))
		if !ok || math.Abs(n) > 1_000_000 {
			return box, fmt.Errorf("%w: page box coordinate", ErrUnsupported)
		}
		box[i] = n
	}
	w, h := box[2]-box[0], box[3]-box[1]
	if w <= 0 || h <= 0 || w > maxPagePoints || h > maxPagePoints {
		return box, fmt.Errorf("%w: page box dimensions", ErrUnsupported)
	}
	return box, nil
}

func samePoint(a, b float64) bool {
	return math.Abs(a-b) <= 0.00001
}

const maxContentSize = 64 << 10

func (d *pdfDocument) content(value any, limit int) ([]byte, error) {
	entries, ok := d.resolve(value).(array)
	if !ok {
		entries = array{value}
	}
	if len(entries) > 32 {
		return nil, fmt.Errorf("%w: too many page content streams", ErrUnsupported)
	}
	var content []byte
	for _, entry := range entries {
		sizeLimit := limit - len(content) - 1
		if sizeLimit < 0 {
			return nil, fmt.Errorf("%w: page content size", ErrUnsupported)
		}
		decoded, err := d.byteStream(entry, sizeLimit)
		if err != nil {
			return nil, err
		}
		content = append(content, decoded...)
		content = append(content, '\n')
	}
	return content, nil
}

// matrix maps the image's unit square into PDF page coordinates.
type matrix [6]float64

func (m matrix) compose(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[2]*n[1],
		m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3],
		m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4],
		m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

func singleImagePlacement(content []byte) (name, matrix, error) {
	l := lexer{data: content}
	current := matrix{1, 0, 0, 1, 0, 0}
	var stack []matrix
	var operands []any
	var drawn name
	var placement matrix
	for {
		l.skip()
		if l.pos == len(l.data) {
			break
		}
		if len(operands) > 6 {
			return "", matrix{}, ErrInvalid
		}
		if l.data[l.pos] == '/' {
			key, err := l.readName()
			if err != nil {
				return "", matrix{}, err
			}
			operands = append(operands, key)
			continue
		}
		word := l.word()
		switch word {
		case "q":
			if len(operands) != 0 || len(stack) >= maxSyntaxDepth {
				return "", matrix{}, ErrInvalid
			}
			stack = append(stack, current)
		case "Q":
			if len(operands) != 0 || len(stack) == 0 {
				return "", matrix{}, ErrInvalid
			}
			current = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		case "cm":
			if len(operands) != 6 {
				return "", matrix{}, ErrInvalid
			}
			var next matrix
			for i, value := range operands {
				coordinate, ok := value.(float64)
				if !ok || math.Abs(coordinate) > 1_000_000 {
					return "", matrix{}, ErrUnsupported
				}
				next[i] = coordinate
			}
			current = current.compose(next)
			for _, v := range current {
				if math.IsNaN(v) || math.Abs(v) > 1_000_000 {
					return "", matrix{}, ErrUnsupported
				}
			}
		case "Do":
			if len(operands) != 1 || drawn != "" {
				return "", matrix{}, fmt.Errorf("%w: expected one image drawing per page", ErrUnsupported)
			}
			key, ok := operands[0].(name)
			if !ok || key == "" {
				return "", matrix{}, ErrInvalid
			}
			drawn, placement = key, current
		default:
			n, ok := real(word)
			if !ok {
				return "", matrix{}, fmt.Errorf("%w: unsupported page content operator", ErrUnsupported)
			}
			operands = append(operands, n)
			continue
		}
		operands = operands[:0]
	}
	if len(stack) != 0 || len(operands) != 0 {
		return "", matrix{}, ErrInvalid
	}
	if drawn == "" {
		return "", matrix{}, fmt.Errorf("%w: page contains no image drawing", ErrUnsupported)
	}
	return drawn, placement, nil
}
