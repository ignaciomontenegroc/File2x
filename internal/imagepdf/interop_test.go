package imagepdf

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestIndexedTransparency(t *testing.T) {
	table := []byte{0, 40, 41, 92, 10, 255, 145, 39, 15}
	for _, tc := range []struct{ name, lookup string }{
		{"hex", "<0028 29 5c0aff 91270f>"},
		{"literal", `(\000\(\)\\\n\377\221\047\017)`},
		{"stream", "6 0 R"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pdfFixture(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 1.5 0.5] /Resources << /XObject << /I 5 0 R >> >> /Contents 4 0 R >>",
				streamFixture("", []byte("q 1.5 0 0 .5 0 0 cm /I Do Q")),
				streamFixture("/Subtype /Image /Width 3 /Height 1 /BitsPerComponent 2 /ColorSpace [/Indexed /DeviceRGB 2 "+tc.lookup+"] /Mask [1 1] /Decode [0 3]", []byte{0x18}),
				streamFixture("/Filter /FlateDecode", flateFixture(t, table)),
			)
			img, dpi, err := Decode(context.Background(), path, 1)
			if err != nil || dpi != 144 {
				t.Fatalf("Decode: DPI %d, error %v", dpi, err)
			}
			for x, a := range []uint8{255, 0, 255} {
				want := color.NRGBA{R: table[3*x], G: table[3*x+1], B: table[3*x+2], A: a}
				if got := img.At(x, 0); got != want {
					t.Errorf("pixel %d = %v, want %v", x, got, want)
				}
			}
		})
	}
}

// The color-key ranges apply to raw samples before the Decode array.
func TestColorKeyBeforeDecode(t *testing.T) {
	path := pdfFixture(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 2 1] /Resources << /XObject << /I 5 0 R >> >> /Contents 4 0 R >>",
		streamFixture("", []byte("2 0 0 1 0 0 cm /I Do")),
		streamFixture("/Subtype /Image /Width 2 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceRGB /Mask [1 2 4 4 5 6] /Decode [1 0 0 1 0 1]", []byte{2, 4, 5, 2, 4, 7}),
	)
	img, _, err := Decode(context.Background(), path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if img.At(0, 0) != (color.NRGBA{R: 253, G: 4, B: 5}) || img.At(1, 0) != (color.NRGBA{R: 253, G: 4, B: 7, A: 255}) {
		t.Fatalf("unexpected colors %v, %v", img.At(0, 0), img.At(1, 0))
	}
}

// Put the PDF's actual compressed bytes in PNG chunks. The standard library
// decoder checks the row filters, byte order and channel layout independently
// of our own raster decoder.
func TestWriterPNGInteroperability(t *testing.T) {
	ctx := context.Background()
	input := roundTripImages()[1].(*image.NRGBA64)
	path := filepath.Join(t.TempDir(), "deep.pdf")
	if err := Write(ctx, path, []image.Image{input}, 600); err != nil {
		t.Fatal(err)
	}
	doc, _, err := openPDF(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	var rgb, mask image.Image
	for _, obj := range doc.objects {
		dict, ok := obj.value.(dict)
		if !ok || dict["Subtype"] != name("Image") {
			continue
		}
		var buf bytes.Buffer
		buf.WriteString("\x89PNG\r\n\x1a\n")
		chunk := func(kind string, data []byte) {
			buf.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
			start := buf.Len()
			buf.WriteString(kind)
			buf.Write(data)
			buf.Write(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(buf.Bytes()[start:])))
		}
		header := binary.BigEndian.AppendUint32(nil, uint32(input.Rect.Dx()))
		header = binary.BigEndian.AppendUint32(header, uint32(input.Rect.Dy()))
		var kind byte
		if dict["ColorSpace"] == name("DeviceRGB") {
			kind = 2
		}
		chunk("IHDR", append(header, 16, kind, 0, 0, 0))
		chunk("IDAT", obj.data)
		chunk("IEND", nil)
		img, err := png.Decode(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if kind == 2 {
			rgb = img
		} else {
			mask = img
		}
	}
	if rgb == nil || mask == nil {
		t.Fatal("missing RGB plane or alpha mask")
	}
	for y := range input.Rect.Dy() {
		for x := range input.Rect.Dx() {
			r, g, b, _ := rgb.At(x, y).RGBA()
			a, _, _, _ := mask.At(x, y).RGBA()
			got := color.NRGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: uint16(a)}
			if want := input.NRGBA64At(x, y); got != want {
				t.Fatalf("pixel (%d, %d) = %v, want %v", x, y, got, want)
			}
		}
	}
}

func TestRejectsMisplacedXrefAndUndeclaredData(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"offset in preceding whitespace", "", ""},
		{"hidden stream data", "A\nendstream       ", "A\n%extra\nendstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pdfFixture(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 1 1] /Resources << /XObject << /I 5 0 R >> >> /Contents 4 0 R >>",
				streamFixture("", []byte("/I Do")),
				streamFixture("/Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceGray", []byte("A"))+"       ",
			)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.from == "" {
				offset := bytes.Index(raw, []byte("2 0 obj"))
				tc.from = fmt.Sprintf("%010d 00000 n", offset)
				tc.to = fmt.Sprintf("%010d 00000 n", offset-1)
			}
			if !bytes.Contains(raw, []byte(tc.from)) || len(tc.from) != len(tc.to) {
				t.Fatalf("invalid fixture marker %q", tc.from)
			}
			if err := os.WriteFile(path, bytes.Replace(raw, []byte(tc.from), []byte(tc.to), 1), 0600); err != nil {
				t.Fatal(err)
			}
			if n, err := Probe(context.Background(), path); n != 0 || !errors.Is(err, ErrInvalid) {
				t.Fatalf("Probe = %d, %v", n, err)
			}
		})
	}
}
