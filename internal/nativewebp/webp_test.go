package nativewebp

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"io"
	"math/rand"
	"testing"
)

func encoded(t *testing.T, src image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func checkImage(t *testing.T, data []byte, want *image.NRGBA) {
	t.Helper()
	got, err := Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := want.Bounds().Dx(), want.Bounds().Dy()
	if got.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("decoded dimensions %v, want %d x %d", got.Bounds(), w, h)
	}
	dst := got.(*image.NRGBA)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := dst.NRGBAAt(x, y)
			b := want.NRGBAAt(x+want.Rect.Min.X, y+want.Rect.Min.Y)
			if a != b {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, a, b)
			}
		}
	}
}

func TestRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(992))
	for _, dims := range []image.Point{{1, 1}, {1, 511}, {503, 1}, {17, 13}, {199, 233}, {maxSide, 1}} {
		parent := image.NewNRGBA(image.Rect(-11, 7, dims.X+8, dims.Y+15))
		rng.Read(parent.Pix)
		src := parent.SubImage(image.Rect(-3, 10, dims.X-3, dims.Y+10)).(*image.NRGBA)
		src.SetNRGBA(-3, 10, color.NRGBA{93, 47, 126, 0})
		before := bytes.Clone(parent.Pix)
		data := encoded(t, src)
		if !bytes.Equal(parent.Pix, before) {
			t.Fatal("encoder modified the source")
		}
		if len(data)%2 != 0 || int(binary.LittleEndian.Uint32(data[4:]))+8 != len(data) || data[24]&16 == 0 {
			t.Fatal("bad container size or missing alpha hint")
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "webp" || cfg.Width != dims.X || cfg.Height != dims.Y || cfg.ColorModel != color.NRGBAModel {
			t.Fatalf("image.DecodeConfig: %v %s %v", cfg, format, err)
		}
		checkImage(t, data, src)
	}
}

func TestCompression(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 640, 227))
	for y := 0; y < 227; y++ {
		for x := 0; x < 640; x++ {
			src.SetNRGBA(x, y, color.NRGBA{byte(x), byte(y), byte(x + y), 255})
		}
	}
	data := encoded(t, src)
	if len(data) > len(src.Pix)/20 || data[24]&16 != 0 {
		t.Fatalf("unexpected gradient size or alpha hint: %d bytes", len(data))
	}
	checkImage(t, data, src)
	clear(src.Pix)
	data = encoded(t, src)
	if len(data) > 40 {
		t.Fatalf("constant image encoded to %d bytes", len(data))
	}
	checkImage(t, data, src)
}

func TestStraightColor(t *testing.T) {
	pal := image.NewPaletted(image.Rect(0, 0, 2, 1), color.Palette{
		color.NRGBA{54, 77, 209, 0}, color.NRGBA{201, 79, 213, 1},
	})
	pal.Pix[1] = 1
	want := image.NewNRGBA(pal.Bounds())
	copy(want.Pix, []byte{54, 77, 209, 0, 201, 79, 213, 1})
	checkImage(t, encoded(t, pal), want)
	src := image.NewNRGBA64(pal.Bounds())
	for i, v := range want.Pix {
		src.Pix[2*i] = v
	}
	checkImage(t, encoded(t, src), want)
}

// Independently encoded by Pillow/libwebp (lossless, exact, method 6)
// from the pixel formulas below. No reference programs are needed to test.
func TestReferenceImages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w, h  int
		data  string
		pixel func(x, y int) color.NRGBA
	}{
		{"palette", 37, 19,
			"5249464636000000574542505650384c2a0000002f2480041017302f9338295312f00f330d90108300942106650c6066e6e91dd1ff3d90b7074e7ab8fc17",
			func(x, y int) color.NRGBA {
				i := byte((x + 3*y + x*y) % 3)
				return color.NRGBA{i * 137, i * 47, i * 41, i * 37}
			}},
		{"gradient", 71, 45,
			"52494646d6000000574542505650384cca0000002f46000b10b90a44f43f761185e87f806d23498aaeaccb3f66a6e73746000a030004a43393918c6424bc6ddbb66ddbb66ddb48463292918c4d4092d084fe6f1514b86da38ce9181e11008ae16f82c2f96d13299c043ef1db16f18d844c8a78c04b3ef1dbf2012e2cac2a8de9487fd6b29b935c97f678d93c1efc7d3596d9ac643b47b9cc1d9e924b1935694e57063391f9cafb396d5e3f8e7fce3bbe134c0ca9e4514e7ddad29b914c67299b39c879ead29a9e0c672a8bd9c87ece729b27bce51bff8926c597f6cff904",
			func(x, y int) color.NRGBA {
				return color.NRGBA{byte(x*5 + y*2), byte(x*7 + y), byte((x ^ y) * 7), byte(x*17 - y*3)}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := hex.DecodeString(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			want := image.NewNRGBA(image.Rect(0, 0, tc.w, tc.h))
			for y := 0; y < tc.h; y++ {
				for x := 0; x < tc.w; x++ {
					want.SetNRGBA(x, y, tc.pixel(x, y))
				}
			}
			checkImage(t, p, want)
		})
	}
}

func riff(chunks ...[]byte) []byte {
	data := append([]byte("RIFF\x00\x00\x00\x00WEBP"), bytes.Join(chunks, nil)...)
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	return data
}

func chunk(tag string, payload []byte) []byte {
	out := make([]byte, 8+len(payload)+len(payload)%2)
	copy(out, tag)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func TestContainer(t *testing.T) {
	want := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	frame := encoded(t, want)[12:]
	extended := chunk("VP8X", []byte{0x18, 0, 0, 0, 4, 0, 0, 2, 0, 0})
	valid := riff(extended, frame, chunk("EXIF", []byte("abc")))
	checkImage(t, valid, want)
	anim := bytes.Clone(extended)
	anim[8] |= 2
	badSize := bytes.Clone(extended)
	badSize[12]++
	badVersion := bytes.Clone(frame)
	badVersion[12] |= 0x20
	oversize := bytes.Clone(frame)
	binary.LittleEndian.PutUint32(oversize[9:], 0xfffffff)
	badPad := bytes.Clone(valid)
	badPad[len(badPad)-1] = 1
	reject := func(data []byte) {
		t.Helper()
		if _, err := DecodeConfig(bytes.NewReader(data)); err == nil {
			t.Errorf("DecodeConfig accepted %x", data)
		}
		if _, err := Decode(bytes.NewReader(data)); err == nil {
			t.Errorf("Decode accepted %x", data)
		}
	}
	for i := range valid {
		reject(valid[:i])
	}
	for _, bad := range [][]byte{
		riff(), riff(chunk("VP8 ", nil)), riff(anim, frame), riff(frame, frame),
		riff(extended, frame, chunk("ANMF", nil)), riff(chunk("ANIM", nil), frame),
		riff(chunk("ALPH", nil), frame), riff(badSize, frame), riff(badVersion),
		riff(oversize), riff(frame, extended), badPad, riff([]byte("VP8L\xff\xff\xff\xff")),
	} {
		reject(bad)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestLimitsAndIO(t *testing.T) {
	for _, r := range []image.Rectangle{{}, image.Rect(0, 0, maxSide+1, 1), image.Rect(0, 0, 5000, 5000)} {
		if err := Encode(io.Discard, &image.NRGBA{Rect: r}); !errors.Is(err, errDimensions) {
			t.Errorf("dimensions %v: %v", r, err)
		}
	}
	if err := Encode(shortWriter{}, image.NewNRGBA(image.Rect(0, 0, 1, 1))); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write: %v", err)
	}
}
