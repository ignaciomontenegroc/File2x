package nativeheic

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"testing"
)

func encoded(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRoundTrip(t *testing.T) {
	for _, sz := range []image.Point{{1, 1}, {2, 3}, {31, 33}, {32, 32}, {513, 509}} {
		t.Run(sz.String(), func(t *testing.T) {
			rect := image.Rectangle{Min: image.Pt(-3, 8), Max: image.Pt(-3, 8).Add(sz)}
			src := image.NewRGBA(rect)
			for y := 0; y < sz.Y; y++ {
				for x := 0; x < sz.X; x++ {
					// Constant colour within each chroma square. Exercise
					// emulation prevention on black and near-black samples.
					v := uint8((x / 2) * (y / 2))
					c := color.RGBA{v, v * 3, v * 7, 255}
					if y < 4 {
						c = color.RGBA{uint8(x % 4), 0, 0, 255}
					}
					src.SetRGBA(rect.Min.X+x, rect.Min.Y+y, c)
				}
			}
			data := encoded(t, src)
			if !bytes.Equal(data[4:12], []byte("ftypheic")) || !bytes.Contains(data, []byte("hvc1")) {
				t.Fatal("not a HEIC image item")
			}
			cfg, err := DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Width != sz.X || cfg.Height != sz.Y || cfg.ColorModel != color.YCbCrModel {
				t.Fatalf("config %+v", cfg)
			}
			img, err := Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds() != image.Rect(0, 0, sz.X, sz.Y) {
				t.Fatalf("bounds %v", img.Bounds())
			}
			for y := 0; y < sz.Y; y++ {
				for x := 0; x < sz.X; x++ {
					c := src.RGBAAt(rect.Min.X+x, rect.Min.Y+y)
					yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
					got := img.At(x, y).(color.YCbCr)
					if got.Y != yy || y >= 4 && (got.Cb != cb || got.Cr != cr) {
						t.Fatalf("pixel %d,%d: %+v, want %d %d %d", x, y, got, yy, cb, cr)
					}
				}
			}
		})
	}
}

func TestRejectInvalid(t *testing.T) {
	data := encoded(t, image.NewGray(image.Rect(0, 0, 60, 41)))
	for _, n := range []int{0, 1, 7, 16, 36, 128, len(data) - 1} {
		if _, err := Decode(bytes.NewReader(data[:n])); err == nil {
			t.Errorf("accepted truncation at %d", n)
		}
	}
	for _, tc := range []struct {
		name, kind string
		delta      int
		value      uint32
	}{
		{"wrong codec", "hvc1", 0, 0x61763031},
		{"huge box", "meta", -4, 0xffffffff},
		{"extent inside header", "iloc", 18, 1},
		{"huge extent", "iloc", 22, 0xffffffff},
		{"oversized width", "ispe", 8, 0xffffffff},
		{"zero aperture denominator", "clap", 8, 0},
		{"unknown essential property", "ipma", 15, 0xff020304},
		{"bad sample length", "mdat", 4, 0x7fffffff},
		{"invalid CABAC", "mdat", 11, 0xffffffff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.Clone(data)
			i := bytes.Index(b, []byte(tc.kind))
			if i < 0 {
				t.Fatal("missing box")
			}
			binary.BigEndian.PutUint32(b[i+tc.delta:], tc.value)
			if _, err := Decode(bytes.NewReader(b)); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
	data[len(data)-1] = 0
	if _, err := Decode(bytes.NewReader(data)); err == nil {
		t.Fatal("accepted missing stop bit")
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestEncodeErrors(t *testing.T) {
	if err := Encode(io.Discard, image.NewUniform(color.White)); !errors.Is(err, errDimensions) {
		t.Fatalf("dimensions: %v", err)
	}
	if err := Encode(io.Discard, image.NewNRGBA(image.Rect(0, 0, 8, 8))); !errors.Is(err, errAlpha) {
		t.Fatalf("alpha: %v", err)
	}
	if err := Encode(shortWriter{}, image.NewGray(image.Rect(0, 0, 8, 8))); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write: %v", err)
	}
}

func TestSplitCodingTree(t *testing.T) {
	// A hand-coded CTU outside the encoder's subset. At QP 26, split=1
	// takes the upper 240/510 interval. part_mode=2Nx2N takes its lower
	// half, then PCM termination gives the eleven-bit value 1559.
	s := stream{width: 16, height: 16, cw: 16, ch: 16, ctu: 16, minCU: 8, minPCM: 8, maxPCM: 8, qp: 26}
	var data []byte
	for i, code := range []uint16{0xc2e0, 0x8c80, 0x9280, 0x9780} {
		data = binary.BigEndian.AppendUint16(data, code)
		data = append(data, bytes.Repeat([]byte{byte(10 + i)}, 64)...)
		data = append(data, bytes.Repeat([]byte{128}, 32)...)
	}
	data = append(data, 0xfe, 0x80)
	img, err := s.decode(data)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			got := img.At(x, y).(color.YCbCr)
			want := color.YCbCr{Y: uint8(10 + x/8 + 2*(y/8)), Cb: 128, Cr: 128}
			if got != want {
				t.Fatalf("pixel %d,%d: %+v, want %+v", x, y, got, want)
			}
		}
	}
}

func TestUnsupportedPrediction(t *testing.T) {
	data := encoded(t, image.NewGray(image.Rect(0, 0, 32, 32)))
	// A small arithmetic offset selects pcm_flag=0 at the first CU.
	i := bytes.Index(data, []byte("mdat")) + 11
	data[i] = 0x10
	if _, err := Decode(bytes.NewReader(data)); !errors.Is(err, errUnsupported) {
		t.Fatalf("non-PCM: %v", err)
	}
}
