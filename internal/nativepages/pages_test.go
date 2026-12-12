package nativepages

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestMultipageRoundTrip(t *testing.T) {
	ctx := context.Background()
	for _, format := range []media.Format{media.TIFF, media.ICO} {
		t.Run(string(format), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "multiple."+string(format))
			// Use an offset subimage with a larger stride than its visible rows.
			parent := image.NewNRGBA(image.Rect(0, 0, 260, 40))
			first := parent.SubImage(image.Rect(2, 3, 258, 40)).(*image.NRGBA)
			first.SetNRGBA(2, 3, color.NRGBA{R: 13, G: 99, B: 42, A: 177})
			first.SetNRGBA(257, 39, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
			second := image.NewNRGBA(image.Rect(0, 0, 9, 7))
			second.SetNRGBA(8, 6, color.NRGBA{R: 157, G: 132, B: 63})
			want := []image.Image{first, second}
			if err := Write(ctx, path, format, want); err != nil {
				t.Fatal(err)
			}
			w, h, count, err := Probe(ctx, path, format)
			if err != nil || w != 256 || h != 37 || count != 2 {
				t.Fatalf("Probe = %dx%d, %d images, %v", w, h, count, err)
			}
			all, err := Decode(ctx, path, format, 0)
			if err != nil || len(all) != 2 {
				t.Fatalf("Decode = %d images, %v", len(all), err)
			}
			for i := range all {
				checkImage(t, all[i], want[i])
			}
			selected, err := Decode(ctx, path, format, 2)
			if err != nil || len(selected) != 1 {
				t.Fatalf("Decode image two = %d images, %v", len(selected), err)
			}
			checkImage(t, selected[0], second)

			for _, selection := range []int{-1, 3} {
				if _, err := Decode(ctx, path, format, selection); err == nil {
					t.Errorf("accepted out-of-range selection %d", selection)
				}
			}
		})
	}
}

func checkImage(t *testing.T, got, want image.Image) {
	t.Helper()
	if size := got.Bounds().Size(); size != want.Bounds().Size() {
		t.Fatalf("image size = %v, want %v", size, want.Bounds().Size())
	}
	for y := range want.Bounds().Dy() {
		for x := range want.Bounds().Dx() {
			p := image.Pt(x, y)
			a := got.Bounds().Min.Add(p)
			b := want.Bounds().Min.Add(p)
			have := color.NRGBA64Model.Convert(got.At(a.X, a.Y))
			expect := color.NRGBA64Model.Convert(want.At(b.X, b.Y))
			if have != expect {
				t.Fatalf("pixel %v = %v, want %v", p, have, expect)
			}
		}
	}
}

func TestTIFFMultipleStripsAnd16BitAlpha(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "strips.tiff")
	src := image.NewNRGBA64(image.Rect(0, 0, 256, 36))
	src.SetNRGBA64(255, 31, color.NRGBA64{R: 31047, G: 29311, B: 19391, A: 32371})
	src.SetNRGBA64(1, 32, color.NRGBA64{R: 19, G: 9111, B: 47251, A: 65535})
	src.SetNRGBA64(255, 35, color.NRGBA64{R: 1, G: 256, B: 32769})
	if err := Write(ctx, path, media.TIFF, []image.Image{src}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Inspect the last sample in the first strip and first nonzero
	// sample of the next, independent of our decoder.
	if !bytes.Equal(data[:8], []byte{'I', 'I', 42, 0, 8, 0, 0, 0}) {
		t.Fatal("invalid TIFF header")
	}
	pixels := data[len(data)-len(src.Pix):]
	for _, p := range []image.Point{{X: 255, Y: 31}, {X: 1, Y: 32}, {X: 255, Y: 35}} {
		c := src.NRGBA64At(p.X, p.Y)
		for i, v := range []uint16{c.R, c.G, c.B, c.A} {
			if binary.LittleEndian.Uint16(pixels[src.PixOffset(p.X, p.Y)+2*i:]) != v {
				t.Fatalf("incorrect TIFF sample at %v channel %d", p, i)
			}
		}
	}
	all, err := Decode(ctx, path, media.TIFF, 0)
	if err != nil || len(all) != 1 {
		t.Fatalf("Decode = %d images, %v", len(all), err)
	}
	checkImage(t, all[0], src)
}

func TestTIFFDecodeDeflateAndBigEndian(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 2, 2))
	src.Pix = []byte{7, 79, 177, 227}
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	if _, err := z.Write(src.Pix); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	// Independently construct a big-endian grayscale IFD with inline SHORT
	// values and pixels preceding the directory.
	order := binary.BigEndian
	bigEndian := append([]byte{'M', 'M', 0, 42, 0, 0, 0, 12}, src.Pix...)
	fields := [][3]uint16{
		{256, 3, 2}, {257, 3, 2}, {258, 3, 8}, {259, 3, 1},
		{262, 3, 1}, {273, 3, 8}, {278, 3, 2}, {279, 3, 4},
	}
	bigEndian = order.AppendUint16(bigEndian, uint16(len(fields)))
	for _, f := range fields {
		bigEndian = order.AppendUint16(bigEndian, f[0])
		bigEndian = order.AppendUint16(bigEndian, f[1])
		bigEndian = order.AppendUint32(bigEndian, 1)
		bigEndian = order.AppendUint16(bigEndian, f[2])
		bigEndian = order.AppendUint16(bigEndian, 0)
	}
	bigEndian = order.AppendUint32(bigEndian, 0)

	deflate := testTIFF(compressed.Bytes(), 2, 2, 8, 8, 1, nil)
	for name, data := range map[string][]byte{"deflate": deflate, "big-endian": bigEndian} {
		t.Run(name, func(t *testing.T) {
			path := fixture(t, data)
			got, err := Decode(context.Background(), path, media.TIFF, 1)
			if err != nil || len(got) != 1 {
				t.Fatalf("Decode = %d images, %v", len(got), err)
			}
			checkImage(t, got[0], src)
		})
	}
}

func TestMalformedTIFF(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "valid.tiff")
	if err := Write(ctx, path, media.TIFF, []image.Image{image.NewNRGBA(image.Rect(0, 0, 3, 7))}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	order := binary.LittleEndian
	ifd := int(order.Uint32(data[4:]))
	end := ifd + 2 + int(order.Uint16(data[ifd:]))*12
	tagValue := func(b []byte, tag uint16) []byte {
		for i := ifd + 2; i < end; i += 12 {
			if order.Uint16(b[i:]) == tag {
				return b[i+8 : i+12]
			}
		}
		t.Fatalf("missing tag %d", tag)
		return nil
	}
	cases := []struct {
		name     string
		badProbe bool
		mutate   func([]byte)
	}{
		{"directory outside file", true, func(b []byte) { order.PutUint32(b[4:], ^uint32(0)) }},
		{"directory cycle", true, func(b []byte) { order.PutUint32(b[end:], uint32(ifd)) }},
		{"field data outside file", true, func(b []byte) { order.PutUint32(tagValue(b, 258), ^uint32(0)) }},
		{"strip outside file", false, func(b []byte) { order.PutUint32(tagValue(b, 273), ^uint32(0)) }},
		{"oversized strip", false, func(b []byte) { order.PutUint32(tagValue(b, 279), ^uint32(0)) }},
		{"oversized image", false, func(b []byte) {
			order.PutUint32(tagValue(b, 256), maxDimension)
			order.PutUint32(tagValue(b, 257), maxDimension)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			malformed := bytes.Clone(data)
			c.mutate(malformed)
			path := fixture(t, malformed)
			if c.badProbe {
				if _, _, _, err := Probe(ctx, path, media.TIFF); err == nil {
					t.Error("Probe accepted invalid TIFF metadata")
				}
			}
			if _, err := Decode(ctx, path, media.TIFF, 0); err == nil {
				t.Error("Decode accepted an invalid TIFF")
			}
		})
	}
}

func TestICOMixedPNGAndPalettedDIB(t *testing.T) {
	ctx := context.Background()
	pngImage := image.NewNRGBA(image.Rect(0, 0, 5, 6))
	pngImage.SetNRGBA(4, 5, color.NRGBA{R: 243, G: 129, B: 4, A: 39})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, pngImage); err != nil {
		t.Fatal(err)
	}
	order := binary.LittleEndian
	dib := make([]byte, 40)
	order.PutUint32(dib, 40)
	order.PutUint32(dib[4:], 3)
	order.PutUint32(dib[8:], 4)
	order.PutUint16(dib[12:], 1)
	order.PutUint16(dib[14:], 4)
	order.PutUint32(dib[32:], 2)
	dib = append(dib,
		0, 0, 255, 0, 0, 255, 0, 0, // Red and green palette.
		0x10, 0x10, 0, 0, 0x01, 0x00, 0, 0, // Bottom-up XOR rows.
		0x40, 0, 0, 0, 0x80, 0, 0, 0, // Bottom-up AND rows.
	)

	data := make([]byte, 6+2*16)
	order.PutUint16(data[2:], 1)
	order.PutUint16(data[4:], 2)
	copy(data[6:], []byte{5, 6})
	order.PutUint32(data[14:], uint32(pngData.Len()))
	order.PutUint32(data[18:], uint32(len(data)))
	copy(data[22:], []byte{3, 2})
	order.PutUint32(data[30:], uint32(len(dib)))
	order.PutUint32(data[34:], uint32(len(data)+pngData.Len()))
	data = append(data, pngData.Bytes()...)
	data = append(data, dib...)
	path := fixture(t, data)

	w, h, count, err := Probe(ctx, path, media.ICO)
	if err != nil || w != 5 || h != 6 || count != 2 {
		t.Fatalf("Probe = %dx%d, %d images, %v", w, h, count, err)
	}
	all, err := Decode(ctx, path, media.ICO, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("Decode = %d images, %v", len(all), err)
	}
	checkImage(t, all[0], pngImage)
	want := &image.NRGBA{
		Pix: []byte{
			255, 0, 0, 0, 0, 255, 0, 255, 255, 0, 0, 255,
			0, 255, 0, 255, 255, 0, 0, 0, 0, 255, 0, 255,
		},
		Rect: image.Rect(0, 0, 3, 2), Stride: 12,
	}
	checkImage(t, all[1], want)
}

func TestMalformedICO(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "valid.ico")
	if err := Write(ctx, path, media.ICO, []image.Image{image.NewNRGBA(image.Rect(0, 0, 8, 8))}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	order := binary.LittleEndian
	cases := []struct {
		name     string
		badProbe bool
		mutate   func([]byte)
	}{
		{"payload aliases directory", true, func(b []byte) { order.PutUint32(b[18:], 6) }},
		{"payload past end", true, func(b []byte) { order.PutUint32(b[18:], ^uint32(0)) }},
		{"short payload", false, func(b []byte) { order.PutUint32(b[14:], 8) }},
		{"partial mask", false, func(b []byte) { order.PutUint32(b[14:], order.Uint32(b[14:])-1) }},
		{"bitmap height mismatch", false, func(b []byte) { order.PutUint32(b[22+8:], 32) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			malformed := bytes.Clone(data)
			c.mutate(malformed)
			path := fixture(t, malformed)
			if c.badProbe {
				if _, _, _, err := Probe(ctx, path, media.ICO); err == nil {
					t.Error("Probe accepted invalid ICO metadata")
				}
			}
			if _, err := Decode(ctx, path, media.ICO, 0); err == nil {
				t.Error("Decode accepted an invalid ICO")
			}
		})
	}
}

func TestWriteCancellationPreservesOutput(t *testing.T) {
	for _, format := range []media.Format{media.TIFF, media.ICO} {
		t.Run(string(format), func(t *testing.T) {
			path := fixture(t, []byte("original"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			img := cancelImage{Image: image.NewNRGBA(image.Rect(0, 0, 2, 2)), cancel: cancel}
			if err := Write(ctx, path, format, []image.Image{img}); !errors.Is(err, context.Canceled) {
				t.Fatalf("Write = %v, want context cancellation", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
				t.Fatalf("output after cancellation = %q, %v", data, err)
			}
		})
	}
}

func TestPageLimitsAndSelection(t *testing.T) {
	ctx := context.Background()
	for _, format := range []media.Format{media.TIFF, media.ICO} {
		t.Run(string(format), func(t *testing.T) {
			path := fixture(t, []byte("original"))
			// Invalid dimensions must be caught before fetching pixels.
			oversized := &image.NRGBA{Rect: image.Rect(0, 0, 257, 1)}
			if format == media.TIFF {
				oversized.Rect = image.Rect(0, 0, maxDimension, 513)
			}
			for _, list := range [][]image.Image{nil, {nil}, {oversized}, make([]image.Image, maxPages+1)} {
				if err := Write(ctx, path, format, list); err == nil {
					t.Fatal("accepted invalid input")
				}
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
				t.Fatalf("output changed after rejection: %q, %v", data, err)
			}
			img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
			img.SetNRGBA(0, 0, color.NRGBA{R: 24, G: 20, B: 10})
			if err := Write(ctx, path, format, []image.Image{img, img}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			order := binary.LittleEndian
			if format == media.TIFF {
				// The first directory's fourth field is Compression.
				order.PutUint16(data[8+2+3*12+8:], 65535)
			} else {
				// Break the first DIB without invalidating its directory entry.
				order.PutUint32(data[order.Uint32(data[18:]):], 0)
			}
			path = fixture(t, data)
			if _, err := Decode(ctx, path, format, 0); err == nil {
				t.Fatal("accepted broken first image")
			}
			got, err := Decode(ctx, path, format, 2)
			if err != nil || len(got) != 1 {
				t.Fatalf("second image unavailable: %v", err)
			}
			if c := got[0].At(0, 0); c != img.NRGBAAt(0, 0) {
				t.Fatalf("lost color of transparent pixel: %v", c)
			}
		})
	}
}

type cancelImage struct {
	image.Image
	cancel context.CancelFunc
}

func (img cancelImage) At(x, y int) color.Color {
	img.cancel()
	return img.Image.At(x, y)
}

func fixture(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
