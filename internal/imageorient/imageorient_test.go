package imageorient

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"testing"
)

func tiff(order binary.ByteOrder, v uint16) []byte {
	p := make([]byte, 30)
	copy(p, "II")
	if order == binary.BigEndian {
		copy(p, "MM")
	}
	order.PutUint16(p[2:], 42)
	order.PutUint32(p[4:], 12)
	order.PutUint16(p[12:], 1)
	order.PutUint16(p[14:], 0x112)
	order.PutUint16(p[16:], 3)
	order.PutUint32(p[18:], 1)
	order.PutUint16(p[22:], v)
	return p
}

func jpeg(p []byte) []byte {
	// Skip APP0 and a non-EXIF APP1, then accept marker fill.
	h := []byte("\xff\xd8\xff\xe0\x00\x03x\xff\xe1\x00\x08abcdef\xff\xff\xe1")
	h = binary.BigEndian.AppendUint16(h, uint16(len(p)+8))
	return append(append(h, exifPrefix...), p...)
}

func pngExif(p []byte) []byte {
	h := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), uint32(len(p)))
	payload := append([]byte("eXIf"), p...)
	return binary.BigEndian.AppendUint32(append(h, payload...), crc32.ChecksumIEEE(payload))
}

func webpExif(p []byte) []byte {
	chunks := []byte("WEBPJUNK\x01\x00\x00\x00x\x00EXIF")
	chunks = append(binary.LittleEndian.AppendUint32(chunks, uint32(len(p))), p...)
	return append(binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(chunks))), chunks...)
}

func TestRead(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for v := 1; v <= 8; v++ {
			p := tiff(order, uint16(v))
			prefixed := append([]byte(exifPrefix), p...)
			for name, data := range map[string][]byte{"jpeg": jpeg(p), "png": pngExif(p), "webp": webpExif(prefixed), "raw webp": webpExif(p), "tiff": p} {
				if got := Read(bytes.NewReader(data)); got != v {
					t.Fatalf("%s %s: got %d, want %d", name, order, got, v)
				}
			}
		}
	}
}

func TestInvalidMetadata(t *testing.T) {
	p := tiff(binary.LittleEndian, 6)
	badCRC := pngExif(p)
	badCRC[len(badCRC)-1] ^= 1
	shortRIFF := webpExif(p)
	shortRIFF[4]--
	for name, data := range map[string][]byte{
		"missing":      []byte("unrecognized file"),
		"scan":         []byte("\xff\xd8\xff\xda" + string(jpeg(p))),
		"short marker": []byte("\xff\xd8\xff\xe1\x00\x01" + string(jpeg(p))),
		"crc":          badCRC, "riff": shortRIFF,
		"oversized": webpExif(append(p, make([]byte, maxExif)...)),
		"value":     jpeg(tiff(binary.BigEndian, 9)),
	} {
		if got := Read(bytes.NewReader(data)); got != 1 {
			t.Errorf("%s: got %d", name, got)
		}
	}
	for i, v := range map[int]byte{0: 0, 2: 0, 7: 255, 12: 2, 14: 0, 16: 4, 18: 2, 22: 0} {
		bad := bytes.Clone(p)
		bad[i] = v
		if got := Read(bytes.NewReader(jpeg(bad))); got != 1 {
			t.Errorf("bad TIFF byte %d: got %d", i, got)
		}
	}
	for _, data := range [][]byte{jpeg(p), pngExif(p), webpExif(p)} {
		for i := range data {
			if got := Read(bytes.NewReader(data[:i])); got != 1 {
				t.Fatalf("truncated %x at %d: got %d", data[:4], i, got)
			}
		}
	}
}

func TestScanLimit(t *testing.T) {
	// A long run of legitimate JPEG fill bytes must still stop at the cap.
	fill := bytes.Repeat([]byte{0xff}, maxScan)
	r := io.LimitReader(io.MultiReader(bytes.NewReader([]byte{0xff, 0xd8}), bytes.NewReader(fill)), maxScan+2).(*io.LimitedReader)
	if got := Read(r); got != 1 || r.N != 2 {
		t.Fatalf("got %d, remaining %d", got, r.N)
	}
}

func TestApply(t *testing.T) {
	b := image.Rect(-4, 7, -1, 9)
	src := image.NewNRGBA64(b)
	for i := range 6 {
		src.SetNRGBA64(b.Min.X+i%3, b.Min.Y+i/3, color.NRGBA64{R: uint16(i + 1), G: 0x1234, B: 0xfedc, A: uint16(i)})
	}
	for i, want := range []string{"123456", "321654", "654321", "456123", "142536", "415263", "635241", "362514"} {
		got, err := Apply(t.Context(), src, i+1)
		if err != nil {
			t.Fatal(err)
		}
		w, h := 3, 2
		if i >= 4 {
			w, h = h, w
		}
		if got.Bounds().Size() != image.Pt(w, h) {
			t.Fatalf("%d: bounds %v", i+1, got.Bounds())
		}
		for j, id := range want {
			n := int(id - '1')
			expected := src.NRGBA64At(b.Min.X+n%3, b.Min.Y+n/3)
			pt := got.Bounds().Min.Add(image.Pt(j%w, j/w))
			if c := got.At(pt.X, pt.Y); c != expected {
				t.Fatalf("%d at %v: got %v, want %v", i+1, pt, c, expected)
			}
		}
	}
}

type cancelImage struct {
	image.Image
	cancel context.CancelFunc
}

func (s cancelImage) At(x, y int) color.Color {
	s.cancel()
	return s.Image.At(x, y)
}

func TestIdentityAndCancellation(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if n := testing.AllocsPerRun(10, func() {
		if got, err := Apply(ctx, src, 1); got != src || err != nil {
			t.Fatal("identity changed source")
		}
	}); n != 0 {
		t.Fatalf("identity allocated %v times", n)
	}
	for _, s := range []image.Image{cancelImage{src, cancel}, src} {
		if got, err := Apply(ctx, s, 6); got != nil || err != context.Canceled {
			t.Fatalf("got %v, %v", got, err)
		}
	}
}
