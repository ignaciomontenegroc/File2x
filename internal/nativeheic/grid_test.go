package nativeheic

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"testing"
)

// A synthetic 128x64 YCbCr gradient encoded with x265 (CTU 32,
// tu-intra-depth 1, default scaling list, wavefronts, full range, QP 20).
// Keep only the parameter sets and IDR. Tests need no external tools.
func gridFixture(t *testing.T) []byte {
	t.Helper()
	decode := func(text string) []byte {
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cfg := decode("AQNwAAAAsAAAAAAAWvAA/P34+AAACwOgAAEAF0ABDAH//wQIAAADAJ+oAAADAAAeugJAoQABACtCAQEECAAAAwCfqAAAAwAAHqAQIEFlurk5XgLcCAgYEAAAAwAQAAADABCAogABAAZEAcBxgxI=")
	slice := decode("KAGvCdCZzD49OqLyReAsIZ6cehBPYL9H42DZohzSyWlGnicWMShZHpNHVIFJAKrVUKiPzbZBtYZphmwcgaMz4xAe" +
		"7xuxrn945bl2jx2Zdfn9tZU1Ge/g0IuY4ANyKnsllA4CwQtdk09Z99otSDw1zV35UBXuLUoUBC0I4405Hcyv9Uyt" +
		"VTQDboK/QJOR0/sBomRlWukhLcIJ13YPhYe4kThIaYL0mCCx7Mduy09t3QwIT6CkoUUg/ZKDvJfPdR5RTJF3oOUs" +
		"LA5wVVYuAEOOfj7hSGCI0M3tomAZJcNoMvBfb069xuMn4fKcjLnu+7yVRXS+kt6aO/WLIXwIt2ik1NAU6C+hyDrw" +
		"io+TMEgLZ5JNWw6b9UcAw3Tedh516msvn4wOtxuTnBowZbrK1DOkfgMn0t01DXaZ+aGU/zFMYoSA689+MRvLhH2O" +
		"+fcfyOek3SxjG5p8BsgUaeTAU0qfvCTXVrmtFHxHQFj3hqu1vGDd4/Hmwx5Kn4xlIdd+fv5dRvIzNXyfz6eoL6kS" +
		"EhQMt6jhrFQFIz3gTjS0x0tWG5L6OabFrjpslW/Yzx/z9/LqN5GZq+T+fT1TEAutXcCrTbh+7TQS6Canq8cJG5ls" +
		"SX5c3AgccRhKQuGyPD/w+Pjg7GEp1VLZZD0C7KRz6KDktdieJqxzD2EuYGh9NuAt+I23dMSJ9jLLZgo79j354fJ6" +
		"jDTQDTuFoFO9KHOO9scv1myIcOfOkxImzyshhLlmDwdhpLoCcaluOQyX/zNIeXvspq2+n34YuwmsSdIadJ3T6zUW" +
		"gA==")
	sample := append(words(len(slice)), slice...)
	ftyp := box("ftyp", []byte("heic"), words(0), []byte("mif1heic"))
	handler := box("hdlr", words(0, 0), []byte("pict"), words(0, 0, 0))
	primary := box("pitm", words(0), []byte{0, 3})
	info := box("iinf", words(0), []byte{0, 3},
		box("infe", words(2<<24|1), []byte{0, 1, 0, 0}, []byte("hvc1\x00")),
		box("infe", words(2<<24|1), []byte{0, 2, 0, 0}, []byte("hvc1\x00")),
		box("infe", words(2<<24), []byte{0, 3, 0, 0}, []byte("grid\x00")))
	refs := box("iref", words(0), box("dimg", []byte{0, 3, 0, 2, 0, 1, 0, 2}))
	props := box("iprp", box("ipco", box("hvcC", cfg), box("ispe", words(0, 128, 64)), box("ispe", words(0, 234, 60)), box("irot", []byte{1})),
		box("ipma", words(0, 3), []byte{0, 1, 2, 129, 2, 0, 2, 2, 129, 2, 0, 3, 2, 3, 132}))
	data := box("idat", []byte{0, 0, 0, 1, 0, 234, 0, 60}, sample, sample)
	loc := box("iloc", words(1<<24), []byte{0x44, 0, 0, 3},
		[]byte{0, 1, 0, 1, 0, 0, 0, 1}, words(8, len(sample)),
		[]byte{0, 2, 0, 1, 0, 0, 0, 1}, words(8+len(sample), len(sample)),
		[]byte{0, 3, 0, 1, 0, 0, 0, 1}, words(0, 8))
	return append(ftyp, box("meta", words(0), handler, primary, info, refs, props, data, loc)...)
}

func TestTransformGrid(t *testing.T) {
	data := gridFixture(t)
	cfg, err := DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 60 || cfg.Height != 234 {
		t.Fatalf("config %+v: %v", cfg, err)
	}
	img, err := Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	y := img.(*image.YCbCr)
	h := sha256.New()
	h.Write(y.Y)
	h.Write(y.Cb)
	h.Write(y.Cr)
	// Independent FFmpeg decode, repeated horizontally, cropped and rotated.
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "739b5118976342d46d6848c44877d9eaf51d5fe01d4c698e9ea8ccc45da51053" {
		t.Fatalf("decoded YCbCr hash %s", got)
	}
}

func TestInvalidGrid(t *testing.T) {
	data := gridFixture(t)
	second := 12 + 4 + int(binary.BigEndian.Uint32(data[bytes.Index(data, []byte("idat"))+12:]))
	for _, tc := range []struct {
		name, box string
		offset    int
		value     uint16
	}{
		{"unknown tile", "dimg", 10, 4},
		{"duplicate tile", "dimg", 10, 1},
		{"missing column", "idat", 6, 0},
		{"grid size mismatch", "idat", 8, 255},
		{"external reference", "iloc", 16, 1},
		{"invalid second sample", "idat", second, 65535},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := gridFixture(t)
			i := bytes.Index(data, []byte(tc.box)) + tc.offset
			binary.BigEndian.PutUint16(data[i:], tc.value)
			if _, err := Decode(bytes.NewReader(data)); err == nil {
				t.Fatal("accepted invalid grid")
			}
		})
	}
}
