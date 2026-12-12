package nativepages

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"slices"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// Build big-endian test images from SHORT fields. A nil override omits
// a default field, so tile and multi-strip layouts can share the builder.
func testTIFF(payload []byte, width, height, depth, compression, photo uint16, overrides map[uint16][]uint16) []byte {
	fields := map[uint16][]uint16{
		256: {width}, 257: {height}, 258: {depth}, 259: {compression}, 262: {photo},
		273: {8}, 278: {height}, 279: {uint16(len(payload))},
	}
	for k, v := range overrides {
		if v == nil {
			delete(fields, k)
		} else {
			fields[k] = v
		}
	}
	var tags []uint16
	for k := range fields {
		tags = append(tags, k)
	}
	slices.Sort(tags)
	order := binary.BigEndian
	data := append([]byte{'M', 'M', 0, 42, 0, 0, 0, 0}, payload...)
	if len(data)%2 != 0 {
		data = append(data, 0)
	}
	dir := order.AppendUint16(nil, uint16(len(tags)))
	for _, tag := range tags {
		val := fields[tag]
		dir = order.AppendUint16(dir, tag)
		dir = order.AppendUint16(dir, 3)
		dir = order.AppendUint32(dir, uint32(len(val)))
		switch len(val) {
		case 1:
			dir = order.AppendUint16(dir, val[0])
			dir = order.AppendUint16(dir, 0)
		case 2:
			dir = order.AppendUint16(dir, val[0])
			dir = order.AppendUint16(dir, val[1])
		default:
			dir = order.AppendUint32(dir, uint32(len(data)))
			for _, v := range val {
				data = order.AppendUint16(data, v)
			}
		}
	}
	order.PutUint32(data[4:], uint32(len(data)))
	return append(data, order.AppendUint32(dir, 0)...)
}

func readTestTIFF(t *testing.T, data []byte) image.Image {
	t.Helper()
	ctx := context.Background()
	path := fixture(t, data)
	w, h, n, err := Probe(ctx, path, media.TIFF)
	if err != nil || n != 1 {
		t.Fatalf("Probe = %dx%d, %d images, %v", w, h, n, err)
	}
	got, err := Decode(ctx, path, media.TIFF, 0)
	if err != nil || len(got) != 1 || got[0].Bounds().Size() != image.Pt(w, h) {
		t.Fatalf("Decode = %d images, %v, expected one %dx%d", len(got), err, w, h)
	}
	return got[0]
}

func TestTIFFPackBitsAndPredictor(t *testing.T) {
	data := testTIFF([]byte{128, 2, 255, 1, 2, 254, 3}, 2, 1, 8, 32773, 2, map[uint16][]uint16{
		258: {8, 8, 8}, 277: {3}, 317: {2},
	})
	want := &image.NRGBA{Rect: image.Rect(0, 0, 2, 1), Stride: 8, Pix: []byte{255, 1, 2, 255, 2, 4, 5, 255}}
	checkImage(t, readTestTIFF(t, data), want)

	data = testTIFF([]byte{0xff, 0xfa, 0, 0x0b, 0x12, 0x34, 0, 2}, 2, 2, 16, 1, 1, map[uint16][]uint16{
		317: {2}, 274: {6},
	})
	checkImage(t, readTestTIFF(t, data), &image.Gray16{Rect: image.Rect(0, 0, 2, 2), Stride: 4,
		Pix: []byte{0x12, 0x34, 0xff, 0xfa, 0x12, 0x36, 0, 5}})
}

func TestTIFFPaletteGrayAndAlpha(t *testing.T) {
	t.Run("palette", func(t *testing.T) {
		data := testTIFF([]byte{0x40}, 2, 1, 1, 1, 3, map[uint16][]uint16{320: {65535, 0, 0, 12345, 0, 65535}})
		img := readTestTIFF(t, data)
		if img.At(0, 0) != (color.NRGBA64{R: 65535, A: 65535}) || img.At(1, 0) != (color.NRGBA64{G: 12345, B: 65535, A: 65535}) {
			t.Fatal("incorrect TIFF color map")
		}
	})
	t.Run("white is zero", func(t *testing.T) {
		data := testTIFF([]byte{0b00011011, 0b11111111}, 5, 1, 2, 1, 0, nil)
		checkImage(t, readTestTIFF(t, data), &image.Gray{Rect: image.Rect(0, 0, 5, 1), Stride: 5, Pix: []byte{255, 170, 85, 0, 0}})
	})
	t.Run("associated alpha", func(t *testing.T) {
		data := testTIFF([]byte{64, 32, 128, 128}, 1, 1, 8, 1, 2, map[uint16][]uint16{277: {4}, 338: {1}})
		img := readTestTIFF(t, data)
		if c := img.At(0, 0); c != (color.NRGBA{R: 128, G: 64, B: 255, A: 128}) {
			t.Fatalf("unpremultiplied pixel = %v", c)
		}
	})
	t.Run("grayscale alpha", func(t *testing.T) {
		data := testTIFF([]byte{100, 0}, 1, 1, 8, 1, 1, map[uint16][]uint16{277: {2}, 338: {2}})
		if c := readTestTIFF(t, data).At(0, 0); c != (color.NRGBA{R: 100, G: 100, B: 100}) {
			t.Fatalf("transparent pixel = %v", c)
		}
	})
}

func TestTIFFTilesAndStrips(t *testing.T) {
	payload := append(bytes.Repeat([]byte{12}, 256), bytes.Repeat([]byte{99}, 256)...)
	tiled := testTIFF(payload, 17, 2, 8, 1, 1, map[uint16][]uint16{
		273: nil, 278: nil, 279: nil, 322: {16}, 323: {16}, 324: {8, 264}, 325: {256, 256},
	})
	row := append(bytes.Repeat([]byte{12}, 16), 99)
	want := &image.Gray{Rect: image.Rect(0, 0, 17, 2), Stride: 17, Pix: bytes.Repeat(row, 2)}
	checkImage(t, readTestTIFF(t, tiled), want)

	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	for range 2 {
		z.Reset(&compressed)
		if _, err := z.Write(row); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
	}
	size := uint16(compressed.Len() / 2)
	strips := testTIFF(compressed.Bytes(), 17, 2, 8, 32946, 1, map[uint16][]uint16{273: {8, 8 + size}, 278: {1}, 279: {size, size}})
	checkImage(t, readTestTIFF(t, strips), want)
}

// Pack explicit codes at independently specified bit widths.
type codeWriter struct {
	data []byte
	bits int
}

func (w *codeWriter) put(code, width int) {
	for i := width - 1; i >= 0; i-- {
		if w.bits%8 == 0 {
			w.data = append(w.data, 0)
		}
		w.data[w.bits/8] |= byte(code>>i&1) << (7 - w.bits%8)
		w.bits++
	}
}

func TestTIFFLZW(t *testing.T) {
	var codes codeWriter
	for _, code := range []int{256, 'A', 'B', 258, 260, 256, 'Z', 257} {
		codes.put(code, 9)
	}
	img := readTestTIFF(t, testTIFF(codes.data, 8, 1, 8, 5, 1, nil))
	checkImage(t, img, &image.Gray{Rect: image.Rect(0, 0, 8, 1), Stride: 8, Pix: []byte("ABABABAZ")})

	codes = codeWriter{}
	codes.put(256, 9)
	var pixels []byte
	for j, count := range []int{254, 512, 1024, 100} {
		for i := range count {
			codes.put(i%256, 9+j)
			pixels = append(pixels, byte(i))
		}
	}
	codes.put(257, 12)
	img = readTestTIFF(t, testTIFF(codes.data, uint16(len(pixels)), 1, 8, 5, 1, nil))
	checkImage(t, img, &image.Gray{Rect: image.Rect(0, 0, len(pixels), 1), Stride: len(pixels), Pix: pixels})
}

func TestTIFFRejectsBadStreams(t *testing.T) {
	var badCode codeWriter
	badCode.put(256, 9)
	badCode.put(258, 9)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write([]byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	badChecksum := bytes.Clone(z.Bytes())
	badChecksum[len(badChecksum)-1] ^= 0xff
	for name, data := range map[string][]byte{
		"bad checksum":       testTIFF(badChecksum, 2, 1, 8, 8, 1, nil),
		"long deflate":       testTIFF(z.Bytes(), 1, 1, 8, 8, 1, nil),
		"long packbits":      testTIFF([]byte{129, 0}, 1, 1, 8, 32773, 1, nil),
		"truncated packbits": testTIFF([]byte{1, 0}, 2, 1, 8, 32773, 1, nil),
		"invalid LZW":        testTIFF(badCode.data, 1, 1, 8, 5, 1, nil),
		"truncated LZW":      testTIFF([]byte{128}, 1, 1, 8, 5, 1, nil),
		"bad tile size":      testTIFF([]byte{0}, 1, 1, 8, 1, 1, map[uint16][]uint16{322: {65535}, 323: {65535}}),
		"unequal depths":     testTIFF([]byte{0, 1, 2}, 1, 1, 8, 1, 2, map[uint16][]uint16{258: {8, 8, 16}, 277: {3}}),
		"invalid predictor":  testTIFF([]byte{0}, 1, 1, 1, 1, 1, map[uint16][]uint16{317: {2}}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode(context.Background(), fixture(t, data), media.TIFF, 0); err == nil {
				t.Fatal("accepted invalid TIFF")
			}
		})
	}
}
