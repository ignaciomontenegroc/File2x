package imagepdf

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func roundTripImages() []image.Image {
	rgba := image.NewNRGBA(image.Rect(-3, 7, 10, 16))
	for y := 7; y < 16; y++ {
		for x := -3; x < 10; x++ {
			rgba.SetNRGBA(x, y, color.NRGBA{R: byte(x * 17), G: byte(y * 21), B: 243, A: byte((x + 3) * 21)})
		}
	}
	deep := image.NewNRGBA64(image.Rect(0, 0, 3, 2))
	deep.SetNRGBA64(0, 0, color.NRGBA64{R: 0x4201, G: 0xa208, B: 0x3f03, A: 0x8001})
	deep.SetNRGBA64(1, 0, color.NRGBA64{R: 0x34ef, G: 0x4213, B: 0x0f04, A: 0})
	deep.SetNRGBA64(1, 1, color.NRGBA64{R: 1, G: 311, B: 491, A: 65535})
	premultiplied := image.NewRGBA64(image.Rect(0, 0, 1, 2))
	premultiplied.SetRGBA64(0, 1, color.RGBA64{R: 21, G: 0x3456, B: 470, A: 0x7090})
	gray := image.NewGray16(image.Rect(0, 0, 7, 3))
	gray.SetGray16(6, 2, color.Gray16{Y: 40001})
	palette := image.NewPaletted(image.Rect(1, 4, 3, 5), color.Palette{
		color.NRGBA{R: 5, G: 255, B: 19}, color.NRGBA{R: 200, G: 70, B: 42, A: 173},
	})
	palette.SetColorIndex(2, 4, 1)
	ycc := image.NewYCbCr(image.Rect(0, 0, 5, 4), image.YCbCrSubsampleRatio420)
	ycc.Y[3], ycc.Cb[1], ycc.Cr[1] = 97, 131, 40
	return []image.Image{rgba, deep, premultiplied, gray, palette, ycc}
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	images := roundTripImages()
	path := filepath.Join(t.TempDir(), "images.pdf")
	const dpi = 317
	if err := Write(ctx, path, images, dpi); err != nil {
		t.Fatal(err)
	}
	count, err := Probe(ctx, path)
	if count != len(images) || err != nil {
		t.Fatalf("Probe = (%d, %v)", count, err)
	}
	for i, want := range images {
		got, gotDPI, err := Decode(ctx, path, i+1)
		if err != nil || gotDPI != dpi {
			t.Fatalf("Decode page %d: DPI %d, error %v", i+1, gotDPI, err)
		}
		bounds := want.Bounds()
		if got.Bounds() != image.Rect(0, 0, bounds.Dx(), bounds.Dy()) {
			t.Fatalf("page %d bounds = %v", i+1, got.Bounds())
		}
		for y := 0; y < bounds.Dy(); y++ {
			for x := 0; x < bounds.Dx(); x++ {
				pixel := got.At(x, y)
				original := want.At(x+bounds.Min.X, y+bounds.Min.Y)
				switch original := original.(type) {
				case color.NRGBA, color.NRGBA64:
					if straightColor(pixel) != straightColor(original) {
						t.Fatalf("page %d pixel (%d,%d) = %v, want %v", i+1, x, y, pixel, original)
					}
				default:
					r, g, b, a := original.RGBA()
					gr, gg, gb, ga := pixel.RGBA()
					if r != gr || g != gg || b != gb || a != ga {
						t.Fatalf("page %d pixel (%d,%d) = %v, want %v", i+1, x, y, pixel, original)
					}
				}
			}
		}
	}
	for _, page := range []int{0, -1, count + 1} {
		if img, dpi, err := Decode(ctx, path, page); img != nil || dpi != 0 || err == nil {
			t.Fatalf("out-of-range page %d returned (%v, %d, %v)", page, img, dpi, err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, snippet := range []string{"%PDF-1.7", "/Author (Ignacio Montenegro)", "/MediaBox [0 0 2.9526813880 2.0441640379]", "/SMask", "/BitsPerComponent 16"} {
		if !bytes.Contains(data, []byte(snippet)) {
			t.Errorf("output missing %q", snippet)
		}
	}
}

func TestWriteFailurePreservesDestination(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keep.pdf")
	original := []byte("keep this destination")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, 2, 3))
	want := ErrInvalid
	if err := Write(context.Background(), path, []image.Image{img, (*image.Gray)(nil)}, 144); !errors.Is(err, want) {
		t.Fatalf("Write error = %v, want %v", err, want)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Write(ctx, path, []image.Image{img}, 144); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Write error = %v", err)
	}
	if pages, err := Probe(ctx, path); pages != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Probe = (%d, %v)", pages, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("destination = (%q, %v)", got, err)
	}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 1 {
		t.Fatalf("left staged output after error: (%v, %v)", files, err)
	}
}

func streamFixture(dictionary string, payload []byte) string {
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(payload), dictionary, payload)
}

func pdfFixture(t *testing.T, objects ...string) string {
	t.Helper()
	objects = append(objects, "<< /Author (Ignacio Montenegro) >>")
	var file bytes.Buffer
	file.WriteString("%PDF-1.5\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = file.Len()
		fmt.Fprintf(&file, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	start := file.Len()
	fmt.Fprintf(&file, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&file, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&file, "trailer\n<< /Size %d /Root 1 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, len(objects), start)
	path := filepath.Join(t.TempDir(), "fixture.pdf")
	if err := os.WriteFile(path, file.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func flateFixture(t *testing.T, input []byte) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zlib.NewWriter(&data)
	if _, err := w.Write(input); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestReadExternalImagePDFs(t *testing.T) {
	const imageInfo = "/Subtype /Image /Width 3 /Height 2"
	packed := []byte{0xa0, 0x40} // 101xxxxx, 010xxxxx
	jpegSource := image.NewGray(image.Rect(0, 0, 3, 2))
	jpegSource.SetGray(0, 0, color.Gray{Y: 255})
	var compressed bytes.Buffer
	if err := jpeg.Encode(&compressed, jpegSource, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	jpegPixels, err := jpeg.Decode(bytes.NewReader(compressed.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, dict string
		payload    []byte
		first      color.Color
	}{
		{"raw packed and inverted", imageInfo + " /ColorSpace /DeviceGray /BitsPerComponent 1 /Decode [1 0]", packed, color.Gray{}},
		{"Flate packed PNG Up", imageInfo + " /ColorSpace /DeviceGray /BitsPerComponent 1 /Filter [/FlateDecode] /DecodeParms [<< /Predictor 15 /Columns 3 /BitsPerComponent 1 >>]", flateFixture(t, []byte{0, 0xa0, 2, 0xa0}), color.Gray{Y: 255}},
		{"Flate RGB TIFF", imageInfo + " /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /DecodeParms << /Predictor 2 /Columns 3 /Colors 3 >>", flateFixture(t, []byte{17, 31, 53, 7, 8, 9, 10, 11, 12, 20, 21, 22, 0, 0, 0, 0, 0, 0}), color.NRGBA{R: 17, G: 31, B: 53, A: 255}},
		{"JPEG", imageInfo + " /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode", compressed.Bytes(), jpegPixels.At(0, 0)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := pdfFixture(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Count 1 /Kids [3 0 R] /MediaBox [1 2 4 4] /Resources << /ProcSet [/PDF /ImageB] /XObject << /Img 6 0 R >> >> >>",
				"<< /Type /Pages /Parent 2 0 R /Count 1 /Kids [4 0 R] >>",
				"<< /Type /Page /Parent 3 0 R /Contents [5 0 R 7 0 R] >>",
				streamFixture("/Filter /FlateDecode", flateFixture(t, []byte("q 3 0 0 2 1 2 cm"))),
				streamFixture(tc.dict, tc.payload),
				streamFixture("", []byte("/#49mg Do Q")),
			)
			out, dpi, err := Decode(context.Background(), path, 1)
			if err != nil {
				t.Fatal(err)
			}
			if dpi != 72 || out.Bounds() != jpegSource.Bounds() {
				t.Fatalf("Decode = (%v, %d DPI)", out.Bounds(), dpi)
			}
			if actual := straightColor(out.At(0, 0)); actual != straightColor(tc.first) {
				t.Fatalf("pixel = %v, want %v", actual, tc.first)
			}
			var second *color.NRGBA
			switch tc.name {
			case "raw packed and inverted", "Flate packed PNG Up":
				second = &color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			case "Flate RGB TIFF":
				second = &color.NRGBA{R: 24, G: 39, B: 62, A: 255}
			}
			if second != nil {
				x, y := 1, 0
				if tc.name == "Flate packed PNG Up" {
					y = 1
				}
				if got := straightColor(out.At(x, y)); got != straightColor(*second) {
					t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, second)
				}
			}
		})
	}
}

func TestRejectsWholeDocument(t *testing.T) {
	validContent := streamFixture("", []byte("q 2 0 0 1 0 0 cm /I Do Q"))
	imageDict := "/Subtype /Image /Width 2 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8"
	validImage := streamFixture(imageDict, []byte{17, 34})
	corruptFlate := flateFixture(t, []byte{17, 23})
	corruptFlate[len(corruptFlate)-1] ^= 1
	for _, tc := range []struct {
		name, content, image, additions string
		want                            error
	}{
		{"text after image", streamFixture("", []byte("q 2 0 0 1 0 0 cm /I Do Q BT (text) Tj ET")), validImage, "", ErrUnsupported},
		{"clipped image", streamFixture("", []byte("q 1 0 0 1 0 0 cm /I Do Q")), validImage, "", ErrUnsupported},
		{"annotations", validContent, validImage, " /Annots []", ErrUnsupported},
		{"unsupported color space", validContent, strings.Replace(validImage, "DeviceGray", "DeviceCMYK", 1), "", ErrUnsupported},
		{"short palette", validContent, strings.Replace(validImage, "/DeviceGray", "[/Indexed /DeviceRGB 1 <abcdef>]", 1), "", ErrInvalid},
		{"bad palette size", validContent, strings.Replace(validImage, "/DeviceGray", "[/Indexed /DeviceGray 256 <00>]", 1), "", ErrInvalid},
		{"reversed key", validContent, streamFixture(imageDict+" /Mask [210 1]", []byte{17, 34}), "", ErrInvalid},
		{"oversized key", validContent, streamFixture(imageDict+" /Mask [0 256]", []byte{17, 34}), "", ErrInvalid},
		{"mask conflict", validContent, streamFixture(imageDict+" /Mask [2 4] /SMask 6 0 R", []byte{17, 34}), "", ErrUnsupported},
		{"recursive mask", validContent, streamFixture(imageDict+" /SMask 8 0 R", []byte{17, 34}), "", ErrUnsupported},
		{"short stream", validContent, strings.Replace(validImage, "/Length 2", "/Length 1", 1), "", ErrInvalid},
		{"corrupt checksum", validContent, streamFixture(imageDict+" /Filter /FlateDecode", corruptFlate), "", ErrInvalid},
		{"excess samples", validContent, streamFixture(imageDict+" /Filter /FlateDecode", flateFixture(t, []byte{17, 23, 45})), "", ErrInvalid},
		{"pixels exceed limit", validContent, strings.Replace(validImage, "/Width 2", "/Width 99999999", 1), "", ErrUnsupported},
		{"bad stream dimension", validContent, strings.Replace(validImage, "/Width 2", "/Width <<>>", 1), "", ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pdfFixture(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] /MediaBox [0 0 2 1] >>",
				"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /I 6 0 R >> >> /Contents 5 0 R >>",
				"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /I 8 0 R >> >> /Contents 7 0 R"+tc.additions+" >>",
				validContent, validImage, tc.content, tc.image,
			)
			if pages, err := Probe(context.Background(), path); pages != 0 || !errors.Is(err, tc.want) {
				t.Fatalf("Probe = (%d, %v), want %v", pages, err, tc.want)
			}
			if img, dpi, err := Decode(context.Background(), path, 1); img != nil || dpi != 0 || !errors.Is(err, tc.want) {
				t.Fatalf("Decode = (%v, %d, %v), want %v", img, dpi, err, tc.want)
			}
		})
	}
}

func TestRejectsBrokenPageTrees(t *testing.T) {
	for _, tc := range []struct{ name, tree string }{
		{"cycle", "<< /Type /Pages /Count 1 /Kids [2 0 R] >>"},
		{"missing object", "<< /Type /Pages /Count 1 /Kids [14 0 R] >>"},
		{"repeated child", "<< /Type /Pages /Count 2 /Kids [3 0 R 3 0 R] >>"},
		{"false count", "<< /Type /Pages /Count 2 /Kids [3 0 R] >>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pdfFixture(t,
				"<< /Type /Catalog /Pages 2 0 R >>", tc.tree,
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 1 1] /Resources << /XObject << /I 5 0 R >> >> /Contents 4 0 R >>",
				streamFixture("", []byte("/I Do")),
				streamFixture("/Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceGray", []byte{12}),
			)
			if pages, err := Probe(context.Background(), path); pages != 0 || !errors.Is(err, ErrInvalid) {
				t.Fatalf("Probe = (%d, %v)", pages, err)
			}
		})
	}
}
