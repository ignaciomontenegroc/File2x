package vp8encode

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"testing"
)

func encode(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := Encode(&out, img, quality); err != nil {
		t.Fatal(err)
	}
	data := out.Bytes()
	if len(data) < 30 || len(data)%2 != 0 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" || binary.LittleEndian.Uint32(data[4:8]) != uint32(len(data)-8) {
		t.Fatal("invalid WebP container")
	}
	return data
}

func chunk(t *testing.T, data []byte, name string) (payload, rest []byte) {
	t.Helper()
	if len(data) < 8 || string(data[:4]) != name {
		t.Fatalf("expected %q chunk", name)
	}
	n := int(binary.LittleEndian.Uint32(data[4:8]))
	end := 8 + n + n%2
	if end > len(data) || n%2 != 0 && data[end-1] != 0 {
		t.Fatalf("invalid %q size or padding", name)
	}
	return data[8 : 8+n], data[end:]
}

func TestDetailedKeyframe(t *testing.T) {
	// A non-zero origin, partial macroblocks, color gradients and texture
	// down to individual pixels. This exact stream was checked with both
	// FFmpeg and ImageMagick. Recheck decoder compatibility if it changes.
	const width, height = 257, 139
	img := image.NewNRGBA(image.Rect(-3, 5, width-3, height+5))
	for y := range height {
		for x := range width {
			detail := (x>>1^y>>1)&1*25 + (x^y)&1*8
			img.SetNRGBA(x-3, y+5, color.NRGBA{
				R: byte(15 + x*176/width + detail),
				G: byte(26 + y*163/height + detail),
				B: byte(10 + (x+y)*183/(width+height) + detail),
				A: 255,
			})
		}
	}
	data := encode(t, img, 90)
	frame, rest := chunk(t, data[12:], "VP8 ")
	if len(rest) != 0 || len(frame) < 10 || frame[0]&31 != 16 || !bytes.Equal(frame[3:6], []byte{0x9d, 1, 0x2a}) {
		t.Fatal("expected one visible VP8 keyframe")
	}
	if binary.LittleEndian.Uint16(frame[6:8]) != width || binary.LittleEndian.Uint16(frame[8:10]) != height {
		t.Fatal("wrong keyframe dimensions")
	}
	first := int(binary.LittleEndian.Uint32(frame[:4])&0xffffff) >> 5
	if first <= 0 || 10+first >= len(frame) {
		t.Fatal("invalid mode or coefficient partition")
	}
	const verified = "5af87274f81578f0d27a031661201c726a29553b4f133e669db29112f5aacdc1"
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != verified {
		t.Errorf("keyframe digest = %s", got)
	}
	if len(encode(t, img, 0)) >= len(data) || len(encode(t, img, 100)) <= len(data) {
		t.Error("quality did not change texture coding as expected")
	}
}

func TestTransformDetail(t *testing.T) {
	// Check the transform independent of any quantization. This pattern
	// exercises both signs and the high-frequency terms of the DCT.
	want := block{
		-93, 118, -24, 37,
		44, -88, 127, -21,
		-81, 71, -31, 19,
		18, -101, 66, -30,
	}
	got := want
	got.dct()
	got.idct()
	for i, v := range got {
		if d := v - want[i]; d < -1 || d > 1 {
			t.Errorf("sample %d changed from %d to %d", i, want[i], v)
		}
	}
	got = want
	got.wht(false)
	got.wht(true)
	for i, v := range got {
		if d := v - want[i]; d < -1 || d > 1 {
			t.Errorf("luma DC %d changed from %d to %d", i, want[i], v)
		}
	}
}

func TestAlphaPlane(t *testing.T) {
	for _, w := range []int{1, 16, 17, 32} {
		const h = 19
		img := image.NewNRGBA(image.Rect(3, 7, 3+w, 7+h))
		alphas := make([]byte, 0, w*h)
		for y := range h {
			for x := range w {
				a := byte(255)
				if y >= 9 {
					a = byte((y-9)*19 + x)
				}
				alphas = append(alphas, a)
				img.SetNRGBA(3+x, 7+y, color.NRGBA{R: 200, G: 120, B: 90, A: a})
			}
		}
		data := encode(t, img, 80)
		ext, rest := chunk(t, data[12:], "VP8X")
		if !bytes.Equal(ext, []byte{16, 0, 0, 0, byte(w - 1), 0, 0, h - 1, 0, 0}) {
			t.Fatalf("bad extended canvas %x", ext)
		}
		alpha, rest := chunk(t, rest, "ALPH")
		if len(alpha) < 1 || alpha[0] != 0 || !bytes.Equal(alpha[1:], alphas) {
			t.Fatal("lost alpha or changed alpha plane order")
		}
		_, rest = chunk(t, rest, "VP8 ")
		if len(rest) != 0 {
			t.Fatal("unexpected trailing data")
		}
	}
}

func TestInvalidInput(t *testing.T) {
	ok := image.NewGray(image.Rect(0, 0, 1, 1))
	for _, tc := range []struct {
		img     image.Image
		quality int
	}{
		{nil, 90}, {ok, -1}, {ok, 101}, {&image.Gray{}, 90},
		{&image.Gray{Rect: image.Rect(0, 0, 16384, 1)}, 90},
		{&image.Gray{Rect: image.Rect(0, 0, 1, 16384)}, 90},
		{&image.Gray{Rect: image.Rect(0, 0, 8000, 6001)}, 90},
	} {
		var out bytes.Buffer
		if err := Encode(&out, tc.img, tc.quality); err == nil || out.Len() != 0 {
			t.Errorf("invalid input %#v gave %v, %d bytes", tc, err, out.Len())
		}
	}
	if err := Encode(nil, ok, 0); err == nil {
		t.Error("expected missing writer error")
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write(p []byte) (int, error) { return len(p) - 1, w.err }

func TestWrites(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	for _, err := range []error{nil, errors.New("write failed")} {
		got := Encode(brokenWriter{err}, img, 50)
		want := err
		if err == nil {
			want = io.ErrShortWrite
		}
		if !errors.Is(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}
