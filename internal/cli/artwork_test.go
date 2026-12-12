package cli

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func readArtworkPNG(t *testing.T, path string) image.Image {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestStandaloneSVGGradient(t *testing.T) {
	dir := standalone(t)
	original := []byte(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:c2pa="http://c2pa.org/manifest" viewBox="0 0 100 10">
	  <metadata><c2pa:manifest>QUJD
	    RA==</c2pa:manifest></metadata>
	  <defs><linearGradient id="fade">
	    <stop offset="0%" stop-color="#ff0000" stop-opacity="0"/>
	    <stop offset="100%" stop-color="#ff0000"/>
	  </linearGradient></defs>
	  <rect width="100" height="10" fill="url(#fade)"/>
	</svg>`)
	src := writeNativeFixture(t, filepath.Join(dir, "fade.svg"), original)
	dst := filepath.Join(dir, "fade.png")
	result := runStandalone(t, "png", src, "--width", "100", "-o", dst)
	if !bytes.Contains(result, []byte("Content Credentials")) {
		t.Fatal("missing metadata notice")
	}
	img := readArtworkPNG(t, dst)
	for _, x := range []int{0, 49, 99} {
		col := color.NRGBAModel.Convert(img.At(x, 5)).(color.NRGBA)
		expected := (2*x + 1) * 255 / 200
		if int(col.A) < expected-2 || int(col.A) > expected+2 || col.G != 0 || col.B != 0 || (col.A > 0 && col.R < 251) {
			t.Fatalf("gradient pixel %d: %v", x, col)
		}
	}
	if data, err := os.ReadFile(src); err != nil || !bytes.Equal(data, original) {
		t.Fatal("modified the original SVG")
	}
}

func TestStandaloneLargeSVG(t *testing.T) {
	dir := standalone(t)
	src := writeNativeFixture(t, filepath.Join(dir, "large.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12000" height="6000">
		<rect x="6000" width="6000" height="6000" fill="#2277ee"/>
	</svg>`))
	for _, tc := range []struct {
		name string
		args []string
		want image.Rectangle
	}{
		{"width", []string{"--width", "32"}, image.Rect(0, 0, 32, 16)},
		{"height", []string{"--height", "10"}, image.Rect(0, 0, 20, 10)},
		{"fit", []string{"--width", "128", "--height", "32"}, image.Rect(0, 0, 64, 32)},
	} {
		dst := filepath.Join(dir, tc.name+".png")
		convertStandalone(t, src, dst, media.PNG, tc.args...)
		img := readArtworkPNG(t, dst)
		if img.Bounds() != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, img.Bounds(), tc.want)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatalf("%s: lost transparent background", tc.name)
		}
		if c := color.NRGBAModel.Convert(img.At(tc.want.Dx()-1, 0)); c != (color.NRGBA{0x22, 0x77, 0xee, 255}) {
			t.Fatalf("%s: right edge is %v", tc.name, c)
		}
	}
	icon := filepath.Join(dir, "large.ico")
	convertStandalone(t, src, icon, media.ICO, "--icon-sizes", "16,48")
	for _, args := range [][]string{nil, {"--width", "9000"}, {"--width", "8000"}} {
		dst := filepath.Join(dir, "oversize.png")
		err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), append([]string{"png", src, "-o", dst}, args...))
		if err == nil || !strings.Contains(err.Error(), "SVG raster exceeds") {
			t.Fatalf("expected SVG raster limit for %v, got %v", args, err)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("oversized output was published: %v", err)
		}
	}
}

func TestStandaloneIconSet(t *testing.T) {
	dir := standalone(t)
	svg := writeNativeFixture(t, filepath.Join(dir, "logo.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 2"><rect width="4" height="2" fill="#2277ee"/></svg>`))
	icon := filepath.Join(dir, "icons.ico")
	convertStandalone(t, svg, icon, media.ICO, "--icon-sizes", "48,16,256")
	var info struct{ Metadata engine.ProbeInfo }
	if err := json.Unmarshal(runStandalone(t, "info", icon), &info); err != nil {
		t.Fatal(err)
	}
	want := [][2]int{{48, 48}, {16, 16}, {256, 256}}
	if info.Metadata.Items != 3 || !slices.Equal(info.Metadata.IconSizes, want) {
		t.Fatalf("icon order or dimensions: %+v", info.Metadata)
	}
	pngPath := filepath.Join(dir, "second.png")
	convertStandalone(t, icon, pngPath, media.PNG, "--select", "2")
	img := readArtworkPNG(t, pngPath)
	if img.Bounds() != image.Rect(0, 0, 16, 16) {
		t.Fatal(img.Bounds())
	}
	for y := 0; y < 16; y++ {
		_, _, _, alpha := img.At(8, y).RGBA()
		if (y >= 4 && y < 12) != (alpha == 65535) {
			t.Errorf("unexpected padding at row %d: alpha %d", y, alpha)
		}
	}
	// Generating a new size from raster content should fill the canvas as well.
	painted := filepath.Join(dir, "colored.ico")
	convertStandalone(t, pngPath, painted, media.ICO, "--icon-sizes", "32", "--background", "#ff8800")
	out := filepath.Join(dir, "painted.png")
	convertStandalone(t, painted, out, media.PNG)
	if p := color.NRGBAModel.Convert(readArtworkPNG(t, out).At(0, 0)); p != (color.NRGBA{255, 136, 0, 255}) {
		t.Fatalf("custom background: %v", p)
	}
	for _, args := range [][]string{
		{"ico", svg, "--icon-sizes", "0"}, {"ico", svg, "--icon-sizes", "16,16"},
		{"ico", svg, "--icon-sizes", "257"}, {"ico", svg, "--icon-sizes", "16,,32"},
		{"ico", svg, "--icon-sizes", "16", "--height", "4"}, {"png", svg, "--icon-sizes", "16"},
	} {
		bad := filepath.Join(dir, "invalid."+args[0])
		err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), append(args, "-o", bad))
		if apperr.KindOf(err) != apperr.KindInvalidInput {
			t.Fatalf("expected invalid input for %v, got %v", args, err)
		}
		if _, err := os.Stat(bad); !os.IsNotExist(err) {
			t.Fatalf("published invalid output: %v", err)
		}
	}
}

func TestStandalonePhotoRotation(t *testing.T) {
	dir := standalone(t)
	// Two color bands, with orientation 6 (90 degrees clockwise) in APP1.
	src := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 32 {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 16 {
				c = color.RGBA{0, 0, 255, 255}
			}
			src.SetRGBA(x, y, c)
		}
	}
	var data bytes.Buffer
	if err := jpeg.Encode(&data, src, &jpeg.Options{Quality: 96}); err != nil {
		t.Fatal(err)
	}
	exif := []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	header := []byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(2 + len(exif))}
	photo := writeNativeFixture(t, filepath.Join(dir, "sideways.jpg"), append(append(header, exif...), data.Bytes()[2:]...))
	var info struct{ Metadata engine.ProbeInfo }
	if err := json.Unmarshal(runStandalone(t, "info", photo), &info); err != nil {
		t.Fatal(err)
	}
	p := info.Metadata
	if p.Width != 16 || p.Height != 32 || p.Orientation != 6 {
		t.Fatalf("orientation missing: %+v", p)
	}
	var stdout bytes.Buffer
	if err := New(&stdout, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), []string{"info", photo}); err != nil || !strings.Contains(stdout.String(), "16 x 32 pixels") {
		t.Fatalf("display dimensions: %v, %s", err, stdout.String())
	}
	out := filepath.Join(dir, "upright.png")
	convertStandalone(t, photo, out, media.PNG, "--width", "8")
	upright := readArtworkPNG(t, out)
	if upright.Bounds() != image.Rect(0, 0, 8, 16) {
		t.Fatal(upright.Bounds())
	}
	top, _, _, _ := upright.At(4, 2).RGBA()
	_, _, bottom, _ := upright.At(4, 13).RGBA()
	if top < 60000 || bottom < 60000 {
		t.Fatal("photo orientation was not applied before resizing")
	}
}
