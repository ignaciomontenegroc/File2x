package engine

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestMOVLimitationsForProbe(t *testing.T) {
	route, ok := (BuiltinRegistry{}).FindRoute(media.MOV, media.MP4)
	if !ok || len(route.Limitations) == 0 {
		t.Fatal("missing MOV to MP4 catalog limitations")
	}
	for tracks, want := range map[int][]string{
		0: nil,
		1: {"The MP4 excludes 1 QuickTime timed metadata track."},
		5: {"The MP4 excludes 5 QuickTime timed metadata tracks."},
	} {
		got := route.LimitationsForProbe(ProbeInfo{Format: media.MOV, timedMetadataTracks: tracks})
		if !slices.Equal(got, want) {
			t.Errorf("%d timed metadata tracks: got %q, want %q", tracks, got, want)
		}
	}
}

func TestResizeLinearLightAndAlpha(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{0, 0, 0, 255})
	src.SetNRGBA(1, 0, color.NRGBA{255, 255, 255, 255})
	got, err := resizeImage(t.Context(), src, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(got.At(0, 0)).(color.NRGBA); c.R != 188 || c.G != 188 || c.B != 188 || c.A != 255 {
		t.Fatalf("midpoint in sRGB %+v", c)
	}
	src.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 0})
	src.SetNRGBA(1, 0, color.NRGBA{0, 0, 255, 255})
	got, err = resizeImage(t.Context(), src, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(got.At(0, 0)).(color.NRGBA); c.R != 0 || c.G != 0 || c.B != 255 || c.A != 128 {
		t.Fatalf("halo: %+v", c)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = resizeImage(ctx, src, 4, 2); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestBMPVariants(t *testing.T) {
	for _, depth := range []int{1, 4, 8, 16, 24, 32} {
		var b bytes.Buffer
		var h [54]byte
		le := binary.LittleEndian
		copy(h[:], "BM")
		le.PutUint32(h[14:], 40)
		le.PutUint32(h[18:], 1)
		le.PutUint32(h[22:], 0xffffffff)
		le.PutUint16(h[26:], 1)
		le.PutUint16(h[28:], uint16(depth))
		row := []byte{0, 0, 255, 0}
		offset := 54
		if depth <= 8 {
			le.PutUint32(h[46:], 1)
			offset += 4
			row[2] = 0
		}
		if depth == 16 {
			row[1] = 0x7c
		}
		le.PutUint32(h[10:], uint32(offset))
		le.PutUint32(h[2:], uint32(offset+4))
		b.Write(h[:])
		if depth <= 8 {
			b.Write([]byte{0, 0, 255, 0})
		}
		b.Write(row)
		raw := b.Bytes()
		img, err := decodeBMP(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("depth %d: %v", depth, err)
		}
		if c := img.At(0, 0); c != (color.NRGBA{255, 0, 0, 255}) {
			t.Fatalf("depth %d: %v", depth, c)
		}
		if _, err := decodeBMP(bytes.NewReader(raw[:len(raw)-1])); err == nil {
			t.Fatal("accepted truncated BMP")
		}
	}
}

func TestPSDComposite(t *testing.T) {
	for _, method := range []uint16{0, 1, 2} {
		var raw bytes.Buffer
		raw.WriteString("8BPS")
		be := binary.BigEndian
		for _, field := range []any{uint16(1), [6]byte{}, uint16(3), uint32(1), uint32(2), uint16(8), uint16(3), [3]uint32{}, method} {
			if err := binary.Write(&raw, be, field); err != nil {
				t.Fatal(err)
			}
		}
		data := []byte{255, 7, 0, 15, 0, 33}
		switch method {
		case 0:
			raw.Write(data)
		case 1:
			raw.Write([]byte{0, 3, 0, 3, 0, 3})
			for i := 0; i < 6; i += 2 {
				raw.WriteByte(1)
				raw.Write(data[i : i+2])
			}
		case 2:
			z := zlib.NewWriter(&raw)
			_, _ = z.Write(data)
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
		}
		dir := t.TempDir()
		src := filepath.Join(dir, "layers.psd")
		if err := os.WriteFile(src, raw.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := (builtinAdapter{}).Probe(t.Context(), src, media.PSD, ProbeOptions{})
		if err != nil || p.Width != 2 || p.Height != 1 {
			t.Fatalf("%+v %v", p, err)
		}
		out := filepath.Join(dir, "image.png")
		if err := (builtinAdapter{}).Convert(t.Context(), src, out, media.PSD, media.PNG, ConversionOptions{}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if c := color.NRGBAModel.Convert(img.At(1, 0)); c != (color.NRGBA{7, 15, 33, 255}) {
			t.Fatal(c)
		}
	}
	for _, b := range [][]byte{{1, 3}, {255}, {128}, {129, 0}} {
		if unpackPSD(b, make([]byte, 2)) == nil {
			t.Fatal("accepted invalid run")
		}
	}
}

func TestLargePaletteAndBadGIF(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 40))
	for y := range 40 {
		for x := range 64 {
			src.SetNRGBA(x, y, color.NRGBA{uint8(4 * x), uint8(6 * y), uint8(2 * (x + y)), 255})
		}
	}
	src.SetNRGBA(0, 0, color.NRGBA{})
	var b bytes.Buffer
	if err := writeGIF(t.Context(), &b, []image.Image{src}); err != nil {
		t.Fatal(err)
	}
	img, err := gif.Decode(bytes.NewReader(b.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatal("lost transparency")
	}
	data := b.Bytes()
	if _, _, _, err := gifDimensions(bytes.NewReader(data[:len(data)-1])); err == nil {
		t.Fatal("accepted missing trailer")
	}
	if w, h, n, err := gifDimensions(bytes.NewReader(data)); err != nil || w != 64 || h != 40 || n != 1 {
		t.Fatalf("dimensions %d %d %d %v", w, h, n, err)
	}
}

func TestImageBackground(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(2, 3, 4, 4))
	ink := color.NRGBA64{0x1234, 0x4567, 0xfedc, 0xffff}
	src.SetNRGBA64(3, 3, ink)
	for _, tc := range []struct {
		to    media.Format
		value string
		want  color.NRGBA
	}{
		{media.PNG, "", color.NRGBA{}},
		{media.PNG, "#0af", color.NRGBA{0, 170, 255, 255}},
		{media.WebP, "#ff000080", color.NRGBA{255, 0, 0, 128}},
		{media.JPG, "", color.NRGBA{255, 255, 255, 255}},
		{media.JPG, "Black", color.NRGBA{0, 0, 0, 255}},
		{media.HEIC, "rgb(18, 52, 86)", color.NRGBA{18, 52, 86, 255}},
	} {
		bg, err := ParseBackground(tc.value, media.SVG, tc.to)
		if err != nil {
			t.Fatal(err)
		}
		out := withBackground(src, tc.to, bg)
		if got := color.NRGBAModel.Convert(out.At(2, 3)).(color.NRGBA); got != tc.want {
			t.Errorf("%s background %q: %v, want %v", tc.to, tc.value, got, tc.want)
		}
		if tc.to == media.PNG && color.NRGBA64Model.Convert(out.At(3, 3)) != ink {
			t.Errorf("lost 16-bit precision with background %q", tc.value)
		}
	}
}

func TestSVGTransparentOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "logo.svg")
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10"><rect x="3" y="2" width="10" height="5" fill="#0000ff"/></svg>`
	if err := os.WriteFile(src, []byte(svg), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dpi := range []int{96, 144} {
		out := filepath.Join(t.TempDir(), "out.png")
		if err := convertImage(t.Context(), src, out, media.SVG, media.PNG, ConversionOptions{Density: dpi}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 20*dpi/96 || img.Bounds().Dy() != 10*dpi/96 {
			t.Fatal(img.Bounds())
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatal("unexpected background")
		}
		if _, _, blue, a := img.At(8, 5).RGBA(); blue != 65535 || a != 65535 {
			t.Fatal("expected opaque blue")
		}
	}
}
