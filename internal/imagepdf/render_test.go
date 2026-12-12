package imagepdf

import (
	"bytes"
	"context"
	"encoding/ascii85"
	"errors"
	"image"
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/nativedoc"
)

const latinResources = "<< /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >> >> >>"

func pageFixture(t *testing.T, program string) string {
	t.Helper()
	return pdfFixture(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] /MediaBox [0 0 320 100] /Resources "+latinResources+" >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		streamFixture("", []byte(program)))
}

func inkCount(img image.Image, area image.Rectangle) int {
	area = area.Intersect(img.Bounds())
	count := 0
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if min(r, g, b) < 0xc000 {
				count++
			}
		}
	}
	return count
}

func TestRenderedOfficeDocuments(t *testing.T) {
	for _, f := range []media.Format{media.DOCX, media.XLSX, media.PPTX} {
		t.Run(string(f), func(t *testing.T) {
			input := filepath.Join("..", "media", "testdata", "strict", "hyperlink."+string(f))
			det, err := media.DetectWithOptions(input, media.DetectOptions{Office: media.OfficeLinkPolicy{AllowHTTPS: true}})
			if err != nil || det.Format != f || len(det.SecurityRisks) > 0 {
				t.Fatalf("fixture preflight: %+v, %v", det, err)
			}
			path := filepath.Join(t.TempDir(), "native.pdf")
			if err := nativedoc.Write(t.Context(), input, path, f); err != nil {
				t.Fatal(err)
			}
			if n, err := ProbeRendered(t.Context(), path); err != nil || n != 1 {
				t.Fatalf("ProbeRendered = %d, %v", n, err)
			}
			if _, err := Probe(t.Context(), path); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("lossless probe accepted a text document: %v", err)
			}
			img, err := Render(t.Context(), path, 1, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := inkCount(img, img.Bounds()); got < 300 {
				t.Fatalf("document has only %d ink pixels", got)
			}
		})
	}
}

func TestRenderSpanishTextAndPositioning(t *testing.T) {
	// ReportLab-style outer ASCII85 wrapper and a font object shared by
	// reference. Literal octals and hex bytes represent the same WinAnsi text.
	program := []byte("1 0 0 1 0 0 cm BT /F1 30 Tf 40 TL ET\n" +
		"BT 1 0 0 1 10 61 Tm (\\241A\\361o! \\277S\\355?) Tj T* [<a141f16f2120> 0 <bf53ed3f>] TJ ET")
	data := flateFixture(t, program)
	buf := make([]byte, ascii85.MaxEncodedLen(len(data)))
	n := ascii85.Encode(buf, data)
	path := pdfFixture(t,
		"<< /Type /Catalog /Pages 2 0 R /OpenAction [3 0 R /Fit] >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font 5 0 R >> /MediaBox [0 0 200 100] /Contents 4 0 R >>",
		streamFixture("/Filter [/ASCII85Decode /FlateDecode]", append(buf[:n], '~', '>')),
		"<< /F1 6 0 R >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	img, err := Render(t.Context(), path, 1, 144)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 400, 200) {
		t.Fatal(img.Bounds())
	}
	pix := img.(*image.RGBA)
	if !bytes.Equal(pix.Pix[16*pix.Stride:96*pix.Stride], pix.Pix[96*pix.Stride:176*pix.Stride]) {
		t.Fatal("literal and hex strings differ, or T* moved relative to the wrong matrix")
	}
	// The tilde must be above the lowercase x-height, with ink on the
	// baseline below. A missing accent or a block placeholder fails this.
	for _, box := range []image.Rectangle{image.Rect(85, 32, 110, 42), image.Rect(85, 55, 110, 78), image.Rect(20, 78, 37, 88)} {
		if inkCount(img, box) < 5 {
			t.Errorf("missing Spanish glyph detail in %v", box)
		}
	}
}

func TestRenderAlphabet(t *testing.T) {
	for code := 32; code <= 255; code++ {
		if code == 127 || code >= 128 && code < 160 && winSpecial[code-128] == 0 {
			continue
		}
		f := simpleFont{winAnsi: true}
		ch := f.character(byte(code))
		glyph, ok := letters[ch]
		if !ok || len(glyph) == 0 && ch != ' ' && ch != '\u00a0' || advances[ch][0] <= 0 {
			t.Errorf("missing letter or width for %q", ch)
		}
		for _, line := range glyph {
			if len(line.points) < 2 || len(line.points) > 32 {
				t.Errorf("invalid stroke for %q", ch)
			}
		}
	}
	// A tilde should add ink above a lowercase n.
	const regular = "BT /F1 40 Tf 10 20 Td ("
	render := func(text string) *image.RGBA {
		img, err := Render(t.Context(), pageFixture(t, regular+text+") Tj ET"), 1, 72)
		if err != nil {
			t.Fatal(err)
		}
		return img.(*image.RGBA)
	}
	a, b := render("n"), render("\\361")
	if bytes.Equal(a.Pix, b.Pix) || inkCount(a, image.Rect(10, 49, 32, 57)) != 0 || inkCount(b, image.Rect(10, 49, 32, 57)) < 10 {
		t.Fatal("tilde does not distinguish ñ from n")
	}
}

func TestRenderMixedPages(t *testing.T) {
	path := pdfFixture(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] /MediaBox [0 0 100 60] /Resources << /XObject << /A 7 0 R /B 8 0 R >> /ExtGState << /half << /ca .5 >> >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents [5 0 R 6 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /CropBox [10 5 70 45] /Rotate 90 /Contents 9 0 R >>",
		streamFixture("", []byte("0 0 1 rg 0 0 100 60 re f q 40 0 0 40 10 10 cm /A Do")),
		streamFixture("", []byte("Q q 20 0 0 20 60 20 cm /B Do Q q /half gs 1 0 0 rg 80 0 20 60 re f Q")),
		streamFixture("/Subtype /Image /Width 1 /Height 2 /BitsPerComponent 8 /ColorSpace /DeviceRGB", []byte{255, 0, 0, 0, 255, 0}),
		streamFixture("/Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceRGB /SMask 10 0 R", []byte{255, 255, 0}),
		streamFixture("", []byte("0 1 0 rg 10 5 10 20 re f")),
		streamFixture("/Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceGray", []byte{128}))
	if n, err := ProbeRendered(t.Context(), path); n != 2 || err != nil {
		t.Fatalf("ProbeRendered = %d, %v", n, err)
	}
	first, err := Render(t.Context(), path, 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		x, y int
		want color.RGBA
	}{
		{0, 0, color.RGBA{0, 0, 255, 255}}, {20, 20, color.RGBA{255, 0, 0, 255}}, {20, 40, color.RGBA{0, 255, 0, 255}},
		{70, 30, color.RGBA{128, 128, 127, 255}}, {90, 30, color.RGBA{128, 0, 127, 255}},
	} {
		if got := first.At(tc.x, tc.y); got != tc.want {
			t.Errorf("pixel %d,%d = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
	second, err := Render(t.Context(), path, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Bounds() != image.Rect(0, 0, 80, 120) || second.At(39, 19) != (color.RGBA{0, 255, 0, 255}) || second.At(40, 20) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("wrong cropped / rotated page: %v, %v, %v", second.Bounds(), second.At(39, 19), second.At(40, 20))
	}
}

func TestRenderPaths(t *testing.T) {
	path := pageFixture(t, "1 0 0 rg 0 0 80 80 re 20 20 40 40 re f* "+
		"q 90 0 40 100 re W n 0 0 1 rg 80 0 60 100 re f Q "+
		"0 1 0 RG 4 w 150 10 m 150 90 230 90 230 10 c S "+
		"240 10 m 260 70 l 280 10 l h B")
	img, err := Render(t.Context(), path, 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	white := color.RGBA{255, 255, 255, 255}
	red := color.RGBA{255, 0, 0, 255}
	green := color.RGBA{0, 255, 0, 255}
	clearPage, err := RenderTransparent(t.Context(), path, 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	if clearPage.At(5, 50) != red || clearPage.At(30, 50) != (color.RGBA{}) {
		t.Fatal("transparent rendering lost the red path or filled its hole")
	}
	for _, tc := range []struct {
		x, y int
		want color.RGBA
	}{
		{5, 50, red}, {30, 50, white}, {89, 50, white}, {110, 50, color.RGBA{0, 0, 255, 255}}, {130, 50, white},
		{190, 30, green}, {190, 25, white}, {260, 70, red}, {260, 90, green},
	} {
		if got := img.At(tc.x, tc.y); got != tc.want {
			t.Errorf("pixel %d,%d = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestRenderInterpolatedMask(t *testing.T) {
	path := pdfFixture(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 4 1] /Resources << /XObject << /I 5 0 R >> >> /Contents 4 0 R >>",
		streamFixture("", []byte("4 0 0 1 0 0 cm /I Do")),
		streamFixture("/Subtype /Image /Width 2 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceRGB /SMask 6 0 R /Interpolate true", []byte{255, 0, 0, 0, 0, 255}),
		streamFixture("/Subtype /Image /Width 2 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceGray", []byte{255, 0}))
	img, err := Render(t.Context(), path, 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	clearPage, err := RenderTransparent(t.Context(), path, 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	for x, g := range []byte{0, 64, 191, 255} {
		if got := clearPage.At(x, 0); got != (color.RGBA{255 - g, 0, 0, 255 - g}) {
			t.Errorf("transparent pixel %d: %v", x, got)
		}
		if got := img.At(x, 0); got != (color.RGBA{255, g, g, 255}) {
			t.Errorf("pixel %d: %v", x, got)
		}
	}
}

func TestRenderFontWidthsAndRejections(t *testing.T) {
	withFont := func(font string) string {
		return pdfFixture(t,
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 50] /Resources << /Font << /F 5 0 R >> >> /Contents 4 0 R >>",
			streamFixture("", []byte("BT /F 20 Tf 10 10 Td [(I) -500 (I)] TJ ET")),
			"<< /Type /Font "+font+" >>")
	}
	img, err := Render(t.Context(), withFont("/Subtype /TrueType /BaseFont /ArialMT /Encoding /WinAnsiEncoding /FirstChar 73 /LastChar 73 /Widths [1000]"), 1, 72)
	if err != nil {
		t.Fatal(err)
	}
	if inkCount(img, image.Rect(19, 25, 21, 40)) < 10 || inkCount(img, image.Rect(49, 25, 51, 40)) < 10 || inkCount(img, image.Rect(22, 25, 48, 40)) != 0 {
		t.Fatal("explicit character width or TJ adjustment ignored")
	}
	for _, font := range []string{
		"/Subtype /Type0 /BaseFont /Helvetica /Encoding /Identity-H",
		"/Subtype /Type1 /BaseFont /Symbol",
		"/Subtype /Type1 /BaseFont /Helvetica /Encoding << /Differences [73 /X] >>",
	} {
		if n, err := ProbeRendered(t.Context(), withFont(font)); n != 0 || !errors.Is(err, ErrUnsupported) {
			t.Errorf("accepted %q: %d, %v", font, n, err)
		}
	}
}

func TestRenderRejectsUnsupportedOrBrokenPrograms(t *testing.T) {
	for _, tc := range []struct {
		program string
		want    error
	}{
		{"BT /F1 14 Tf (x) Tj", ErrInvalid},
		{"BT /F1 12 Tf [() /bad] TJ ET", ErrInvalid},
		{"BT /F1 12 Tf 7 Tr (x) Tj ET", ErrUnsupported},
		{"BT /F1 12 Tf <81> Tj ET", ErrUnsupported},
		{"0 0 m 0 10 l 10 10 l W n", ErrUnsupported},
		{"0 0 5 5 re f /Gradient sh", ErrUnsupported},
		{"BI /W 2 /H 2 ID abc EI", ErrUnsupported},
		{"10000 0 0 10000 0 0 cm 10000 0 0 10000 0 0 cm", ErrUnsupported},
		{strings.Repeat("q ", maxSyntaxDepth+1), ErrUnsupported},
		{strings.Repeat("1 1 1 1 re ", maxPathPoints/4+1) + "f", ErrUnsupported},
	} {
		path := pdfFixture(t,
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] /MediaBox [0 0 10 10] /Resources "+latinResources+" >>",
			"<< /Type /Page /Parent 2 0 R >>", "<< /Type /Page /Parent 2 0 R /Contents 5 0 R >>", streamFixture("", []byte(tc.program)))
		if n, err := ProbeRendered(t.Context(), path); n != 0 || !errors.Is(err, tc.want) {
			t.Errorf("probe %.35q: %d, %v", tc.program, n, err)
		}
		if img, err := Render(t.Context(), path, 1, 72); img != nil || !errors.Is(err, tc.want) {
			t.Errorf("render %.35q: %v", tc.program, err)
		}
	}
}

func TestRenderLimitsAndCancellation(t *testing.T) {
	path := pageFixture(t, "0 0 10 10 re f")
	for _, params := range [][2]int{{0, 72}, {-1, 144}, {2, 72}, {1, -1}, {1, maxRenderDPI + 1}} {
		if img, err := Render(t.Context(), path, params[0], params[1]); img != nil || err == nil {
			t.Fatalf("accepted %v", params)
		}
	}
	huge := pdfFixture(t, "<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Count 1 /Kids [3 0 R] >>", "<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox [0 0 14400 14400] >>")
	if img, err := Render(t.Context(), huge, 1, 144); img != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("page pixel limit: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if img, err := Render(ctx, path, 1, 144); img != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled render: %v", err)
	}
	if n, err := ProbeRendered(ctx, path); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled probe: %v", err)
	}
}
