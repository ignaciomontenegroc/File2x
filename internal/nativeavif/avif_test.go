package nativeavif

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"io"
	"testing"
)

func TestIndependentStill(t *testing.T) {
	// A single RGB pixel (1, 0, 220) independently encoded by libaom
	// and muxed by FFmpeg. Its 8x8 partition, filter-intra flag, level
	// and item metadata differ from the native encoder's choices.
	const fixture = "AAAAIGZ0eXBhdmlmAAAAAGF2aWZtaWYxbWlhZk1BMUEAAAD5bWV0YQAAAAAAAAAvaGRscgAAAAAAAAAA" +
		"cGljdAAAAAAAAAAAAAAAAFBpY3R1cmVIYW5kbGVyAAAAAA5waXRtAAAAAAABAAAAHmlsb2MAAAAARAAAAQABAAAA" +
		"AQAAASEAAAAeAAAAKGlpbmYAAAAAAAEAAAAaaW5mZQIAAAAAAQAAYXYwMUNvbG9yAAAAAGppcHJwAAAAS2lwY28A" +
		"AAAUaXNwZQAAAAAAAAABAAAAAQAAABBwaXhpAAAAAAMICAgAAAAMYXYxQ4EgAAAAAAATY29scm5jbHgAAgACAACA" +
		"AAAAF2lwbWEAAAAAAAAAAQABBAECgwQAAAAmbWRhdAoHOAAG0BDQAjITEAAAAA/6P1p0DHXEZwRavwgz8A=="
	data, err := base64.StdEncoding.DecodeString(fixture)
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 1, 1) || img.At(0, 0) != (color.NRGBA{R: 1, B: 220, A: 255}) {
		t.Fatal("incorrect libaom pixel")
	}
}

func pattern(w, h int, alpha bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(-2, 3, w-2, h+3))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := byte(255)
			if alpha {
				a = byte(x*17 + y*13)
			}
			img.SetNRGBA(x-2, y+3, color.NRGBA{R: byte(x*43 + y*2), G: byte(y*17 + x + y*x), B: byte(220 - x*9 + y*23), A: a})
		}
	}
	return img
}

func encoded(t *testing.T, src image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestLosslessStill(t *testing.T) {
	for _, tc := range []struct {
		w, h  int
		alpha bool
	}{
		{1, 1, false}, {2, 7, true}, {8, 8, false}, {13, 19, true}, {64, 64, false}, {79, 141, true}, {129, 88, false},
	} {
		original := pattern(tc.w, tc.h, tc.alpha)
		data := encoded(t, original)
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "avif" || cfg.Width != tc.w || cfg.Height != tc.h || cfg.ColorModel != color.NRGBAModel {
			t.Fatalf("%+v: config %+v, %s, %v", tc, cfg, format, err)
		}
		decoded, err := Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		got := decoded.(*image.NRGBA)
		if got.Bounds() != image.Rect(0, 0, tc.w, tc.h) {
			t.Fatal(got.Bounds())
		}
		for y := 0; y < tc.h; y++ {
			a := original.Pix[y*original.Stride:][:4*tc.w]
			b := got.Pix[y*got.Stride:][:4*tc.w]
			if !bytes.Equal(a, b) {
				t.Fatalf("%+v: row %d differs", tc, y)
			}
		}
	}
}

func TestMalformedStill(t *testing.T) {
	data := encoded(t, pattern(13, 9, true))
	for _, cut := range []int{0, 7, 15, 32, len(data) / 2, len(data) - 1} {
		if _, err := Decode(bytes.NewReader(data[:cut])); err == nil {
			t.Errorf("accepted truncated file at %d", cut)
		}
	}
	for _, tc := range []struct {
		name, box string
		offset    int
		v         byte
	}{
		{"invalid box size", "ftyp", -4, 255},
		{"invalid primary", "pitm", 9, 2},
		{"external reference", "iloc", 15, 1},
		{"extent outside file", "iloc", 18, 255},
		{"excessive dimensions", "ispe", 8, 127},
		{"inconsistent dimensions", "ispe", 11, 14},
		{"invalid property", "ipma", 15, 127},
		{"invalid codec configuration", "av1C", 4, 0},
		{"wrong auxiliary type", "auxC", 8, 'x'},
		{"invalid OBU size", "mdat", 5, 127},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.Clone(data)
			i := bytes.Index(b, []byte(tc.box))
			if i < 0 {
				t.Fatal("missing box")
			}
			b[i+tc.offset] = tc.v
			if _, err := DecodeConfig(bytes.NewReader(b)); err == nil {
				t.Fatal("accepted bad header")
			}
		})
	}
	corrupt := bytes.Clone(data)
	corrupt[len(corrupt)-1] = 0
	if _, err := Decode(bytes.NewReader(corrupt)); err == nil {
		t.Fatal("accepted missing entropy terminator")
	}
}

type shortWriter struct{}

func (shortWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestLimitsAndWriterErrors(t *testing.T) {
	for _, r := range []image.Rectangle{image.Rect(0, 0, 0, 5), image.Rect(0, 0, 4097, 1), image.Rect(0, 0, 4096, 2305)} {
		if err := Encode(io.Discard, &image.NRGBA{Rect: r}); !errors.Is(err, errDimensions) {
			t.Fatalf("%v: %v", r, err)
		}
	}
	if err := Encode(shortWriter{}, pattern(2, 2, false)); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
}

func TestTransformReversible(t *testing.T) {
	for i := range 16 {
		for _, n := range []int{-255, -3, -1, 0, 1, 3, 255} {
			var want block
			want[i] = n
			got := want
			got.transform(true)
			got.transform(false)
			if got != want {
				t.Fatalf("coefficient %d, residual %d", i, n)
			}
		}
	}
}
