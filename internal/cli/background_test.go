package cli

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestStandaloneSVGBackground(t *testing.T) {
	dir := standalone(t)
	src := writeNativeFixture(t, filepath.Join(dir, "shapes.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 10">
		<rect x="10" width="10" height="10" fill="#ff0000" fill-opacity="0.5"/>
		<rect x="20" width="10" height="10" fill="#00ff00"/>
		<rect x="30" width="10" height="10" fill="#ffffff"/>
	</svg>`))
	for _, tc := range []struct {
		name string
		size []string
	}{
		{"default", nil},
		{"resized", []string{"--width", "80"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			render := func(name string, flags ...string) image.Image {
				t.Helper()
				out := filepath.Join(dir, tc.name+"-"+name+".png")
				convertStandalone(t, src, out, media.PNG, append(flags, tc.size...)...)
				raw, err := os.ReadFile(out)
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				return img
			}
			base := render("base")
			clear := render("clear", "--background", "transparent")
			flat := render("flat", "--background", "#123456")
			b := base.Bounds()
			if clear.Bounds() != b || flat.Bounds() != b || (tc.size != nil && b != image.Rect(0, 0, 80, 20)) {
				t.Fatalf("unexpected bounds: base %v, transparent %v, flat %v", b, clear.Bounds(), flat.Bounds())
			}
			pixel := func(i int) color.NRGBA {
				return color.NRGBAModel.Convert(base.At((2*i+1)*b.Dx()/8, b.Dy()/2)).(color.NRGBA)
			}
			if pixel(0).A != 0 || pixel(2) != (color.NRGBA{0, 255, 0, 255}) || pixel(3) != (color.NRGBA{255, 255, 255, 255}) {
				t.Fatalf("unexpected gap, green or white: %v %v %v", pixel(0), pixel(2), pixel(3))
			}
			if p := pixel(1); p.R < 254 || p.G != 0 || p.B != 0 || p.A < 127 || p.A > 128 {
				t.Fatalf("expected half-transparent red, got %v", p)
			}

			want := image.NewRGBA(b)
			draw.Draw(want, b, image.NewUniform(color.RGBA{0x12, 0x34, 0x56, 255}), image.Point{}, draw.Src)
			draw.Draw(want, b, base, image.Point{}, draw.Over)
			for y := range b.Dy() {
				for x := range b.Dx() {
					if base.At(x, y) != clear.At(x, y) {
						t.Fatalf("transparent differs from default at (%d,%d)", x, y)
					}
					got := color.RGBAModel.Convert(flat.At(x, y)).(color.RGBA)
					w := want.RGBAAt(x, y)
					tol := 0.0
					if _, _, _, a := base.At(x, y).RGBA(); a > 0 && a < 65535 {
						tol = 1
					}
					if got.A != 255 || math.Abs(float64(got.R)-float64(w.R)) > tol ||
						math.Abs(float64(got.G)-float64(w.G)) > tol || math.Abs(float64(got.B)-float64(w.B)) > tol {
						t.Fatalf("flat pixel (%d,%d): got %v, want %v", x, y, got, w)
					}
				}
			}
		})
	}
}

func TestStandaloneBackgroundValidation(t *testing.T) {
	dir := standalone(t)
	src := writeNativeFixture(t, filepath.Join(dir, "logo.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="2"/></svg>`))
	wave := writeNativeFixture(t, filepath.Join(dir, "tone.wav"), standaloneWave())
	for _, tc := range []struct{ input, format, value string }{
		{src, "png", ""}, {src, "png", " "}, {src, "png", "#12gg00"},
		{src, "png", "url(example)"}, {src, "jpg", "transparent"}, {src, "heic", "#1234"},
		{wave, "flac", "white"},
	} {
		out := filepath.Join(dir, "existing."+tc.format)
		writeNativeFixture(t, out, []byte("keep"))
		args := []string{tc.format, tc.input, "--background", tc.value, "-o", out, "--overwrite", "--json"}
		err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), args)
		if apperr.KindOf(err) != apperr.KindInvalidInput {
			t.Errorf("expected invalid background for %v, got %v", args, err)
		}
		if got, err := os.ReadFile(out); err != nil || string(got) != "keep" {
			t.Fatalf("rejected conversion changed %s: %q, %v", out, got, err)
		}
	}
}
