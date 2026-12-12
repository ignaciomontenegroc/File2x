package imagepdf

import (
	"fmt"
	"math"
	"strings"
)

type textState struct {
	face                                             *simpleFont
	size, scale, leading, rise, charSpace, wordSpace float64
}

type simpleFont struct {
	bold, italic, mono, times, winAnsi bool
	first                              int
	widths                             array
}

func (d *pdfDocument) simpleFont(resource any) (*simpleFont, error) {
	values, ok := d.resolve(resource).(dict)
	if !ok || values["Type"] != nil && values["Type"] != name("Font") {
		return nil, ErrInvalid
	}
	subtype := d.resolve(values["Subtype"])
	if subtype != name("Type1") && subtype != name("TrueType") {
		return nil, fmt.Errorf("%w: expected a simple Latin font", ErrUnsupported)
	}
	if err := allow(values, "Type", "Subtype", "BaseFont", "Name", "Encoding", "FirstChar", "LastChar", "Widths", "FontDescriptor", "ToUnicode"); err != nil {
		return nil, err
	}
	base, ok := d.resolve(values["BaseFont"]).(name)
	if !ok {
		return nil, ErrInvalid
	}
	f := &simpleFont{}
	switch base {
	case "Helvetica", "Helvetica-Bold", "Helvetica-Oblique", "Helvetica-BoldOblique",
		"Arial", "ArialMT", "Arial-BoldMT", "Arial-ItalicMT", "Arial-BoldItalicMT":
	case "Courier", "Courier-Bold", "Courier-Oblique", "Courier-BoldOblique":
		f.mono = true
	case "Times-Roman", "Times-Bold", "Times-Italic", "Times-BoldItalic", "TimesNewRomanPSMT",
		"TimesNewRomanPS-BoldMT", "TimesNewRomanPS-ItalicMT", "TimesNewRomanPS-BoldItalicMT":
		f.times = true
	default:
		return nil, fmt.Errorf("%w: font /%s", ErrUnsupported, base)
	}
	f.bold = strings.Contains(string(base), "Bold")
	f.italic = strings.Contains(string(base), "Italic") || strings.Contains(string(base), "Oblique")
	encoding := d.resolve(values["Encoding"])
	if e, ok := encoding.(dict); ok {
		if err := allow(e, "Type", "BaseEncoding"); err != nil {
			return nil, err
		}
		encoding = d.resolve(e["BaseEncoding"])
	}
	switch encoding {
	case name("WinAnsiEncoding"):
		f.winAnsi = true
	case nil, name("StandardEncoding"):
		if subtype == name("TrueType") {
			return nil, fmt.Errorf("%w: TrueType encoding", ErrUnsupported)
		}
	default:
		return nil, fmt.Errorf("%w: font encoding", ErrUnsupported)
	}
	if values["Widths"] != nil || values["FirstChar"] != nil || values["LastChar"] != nil {
		first, ok1 := d.resolve(values["FirstChar"]).(int64)
		last, ok2 := d.resolve(values["LastChar"]).(int64)
		widths, ok3 := d.resolve(values["Widths"]).(array)
		if !ok1 || !ok2 || !ok3 || first < 0 || last > 255 || last < first || len(widths) != int(last-first+1) {
			return nil, ErrInvalid
		}
		f.first, f.widths = int(first), widths
	}
	return f, nil
}

// Same WinAnsi advances (1/1000 em) as internal/nativedoc/font.go, grouped
// by regular and bold width. These measure layout only. Letterforms are
// independently drawn in glyphs.go.
var advances = func() map[rune][2]int {
	m := make(map[rune][2]int)
	for _, group := range []struct {
		chars         string
		regular, bold int
	}{
		{" ,./I\\\u00a0·ÌÍÎÏìíîï", 278, 278},
		{"!:;[]ft", 278, 333},
		{"\"", 355, 474},
		{"#$0123456789_ae€ƒ†‡–¢£¤¥§«»àáâãäåèéêë", 556, 556},
		{"%æ", 889, 889},
		{"&ABKÀÁÂÃÄÅ", 667, 722},
		{"'", 191, 238},
		{"()-`ˆ‹˜›¡¨\u00ad¯²³´¸¹", 333, 333},
		{"*", 389, 389},
		{"+<=>~¬±×÷", 584, 584},
		{"?Lbdghnopquµðñòóôõöùúûüþ", 556, 611},
		{"@", 1015, 975},
		{"CDHNRUÇÐÑÙÚÛÜ", 722, 722},
		{"EPSVXYŠŸÈÉÊËÝÞ", 667, 667},
		{"FTZŽ¿ßø", 611, 611},
		{"GOQÒÓÔÕÖØ", 778, 778},
		{"Jcksvxyšçýÿ", 500, 556},
		{"M", 833, 833},
		{"Wœ", 944, 944},
		{"^", 469, 584},
		{"ijl‚‘’", 222, 278},
		{"m", 833, 889},
		{"r", 333, 389},
		{"w", 722, 778},
		{"zž", 500, 500},
		{"{}", 334, 389},
		{"|¦", 260, 280},
		{"„“”", 333, 500},
		{"…‰Œ—™Æ", 1000, 1000},
		{"•", 350, 350},
		{"©®", 737, 737},
		{"ª", 370, 370},
		{"°", 400, 400},
		{"¶", 537, 556},
		{"º", 365, 365},
		{"¼½¾", 834, 834},
	} {
		for _, r := range group.chars {
			m[r] = [2]int{group.regular, group.bold}
		}
	}
	return m
}()

var winSpecial = []rune("€\x00‚ƒ„…†‡ˆ‰Š‹Œ\x00Ž\x00\x00‘’“”•–—˜™š›œ\x00žŸ")

// Without an explicit encoding the standard Latin Type 1 faces use PDF
// StandardEncoding. Do not interpret high bytes as arbitrary UTF-8.
var standardSpecial = map[byte]rune{
	39: '’', 96: '‘', 161: '¡', 162: '¢', 163: '£', 164: '⁄', 165: '¥', 166: 'ƒ', 167: '§',
	168: '¤', 169: '\'', 170: '“', 171: '«', 172: '‹', 173: '›', 174: 'ﬁ', 175: 'ﬂ',
	177: '–', 178: '†', 179: '‡', 180: '·', 182: '¶', 183: '•', 184: '‚', 185: '„', 186: '”', 187: '»',
	188: '…', 189: '‰', 191: '¿', 193: '`', 194: '´', 195: 'ˆ', 196: '˜', 197: '¯', 200: '¨', 203: '¸',
	208: '—', 225: 'Æ', 227: 'ª', 232: 'Ł', 233: 'Ø', 234: 'Œ', 235: 'º', 241: 'æ', 245: 'ı', 248: 'ł', 249: 'ø', 250: 'œ', 251: 'ß',
}

func (f *simpleFont) character(b byte) rune {
	if f.winAnsi {
		if b >= 128 && b < 160 {
			return winSpecial[b-128]
		}
		return rune(b)
	}
	if r, ok := standardSpecial[b]; ok {
		return r
	}
	if b >= 32 && b <= 126 {
		return rune(b)
	}
	return 0
}

func (f *simpleFont) width(doc *pdfDocument, b byte, r rune) (float64, error) {
	if f.widths != nil {
		i := int(b) - f.first
		if i < 0 || i >= len(f.widths) {
			return 0, ErrInvalid
		}
		n, ok := number(doc.resolve(f.widths[i]))
		if !ok || n < 0 || n > 10000 {
			return 0, ErrInvalid
		}
		return n / 1000, nil
	}
	if f.mono {
		return .6, nil
	}
	if f.times {
		// Approximate the narrower Roman face where the file supplies no
		// individual widths. Explicit PDF widths always take precedence.
		switch {
		case strings.ContainsRune(" .,\u00a0", r):
			return .25, nil
		case strings.ContainsRune("ijlI", r):
			return .278, nil
		case strings.ContainsRune("frt", r):
			return .333, nil
		case strings.ContainsRune("aceosuvxz", r):
			return .444, nil
		case r >= '0' && r <= '9' || r >= 'a' && r <= 'z' && r != 'm' && r != 'w':
			return .5, nil
		}
	}
	i := 0
	if f.bold {
		i = 1
	}
	w := advances[r][i]
	if w == 0 {
		return .5, nil
	}
	return float64(w) / 1000, nil
}

func (p *pageProgram) textOperator(op string, args []any) error {
	switch op {
	case "Tf":
		if len(args) != 2 {
			return ErrInvalid
		}
		key, ok := args[0].(name)
		if !ok {
			return ErrInvalid
		}
		n, err := numbers(args[1:], 1)
		if err != nil {
			return err
		}
		p.size = n[0]
		p.face, err = p.reader.doc.simpleFont(p.fonts[key])
		return err
	case "Tc", "Tw", "Tz", "TL", "Ts", "Tr":
		n, err := numbers(args, 1)
		if err != nil {
			return err
		}
		switch op {
		case "Tc":
			p.charSpace = n[0]
		case "Tw":
			p.wordSpace = n[0]
		case "Tz":
			p.scale = n[0] / 100
		case "TL":
			p.leading = n[0]
		case "Ts":
			p.rise = n[0]
		case "Tr":
			if n[0] != 0 {
				return fmt.Errorf("%w: text rendering mode", ErrUnsupported)
			}
		}
		return nil
	}
	if !p.inText {
		return ErrInvalid
	}
	switch op {
	case "ET":
		if len(args) != 0 {
			return ErrInvalid
		}
		p.inText = false
	case "Tm":
		m, err := numbers(args, 6)
		if err != nil {
			return err
		}
		p.line, p.text = m, m
	case "Td", "TD":
		n, err := numbers(args, 2)
		if err != nil {
			return err
		}
		if op == "TD" {
			p.leading = -n[1]
		}
		return p.moveText(n[0], n[1])
	case "T*":
		if len(args) != 0 {
			return ErrInvalid
		}
		return p.moveText(0, -p.leading)
	case "Tj", "'", "\"", "TJ":
		if op == "\"" {
			if len(args) != 3 {
				return ErrInvalid
			}
			ns, err := numbers(args[:2], 2)
			if err != nil {
				return err
			}
			p.wordSpace, p.charSpace = ns[0], ns[1]
			args = args[2:]
		}
		if p.face == nil || len(args) != 1 {
			return ErrInvalid
		}
		if op == "'" || op == "\"" {
			if err := p.moveText(0, -p.leading); err != nil {
				return err
			}
		}
		if op != "TJ" {
			return p.show(args[0])
		}
		parts, ok := args[0].(array)
		if !ok {
			return ErrInvalid
		}
		for _, v := range parts {
			if n, ok := number(v); ok {
				if math.Abs(n) > 1e6 {
					return ErrUnsupported
				}
				if err := p.advance(-n * p.size / 1000); err != nil {
					return err
				}
			} else if err := p.show(v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *pageProgram) moveText(x, y float64) error {
	p.line = p.line.compose(matrix{1, 0, 0, 1, x, y})
	if !p.line.valid() {
		return ErrUnsupported
	}
	p.text = p.line
	return nil
}

func (p *pageProgram) advance(dx float64) error {
	p.text = p.text.compose(matrix{1, 0, 0, 1, dx * p.scale, 0})
	if !p.text.valid() {
		return fmt.Errorf("%w: text position", ErrUnsupported)
	}
	return nil
}

func (p *pageProgram) show(value any) error {
	str, ok := value.(pdfString)
	if !ok {
		return ErrInvalid
	}
	data := str.bytes()
	p.reader.glyphs += len(data)
	if p.reader.glyphs > maxGlyphs {
		return fmt.Errorf("%w: text limit", ErrUnsupported)
	}
	for i, b := range data {
		if i%128 == 0 {
			if err := p.reader.doc.ctx.Err(); err != nil {
				return err
			}
		}
		ch := p.face.character(b)
		glyph, ok := letters[ch]
		if !ok {
			return fmt.Errorf("%w: unavailable glyph for code 0x%02x", ErrUnsupported, b)
		}
		width, err := p.face.width(p.reader.doc, b, ch)
		if err != nil {
			return err
		}
		m := p.ctm.compose(p.text).compose(matrix{p.size * p.scale, 0, 0, p.size, 0, p.rise})
		if p.face.italic {
			m = m.compose(matrix{1, 0, .2, 1, 0, 0})
		}
		if !m.valid() {
			return fmt.Errorf("%w: text transform", ErrUnsupported)
		}
		if p.canvas != nil && len(glyph) > 0 && p.size != 0 && p.scale != 0 && !p.clip.Empty() {
			if err := p.paintGlyph(m, glyph, width); err != nil {
				return err
			}
		}
		dx := width*p.size + p.charSpace
		if b == 32 {
			dx += p.wordSpace
		}
		if err := p.advance(dx); err != nil {
			return err
		}
	}
	return nil
}
