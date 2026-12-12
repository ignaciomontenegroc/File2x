package nativedoc

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func archive(t *testing.T, f media.Format, parts map[string]string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "input."+string(f))
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	add := func(name, value string) {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, value); err != nil {
			t.Fatal(err)
		}
	}
	if f == media.EPUB {
		add("mimetype", "application/epub+zip")
	}
	for name, value := range parts {
		add(name, value)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func render(t *testing.T, input string, f media.Format, pages int) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doc.pdf")
	if err := Write(t.Context(), input, path, f); err != nil {
		t.Fatal(err)
	}
	n, err := ProbePDF(t.Context(), path)
	if err != nil || n != pages {
		t.Fatalf("ProbePDF returned %d, %v, want %d pages", n, err, pages)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"%PDF-1.7", "/Author (Ignacio Montenegro)", "/BaseFont /Helvetica", "/Encoding /WinAnsiEncoding", " Tj ET"} {
		if !bytes.Contains(data, []byte(s)) {
			t.Errorf("missing %q", s)
		}
	}
	return data
}

func TestStrictOffice(t *testing.T) {
	for _, f := range []media.Format{media.DOCX, media.XLSX, media.PPTX} {
		t.Run(string(f), func(t *testing.T) {
			file := filepath.Join("..", "media", "testdata", "strict", "hyperlink."+string(f))
			det, err := media.DetectWithOptions(file, media.DetectOptions{Office: media.OfficeLinkPolicy{AllowHTTPS: true}})
			if err != nil || det.Format != f || len(det.SecurityRisks) > 0 {
				t.Fatalf("preflight: %+v %v", det, err)
			}
			data := render(t, file, f, 1)
			if !bytes.Contains(data, []byte("(Strict Office hyperlink) Tj")) || bytes.Contains(data, []byte("example.test")) {
				t.Fatal("missing visible label or retained external link")
			}
		})
	}
}

func epub(body string) map[string]string {
	return map[string]string{
		"META-INF/container.xml": `<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OPS/book.opf":           `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">urn:example:book</dc:identifier><dc:title>Libro</dc:title><dc:language>es</dc:language></metadata><manifest><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/><item id="pic" href="fig.png" media-type="image/png"/></manifest><spine><itemref idref="b"/><itemref idref="a"/></spine></package>`,
		"OPS/b.xhtml":            `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Inicio</title></head><body>` + body + `</body></html>`,
		"OPS/a.xhtml":            `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Fin</title></head><body><p>Final</p></body></html>`,
	}
}

func TestEPUBSpineImageAndSpanish(t *testing.T) {
	parts := epub(`<h1>¿Año? ¡Sí!</h1><p>España (€) \ libro</p><img src="fig.png" width="40"/><table><tr><td>Celda</td></tr></table>`)
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(1, 0, color.NRGBA{R: 200, G: 127, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	parts["OPS/fig.png"] = buf.String()
	path := archive(t, media.EPUB, parts)
	if det, err := media.Detect(path); err != nil || det.Format != media.EPUB || len(det.SecurityRisks) > 0 {
		t.Fatalf("preflight: %+v %v", det, err)
	}
	data := render(t, path, media.EPUB, 2)
	for _, want := range []string{"(\xbfA\xf1o? \xa1S\xed!)", "(Espa\xf1a \\(\x80\\) \\\\ libro)", "/Im1 Do", "/SMask", "(Celda)", "(Final)"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %q", want)
		}
	}
	if bytes.Index(data, []byte("(Final)")) < bytes.Index(data, []byte("(Celda)")) {
		t.Fatal("wrong spine order")
	}
}

func word(body string) map[string]string {
	return map[string]string{"word/document.xml": "<document><body>" + body + "</body></document>"}
}
func TestWordPaginationAndProbe(t *testing.T) {
	parts := word(`<p><r><rPr><b/><i/></rPr><t>Inicio</t><br type="page"/></r></p>` + strings.Repeat("<p><r><t>Linea</t></r></p>", 40))
	data := render(t, archive(t, media.DOCX, parts), media.DOCX, 3)
	if bytes.Count(data, []byte("(Linea)")) != 40 || !bytes.Contains(data, []byte("/F3 110 Tf")) {
		t.Fatal("lost text or style")
	}
	path := filepath.Join(t.TempDir(), "bad.pdf")
	cases := [][]byte{data[:len(data)-1], append(bytes.Clone(data), '!'), []byte("%PDF-1.7\n%%EOF")}
	for _, key := range []string{"/Count 3", "/Type /Page ", "/Length ", "(Inicio)", "xref\n", "startxref\n"} {
		i := bytes.Index(data, []byte(key))
		if i < 0 {
			t.Fatal(key)
		}
		bad := bytes.Clone(data)
		bad[i+len(key)-1] ^= 1
		cases = append(cases, bad)
	}
	for i, bad := range cases {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if n, err := ProbePDF(t.Context(), path); err == nil || n != 0 {
			t.Fatalf("accepted damaged PDF %d", i)
		}
	}
}

func workbookParts(cells string) map[string]string {
	return map[string]string{
		"xl/workbook.xml":            `<workbook><sheets><sheet name="Datos" id="r1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/sheet1.xml" Type="worksheet"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   `<worksheet><sheetData><row r="1">` + cells + `</row></sheetData></worksheet>`,
		"xl/sharedStrings.xml":       `<sst><si><r><t>Ven</t></r><r><t>tas</t></r></si></sst>`,
	}
}

func TestSpreadsheetCachedValues(t *testing.T) {
	data := render(t, archive(t, media.XLSX, workbookParts(`<c r="A1" t="s"><v>0</v></c><c r="B1"><f>1+1</f><v>2</v></c>`)), media.XLSX, 1)
	for _, s := range []string{"(Datos)", "(Ventas)", "(2)"} {
		if !bytes.Contains(data, []byte(s)) {
			t.Error(s)
		}
	}
}

func TestRejectLossAndBadPackages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		f     media.Format
		parts map[string]string
	}{
		{"missing part", media.PPTX, nil},
		{"invalid XML", media.DOCX, word("<p>")},
		{"depth", media.DOCX, word(strings.Repeat("<p>", 129) + strings.Repeat("</p>", 129))},
		{"footnote", media.DOCX, word("<p><r><t>A</t><footnoteReference/></r></p>")},
		{"glyph", media.DOCX, word("<p><r><t>hola 漢字</t></r></p>")},
		{"missing image", media.DOCX, word("<p><r><drawing/></r></p>")},
		{"formula", media.XLSX, workbookParts("<c><f>1+2</f></c>")},
		{"bad index", media.XLSX, workbookParts(`<c t="s"><v>4</v></c>`)},
		{"duplicate cell", media.XLSX, workbookParts(`<c r="A1"/><c r="A1"/>`)},
		{"external", media.EPUB, epub(`<img src="https://example.invalid/test.png"/>`)},
		{"traversal", media.EPUB, epub(`<img src="../../fig.png"/>`)},
		{"video", media.EPUB, epub("<video/>")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := archive(t, tc.f, tc.parts)
			out := filepath.Join(t.TempDir(), "doc.pdf")
			if err := os.WriteFile(out, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := Write(t.Context(), file, out, tc.f); err == nil {
				t.Fatal("accepted invalid or unsupported document")
			}
			if got, err := os.ReadFile(out); err != nil || string(got) != "original" {
				t.Fatal("changed output on rejection")
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Write(ctx, "", "", media.DOCX); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ProbePDF(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSlideLayoutAndRejections(t *testing.T) {
	parts := map[string]string{
		"ppt/presentation.xml":            `<presentation><sldIdLst><sldId id="slide"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels": `<Relationships><Relationship Id="slide" Type="slide" Target="slides/s1.xml"/></Relationships>`,
		"ppt/slides/_rels/s1.xml.rels":    `<Relationships><Relationship Id="layout" Type="slideLayout" Target="../slideLayouts/layout.xml"/></Relationships>`,
		"ppt/slideLayouts/layout.xml":     `<sldLayout><cSld><spTree><sp><ph idx="1"/><xfrm><off x="914400" y="914400"/><ext cx="3657600" cy="914400"/></xfrm></sp></spTree></cSld></sldLayout>`,
	}
	const slide = "ppt/slides/s1.xml"
	const start = `<sld><cSld><spTree><sp><ph idx="1"/><txBody><p><r><t>Prueba</t></r></p></txBody></sp>`
	const end = `</spTree></cSld></sld>`
	parts[slide] = start + end
	data := render(t, archive(t, media.PPTX, parts), media.PPTX, 1)
	if !bytes.Contains(data, []byte("750 4470 Td (Prueba)")) {
		t.Fatal("incorrect inherited placeholder location")
	}
	for _, bad := range []string{`<graphicFrame><chart/></graphicFrame>`, `<sp><xfrm><off x="-914400"/><ext cx="914400" cy="914400"/></xfrm></sp>`, `<sp><ph idx="1"/><txBody><p><r><t>` + strings.Repeat("x", 300) + `</t></r></p></txBody></sp>`} {
		parts[slide] = start + bad + end
		if err := Write(t.Context(), archive(t, media.PPTX, parts), filepath.Join(t.TempDir(), "invalid.pdf"), media.PPTX); err == nil {
			t.Fatal("accepted unsupported slide content")
		}
	}
}

func TestNoSourceOverwrite(t *testing.T) {
	path := archive(t, media.DOCX, word("<p><r><t>hola</t></r></p>"))
	if err := Write(t.Context(), path, path, media.DOCX); err == nil {
		t.Fatal("replaced source document")
	}
}
