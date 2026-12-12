package nativepages

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func singleICO(data []byte, w, h byte) []byte {
	directory := make([]byte, 22)
	directory[2], directory[4], directory[6], directory[7] = 1, 1, w, h
	binary.LittleEndian.PutUint32(directory[14:], uint32(len(data)))
	binary.LittleEndian.PutUint32(directory[18:], 22)
	return append(directory, data...)
}

func TestICOClassicDIB(t *testing.T) {
	order := binary.LittleEndian
	for _, tc := range []struct {
		name  string
		depth uint16
		data  []byte
		masks []uint32
		want  []byte
	}{
		{"RGB555", 16, []byte{0, 124, 31, 0, 0x40, 0, 0, 0}, nil, []byte{255, 0, 0, 255, 0, 0, 255, 0}},
		{"RGB565", 16, []byte{0xe0, 7, 31, 0, 0x40, 0, 0, 0}, []uint32{0xf800, 0x7e0, 31}, []byte{0, 255, 0, 255, 0, 0, 255, 0}},
		{"24-bit padding", 24, []byte{3, 2, 1, 6, 5, 4, 0, 0, 0x80, 0, 0, 0}, nil, []byte{1, 2, 3, 0, 4, 5, 6, 255}},
		{"zero alpha with mask", 32, []byte{3, 2, 1, 0, 6, 5, 4, 0, 0x40, 0, 0, 0}, nil, []byte{1, 2, 3, 255, 4, 5, 6, 0}},
		{"ARGB over mask", 32, []byte{3, 2, 1, 9, 6, 5, 4, 0, 0x80, 0, 0, 0}, nil, []byte{1, 2, 3, 9, 4, 5, 6, 0}},
		{"ARGB no mask", 32, []byte{3, 2, 1, 9, 6, 5, 4, 0}, nil, []byte{1, 2, 3, 9, 4, 5, 6, 0}},
		{"explicit transparent", 32, []byte{3, 2, 1, 0, 6, 5, 4, 0}, []uint32{0xff0000, 0xff00, 0xff, 0xff000000}, []byte{1, 2, 3, 0, 4, 5, 6, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := make([]byte, 40)
			order.PutUint32(header, 40)
			order.PutUint32(header[4:], 2)
			order.PutUint32(header[8:], 2)
			order.PutUint16(header[12:], 1)
			order.PutUint16(header[14:], tc.depth)
			if len(tc.masks) > 0 {
				order.PutUint32(header[16:], 3)
				for _, mask := range tc.masks {
					header = order.AppendUint32(header, mask)
				}
				if len(tc.masks) == 4 {
					order.PutUint32(header, 56)
				}
			}
			path := fixture(t, singleICO(append(header, tc.data...), 2, 1))
			got, err := Decode(context.Background(), path, media.ICO, 1)
			if err != nil {
				t.Fatal(err)
			}
			img := got[0].(*image.NRGBA)
			if !bytes.Equal(img.Pix, tc.want) {
				t.Fatalf("pixels = %v, want %v", img.Pix, tc.want)
			}
		})
	}
}

func TestICOTopDownIndexed(t *testing.T) {
	order := binary.LittleEndian
	for _, depth := range []uint16{1, 2, 4, 8} {
		dib := make([]byte, 40)
		order.PutUint32(dib, 40)
		order.PutUint32(dib[4:], 1)
		order.PutUint32(dib[8:], 0xfffffffc)
		order.PutUint16(dib[12:], 1)
		order.PutUint16(dib[14:], depth)
		order.PutUint32(dib[32:], 2)
		dib = append(dib,
			9, 8, 7, 0, 6, 5, 4, 0,
			1<<(8-depth), 0, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 128, 0, 0, 0,
		)
		img, err := decodeICODIB(dib, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		if img.At(0, 0) != (color.NRGBA{R: 4, G: 5, B: 6, A: 255}) || img.At(0, 1) != (color.NRGBA{R: 7, G: 8, B: 9}) {
			t.Fatalf("wrong row order or mask for %d-bit icon", depth)
		}
		order.PutUint32(dib[32:], 1)
		bad := append(dib[:44:44], dib[48:]...)
		if _, err := decodeICODIB(bad, 1, 2); err == nil {
			t.Fatal("accepted out-of-range palette index")
		}
	}
}

func TestICORejectsPNGDimensionMismatch(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 257, 1))); err != nil {
		t.Fatal(err)
	}
	path := fixture(t, singleICO(b.Bytes(), 0, 1))
	if _, err := Decode(context.Background(), path, media.ICO, 1); err == nil {
		t.Fatal("accepted oversized embedded PNG")
	}
}
