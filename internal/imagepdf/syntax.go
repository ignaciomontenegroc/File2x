package imagepdf

import (
	"bytes"
	"context"
	"encoding/ascii85"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
)

type name string
type dict map[name]any
type array []any

// Keep delimiters and original bytes until a palette or text operator needs them.
type pdfString []byte

type ref struct {
	id, generation int
}

type indirect struct {
	value any
	data  []byte
}

type xrefEntry struct {
	ref
	offset, end int
}

type pdfDocument struct {
	ctx         context.Context
	data        []byte
	entries     map[int]xrefEntry
	objects     map[ref]indirect
	references  []ref
	budget      int
	streamBytes int64
	rendering   bool
}

const (
	maxSyntaxDepth = 24
	maxSyntaxItems = 600_000
	maxTokenBytes  = 128
	maxStringBytes = 64 << 10
)

type lexer struct {
	data   []byte
	pos    int
	budget *int
	refs   *[]ref
}

func whitespace(b byte) bool {
	return b == 0 || b == '\t' || b == '\n' || b == '\f' || b == '\r' || b == ' '
}

func delimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (l *lexer) skip() {
	for l.pos < len(l.data) {
		switch b := l.data[l.pos]; {
		case whitespace(b):
			l.pos++
		case b == '%':
			for l.pos < len(l.data) && l.data[l.pos] != '\n' && l.data[l.pos] != '\r' {
				l.pos++
			}
		default:
			return
		}
	}
}

func (l *lexer) word() string {
	l.skip()
	start := l.pos
	for l.pos < len(l.data) && !whitespace(l.data[l.pos]) && !delimiter(l.data[l.pos]) {
		l.pos++
		if l.pos-start > maxTokenBytes {
			return ""
		}
	}
	return string(l.data[start:l.pos])
}

func (l *lexer) take(word string) bool {
	pos := l.pos
	if l.word() == word {
		return true
	}
	l.pos = pos
	return false
}

func (l *lexer) integer() (int, bool) {
	n, err := strconv.Atoi(l.word())
	return n, err == nil
}

func hexDigit(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	}
	return 0, false
}

func (l *lexer) readName() (name, error) {
	l.pos++ // /
	word := make([]byte, 0, 16)
	for l.pos < len(l.data) && !whitespace(l.data[l.pos]) && !delimiter(l.data[l.pos]) {
		if len(word) >= maxTokenBytes {
			return "", fmt.Errorf("%w: long name", ErrUnsupported)
		}
		b := l.data[l.pos]
		l.pos++
		if b == '#' {
			if len(l.data)-l.pos < 2 {
				return "", ErrInvalid
			}
			hi, ok1 := hexDigit(l.data[l.pos])
			lo, ok2 := hexDigit(l.data[l.pos+1])
			if !ok1 || !ok2 || hi|lo == 0 {
				return "", ErrInvalid
			}
			b = hi<<4 | lo
			l.pos += 2
		}
		word = append(word, b)
	}
	return name(word), nil
}

func (l *lexer) readString(hex bool) (any, error) {
	start := l.pos
	l.pos++
	nesting := 1
	for l.pos < len(l.data) && l.pos-start <= maxStringBytes {
		b := l.data[l.pos]
		l.pos++
		if hex {
			if b == '>' {
				return pdfString(l.data[start:l.pos]), nil
			}
			if _, ok := hexDigit(b); !ok && !whitespace(b) {
				return nil, ErrInvalid
			}
			continue
		}
		switch b {
		case '\\':
			if l.pos < len(l.data) {
				l.pos++
			}
		case '(':
			nesting++
		case ')':
			nesting--
			if nesting == 0 {
				return pdfString(l.data[start:l.pos]), nil
			}
		}
	}
	return nil, fmt.Errorf("%w: oversized or unterminated string", ErrInvalid)
}

func (l *lexer) value(depth int) (any, error) {
	*l.budget--
	if depth > maxSyntaxDepth || *l.budget < 0 {
		return nil, fmt.Errorf("%w: PDF syntax exceeds limits", ErrUnsupported)
	}
	l.skip()
	if l.pos >= len(l.data) {
		return nil, ErrInvalid
	}
	switch l.data[l.pos] {
	case '/':
		return l.readName()
	case '(':
		return l.readString(false)
	case '<':
		if !bytes.HasPrefix(l.data[l.pos:], []byte("<<")) {
			return l.readString(true)
		}
		return l.readDict(depth)
	case '[':
		l.pos++
		var result array
		for {
			l.skip()
			if l.pos < len(l.data) && l.data[l.pos] == ']' {
				l.pos++
				return result, nil
			}
			value, err := l.value(depth + 1)
			if err != nil {
				return nil, err
			}
			result = append(result, value)
		}
	}
	word := l.word()
	if n, err := strconv.ParseInt(word, 10, 64); err == nil {
		saved := l.pos
		if n > 0 && n < maxObjects {
			generation, ok := l.integer()
			if ok && generation >= 0 && generation <= 65535 && l.take("R") {
				r := ref{int(n), generation}
				if l.refs != nil {
					*l.refs = append(*l.refs, r)
				}
				return r, nil
			}
		}
		l.pos = saved
		return n, nil
	}
	switch word {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	if n, ok := real(word); ok {
		return n, nil
	}
	return nil, ErrInvalid
}

func (l *lexer) readDict(depth int) (dict, error) {
	l.pos += 2
	result := make(dict)
	for {
		l.skip()
		if bytes.HasPrefix(l.data[l.pos:], []byte(">>")) {
			l.pos += 2
			return result, nil
		}
		if l.pos >= len(l.data) || l.data[l.pos] != '/' {
			return nil, ErrInvalid
		}
		key, err := l.readName()
		if err != nil {
			return nil, err
		}
		if _, duplicate := result[key]; duplicate {
			return nil, fmt.Errorf("%w: duplicate dictionary key /%s", ErrInvalid, key)
		}
		value, err := l.value(depth + 1)
		if err != nil {
			return nil, err
		}
		result[key] = value
	}
}

func real(word string) (float64, bool) {
	if len(word) == 0 {
		return 0, false
	}
	for i, b := range []byte(word) {
		if b >= '0' && b <= '9' || b == '.' || i == 0 && (b == '+' || b == '-') {
			continue
		}
		return 0, false
	}
	n, err := strconv.ParseFloat(word, 64)
	return n, err == nil
}

func allow(values dict, keys ...name) error {
	for key := range values {
		found := false
		for _, allowed := range keys {
			if key == allowed {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: unexpected /%s entry", ErrUnsupported, key)
		}
	}
	return nil
}

func openPDF(ctx context.Context, path string) (*pdfDocument, dict, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFileSize {
		return nil, nil, fmt.Errorf("%w: expected a regular PDF of at most %d bytes", ErrUnsupported, maxFileSize)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	// Recheck the open handle and limit the read for files modified after Stat.
	info, err = file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFileSize {
		return nil, nil, ErrUnsupported
	}
	data := make([]byte, int(info.Size()))
	if _, err := io.ReadFull(contextReader{ctx, file}, data); err != nil {
		return nil, nil, err
	}
	var extra [1]byte
	if n, err := file.Read(extra[:]); n != 0 || err != io.EOF {
		return nil, nil, fmt.Errorf("%w: file changed during reading", ErrInvalid)
	}
	d := &pdfDocument{
		ctx: ctx, data: data, entries: make(map[int]xrefEntry),
		objects: make(map[ref]indirect), budget: maxSyntaxItems,
	}
	if len(data) < 9 || !bytes.HasPrefix(data, []byte("%PDF-")) ||
		(data[8] != '\n' && data[8] != '\r') {
		return nil, nil, fmt.Errorf("%w: missing PDF header", ErrInvalid)
	}
	if !(data[5] == '1' && data[6] == '.' && data[7] >= '0' && data[7] <= '7') &&
		string(data[5:8]) != "2.0" {
		return nil, nil, fmt.Errorf("%w: PDF version", ErrUnsupported)
	}
	trailer, err := d.readXref()
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range d.entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// Length objects may have been read ahead of their physical position.
		if _, ok := d.objects[entry.ref]; ok {
			continue
		}
		obj, err := d.readObject(entry, false)
		if err != nil {
			return nil, nil, fmt.Errorf("PDF object %d: %w", entry.id, err)
		}
		d.objects[entry.ref] = obj
	}
	for _, reference := range d.references {
		if _, ok := d.objects[reference]; !ok {
			return nil, nil, fmt.Errorf("%w: unknown object reference %d %d", ErrInvalid, reference.id, reference.generation)
		}
	}
	return d, trailer, nil
}

func (d *pdfDocument) readXref() (dict, error) {
	end := len(d.data)
	for end > 0 && whitespace(d.data[end-1]) {
		end--
	}
	if end < 5 || string(d.data[end-5:end]) != "%%EOF" || end < 6 || !whitespace(d.data[end-6]) {
		return nil, fmt.Errorf("%w: missing PDF end marker", ErrInvalid)
	}
	footerStart := end - 5
	window := max(0, footerStart-1024)
	start := bytes.LastIndex(d.data[window:footerStart], []byte("startxref"))
	if start < 0 {
		return nil, fmt.Errorf("%w: missing startxref", ErrInvalid)
	}
	start += window
	if start == 0 || !whitespace(d.data[start-1]) {
		return nil, ErrInvalid
	}
	footer := lexer{data: d.data[start:footerStart]}
	if !footer.take("startxref") {
		return nil, ErrInvalid
	}
	xref, ok := footer.integer()
	footer.skip()
	if !ok || xref < 9 || xref >= start || footer.pos != len(footer.data) ||
		whitespace(d.data[xref]) || d.data[xref] == '%' {
		return nil, fmt.Errorf("%w: invalid cross-reference location", ErrInvalid)
	}
	l := lexer{data: d.data[xref:start], budget: &d.budget, refs: &d.references}
	if !l.take("xref") {
		return nil, fmt.Errorf("%w: expected classic cross-reference table", ErrUnsupported)
	}
	indexed := make(map[int]bool)
	for !l.take("trailer") {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		first, ok1 := l.integer()
		count, ok2 := l.integer()
		if !ok1 || !ok2 || first < 0 || first >= maxObjects || count < 1 || count > maxObjects-first {
			return nil, fmt.Errorf("%w: invalid cross-reference subsection", ErrInvalid)
		}
		for id := first; id < first+count; id++ {
			offset, ok1 := l.integer()
			generation, ok2 := l.integer()
			state := l.word()
			if !ok1 || !ok2 || offset < 0 || generation < 0 || generation > 65535 || indexed[id] {
				return nil, fmt.Errorf("%w: invalid cross-reference entry", ErrInvalid)
			}
			indexed[id] = true
			switch state {
			case "f":
				if offset >= maxObjects || id == 0 && generation != 65535 {
					return nil, ErrInvalid
				}
			case "n":
				if id == 0 || generation == 65535 || offset < 9 || offset >= xref ||
					d.data[offset] < '0' || d.data[offset] > '9' || !whitespace(d.data[offset-1]) {
					return nil, ErrInvalid
				}
				d.entries[id] = xrefEntry{ref: ref{id, generation}, offset: offset}
			default:
				return nil, ErrInvalid
			}
		}
	}
	value, err := l.value(0)
	if err != nil {
		return nil, err
	}
	trailer, ok := value.(dict)
	l.skip()
	if !ok || l.pos != len(l.data) {
		return nil, ErrInvalid
	}
	if err := allow(trailer, "Size", "Root", "Info", "ID"); err != nil {
		return nil, err
	}
	size, ok := trailer["Size"].(int64)
	if !ok || size < 2 || size > maxObjects || !indexed[0] || len(d.entries) == 0 {
		return nil, ErrInvalid
	}
	for id := range indexed {
		if int64(id) >= size {
			return nil, ErrInvalid
		}
	}
	ordered := make([]xrefEntry, 0, len(d.entries))
	for _, entry := range d.entries {
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].offset < ordered[j].offset })
	preamble := lexer{data: d.data[:ordered[0].offset]}
	preamble.skip()
	if preamble.pos != len(preamble.data) {
		return nil, ErrInvalid
	}
	for i, entry := range ordered {
		entry.end = xref
		if i+1 < len(ordered) {
			entry.end = ordered[i+1].offset
		}
		if entry.offset == entry.end {
			return nil, fmt.Errorf("%w: duplicate object location", ErrInvalid)
		}
		d.entries[entry.id] = entry
	}
	return trailer, nil
}

func (d *pdfDocument) readObject(entry xrefEntry, lengthOnly bool) (indirect, error) {
	l := lexer{data: d.data[entry.offset:entry.end], budget: &d.budget, refs: &d.references}
	id, ok1 := l.integer()
	generation, ok2 := l.integer()
	if !ok1 || !ok2 || id != entry.id || generation != entry.generation || !l.take("obj") {
		return indirect{}, fmt.Errorf("%w: object header does not match cross-reference", ErrInvalid)
	}
	value, err := l.value(0)
	if err != nil {
		return indirect{}, err
	}
	object := indirect{value: value}
	if lengthOnly {
		if _, ok := value.(int64); !ok {
			return indirect{}, fmt.Errorf("%w: expected integer stream length", ErrInvalid)
		}
	}
	if l.take("stream") {
		values, ok := value.(dict)
		if lengthOnly || !ok {
			return indirect{}, ErrInvalid
		}
		switch {
		case bytes.HasPrefix(l.data[l.pos:], []byte("\r\n")):
			l.pos += 2
		case bytes.HasPrefix(l.data[l.pos:], []byte("\n")):
			l.pos++
		default:
			return indirect{}, fmt.Errorf("%w: invalid stream line break", ErrInvalid)
		}
		length := values["Length"]
		if reference, ok := length.(ref); ok {
			resolved, exists := d.objects[reference]
			if !exists {
				entry, ok := d.entries[reference.id]
				if !ok || entry.ref != reference {
					return indirect{}, ErrInvalid
				}
				resolved, err = d.readObject(entry, true)
				if err != nil {
					return indirect{}, err
				}
				d.objects[reference] = resolved
			}
			length = resolved.value
		}
		n, ok := length.(int64)
		if !ok || n < 0 || n > int64(len(l.data)-l.pos) {
			return indirect{}, fmt.Errorf("%w: invalid stream length", ErrInvalid)
		}
		object.data = l.data[l.pos : l.pos+int(n)]
		l.pos += int(n)
		// A single line ending may separate the payload from endstream.
		// Do not skip arbitrary content or comments after a short /Length.
		if l.pos < len(l.data) && l.data[l.pos] == '\r' {
			l.pos++
		}
		if l.pos < len(l.data) && l.data[l.pos] == '\n' {
			l.pos++
		}
		if !bytes.HasPrefix(l.data[l.pos:], []byte("endstream")) || !l.take("endstream") {
			return indirect{}, fmt.Errorf("%w: stream length does not reach endstream", ErrInvalid)
		}
	}
	if !l.take("endobj") {
		return indirect{}, fmt.Errorf("%w: missing endobj", ErrInvalid)
	}
	l.skip()
	if l.pos != len(l.data) {
		return indirect{}, fmt.Errorf("%w: unexpected data after object", ErrInvalid)
	}
	return object, nil
}

func (d *pdfDocument) resolve(value any) any {
	if reference, ok := value.(ref); ok {
		object := d.objects[reference]
		if object.data == nil {
			return object.value
		}
	}
	return value
}

func (d *pdfDocument) stream(value any) (dict, []byte, error) {
	if reference, ok := value.(ref); ok {
		obj := d.objects[reference]
		if values, ok := obj.value.(dict); ok && obj.data != nil {
			// A shared compressed stream can be used on thousands of pages.
			// Bound work on encoded bytes as well as decoded sample counts.
			d.streamBytes += int64(len(obj.data))
			if d.streamBytes > maxSampleBytes {
				return nil, nil, fmt.Errorf("%w: document exceeds stream processing limit", ErrUnsupported)
			}
			if d.rendering {
				return d.unwrapASCII85(values, obj.data)
			}
			return values, obj.data, nil
		}
	}
	return nil, nil, fmt.Errorf("%w: expected a stream reference", ErrInvalid)
}

// Some writers (including ReportLab) wrap Flate and JPEG streams in ASCII85.
// Remove just that outer layer, without mutating a shared stream dictionary.
func (d *pdfDocument) unwrapASCII85(values dict, data []byte) (dict, []byte, error) {
	filter := d.resolve(values["Filter"])
	chain, ok := filter.(array)
	if !ok {
		chain = array{filter}
	}
	if len(chain) == 0 || d.resolve(chain[0]) != name("ASCII85Decode") {
		return values, data, nil
	}
	if len(chain) > 2 || values["DecodeParms"] != nil {
		return nil, nil, fmt.Errorf("%w: ASCII85 filter chain", ErrUnsupported)
	}
	for len(data) > 0 && whitespace(data[len(data)-1]) {
		data = data[:len(data)-1]
	}
	if !bytes.HasSuffix(data, []byte("~>")) {
		return nil, nil, fmt.Errorf("%w: ASCII85 end marker", ErrInvalid)
	}
	source := ascii85.NewDecoder(contextReader{d.ctx, bytes.NewReader(data[:len(data)-2])})
	limit := min(int64(maxFileSize), maxSampleBytes-d.streamBytes)
	decoded, err := io.ReadAll(io.LimitReader(contextReader{d.ctx, source}, limit+1))
	if d.ctx.Err() != nil {
		return nil, nil, d.ctx.Err()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: ASCII85 data", ErrInvalid)
	}
	if int64(len(decoded)) > limit {
		return nil, nil, fmt.Errorf("%w: ASCII85 size limit", ErrUnsupported)
	}
	d.streamBytes += int64(len(decoded))
	unwrapped := make(dict, len(values))
	for k, v := range values {
		if k != "Filter" {
			unwrapped[k] = v
		}
	}
	if len(chain) == 2 {
		unwrapped["Filter"] = chain[1]
	}
	return unwrapped, decoded, nil
}

type contextReader struct {
	ctx context.Context
	in  io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(p[:min(len(p), 64<<10)])
}
