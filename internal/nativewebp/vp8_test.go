package nativewebp

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"testing"
)

// Independently encoded test patterns. The last two use libvpx keyframes
// wrapped in RIFF. The other images and all expected straight RGBA hashes
// were produced with Pillow and libwebp 1.6.0. Tests require only Go.
const (
	tinyVP8 = "524946463800000057454250565038202c000000b001009d012a0100010002003425a00274ba0005d40000fe" +
		"f14dad6caac53fff5c07ff380ffe701fcac00000"
	solidVP8 = "524946464a00000057454250565038203e0000003003009d012a210014003e6d369748a4232221256800800d" +
		"89670076000058ced59800fef0e8f7fe09ea5ca3fffeb80ffe701ffce03f96be6a5c04000000"
	gradientVP8 = "52494646d40000005745425056503820c80000007006009d012a27001f003ea954a54da624a3a2256800c015" +
		"096c00b11f9cb8bfa5fe4072886c08327b82b59647016c9a54571da4c9fd8d8e1545f90000fefde4bc1a470d" +
		"d5c4e02166293766f1bc7ec33dd35ae9accf39fee73fb9fdfe33df8b74a9f1dd867f1a72d57c7effb25b6989" +
		"7d76e637b91089166e32767fff3445f3fe85cf67ffeac5be7fd0ddb89d016a0c6dffc52ae4f15f1b0c31364f" +
		"01d93afc060a3773511c701bd0881d191293813128a605370fbe93d7faca3f7424473ebf2659e90ede554000"
	lowQualityVP8 = "524946466a01000057454250565038205e0100007009009d012a560061003ffdfeff7fbfbbb7b233147f83f0" +
		"3f896c1c500db1a1ac5cea312d024fbcbddd0b9f96ea89cd40feb31fbde2c9ffb52257dfa19f39669f7a5d27" +
		"7dafe63285a87faf15c7dbebf4fff60000fed237540838391b0e908491496a2d8f93218bf8191f6c1458a6e6" +
		"1797cdc03a36af7be5a0af0fbe5c813717ab5bb4abf36d462f6e02de2904e0ea761d89ea231cd574f1289f36" +
		"d8dcdbf21d2c398866695374905d3f9c846f34ec4057edfd8fa877dfc3db64ec80ec7184c302acc1cdbeb2f6" +
		"4d3d7f095f0d0348511c51b506a1be397edb4e34f905bcce6885917b5d1b5c37dc469c7b923365289219326e" +
		"75c0fc42d89ca69ce4808c7629d6c82f870558060e08880528d192ea09e3d47e429237a8d5edd7e89cd03150" +
		"28775e4ece0514ad7b92987fbddd362fe79f3901b017e365bd92ecc8ae486c8d3d066618471b82e0d61733b9" +
		"97d38bae7d0a6588c7801492d40834000000"
	rawAlphaVP8 = "524946465200000057454250565038580a00000010000000010000020000414c504807000000000009081110" +
		"190056503820240000005001009d012a0200030002c04825940004740000fef739c5369d4cb5233a0f714e5e" +
		"0000"
	compressedAlphaVP8 = "52494646a800000057454250565038580a00000010000000140000120000414c5048100000000520d2b6197c" +
		"fd1b3f8c88080000763c5650382072000000f003009d012a150013003e55208c4523a2211bf400380544b300" +
		"4e97494047f6ecbb4e9b3162fc2800fefebf5f8cb30d0aad6b1e22efed9187360f3a5503cd744956a7df5008" +
		"1005e113ae3803d52a31867eefe9f4758679337070506010a5251a1f87303c7331d6d97b43541b7b1d280000"
	twoPartitionsVP8 = "524946466a00000057454250565038205e000000b004009d012a13002f000047088585888584884202000b10" +
		"61390fc885d490f9b9fffe619bd3f4bb65fd0d05be6c00200000fefffefb48cbe29bfe1769df8f263ea94654" +
		"b6e2441482830a7f73d6129f8480d804d23a142a85d7d5455000"
	eightPartitionsVP8 = "524946468800000057454250565038207b0000003005009d012a0c004a00004708858588858488c2020047d9" +
		"a5bfa19326ec70f36eb5b465d44f86055d9cb6282738ae6410b3400f00000900000700000700000a00000100" +
		"00010000fefffefb48cbe29bfe175a5b2f6a00d8cf4fd30130d63d20a05c26714ee620a05c26714ee620a05c" +
		"26b4734ffe79ee0000000000"
)

func vp8Fixture(t testing.TB, s string) []byte {
	t.Helper()
	data, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLossyReference(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		w, h       int
		sha        string
	}{
		{"tiny", tinyVP8, 1, 1, "62359760778f60ae2afb264d05599351317b0d6be08c46571865f853f071b616"},
		{"solid", solidVP8, 33, 20, "5c294bff6691bfa9d66ba4d00d0005db9b34b00f33c497fb163cb5c67b0b6b62"},
		{"rgb", gradientVP8, 39, 31, "60bb9af8289ea823be22b489bc49303395994f155bf54219f31db8cc18e5f0a6"},
		{"gradient0q0", lowQualityVP8, 86, 97, "9fe1d64e5d742efefec048392d898360c3abd682295c0f38eb17d8539e427ad4"},
		{"raw", rawAlphaVP8, 2, 3, "dd15581db4dcf6613a4615e53f3f6644069b9e5637af48e8af3705268ec70b1d"},
		{"alpha", compressedAlphaVP8, 21, 19, "cef7544b53197a3ca1073d8b6185fb6fb3c1fadb964174b4092d3f4b46b0f665"},
		{"libvpx19p2", twoPartitionsVP8, 19, 47, "402cf708c3868723f3e53e8a4fba298ef832018b35e47ae6c2777a7976878ce4"},
		{"libvpx12p8", eightPartitionsVP8, 12, 74, "fd1edf16a28c264d40c32082e94617b9c21c3b3288351198b3875ca7005abaf3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := vp8Fixture(t, tc.file)
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || format != "webp" || cfg.Width != tc.w || cfg.Height != tc.h || cfg.ColorModel != color.NRGBAModel {
				t.Fatalf("config %v %q %v", cfg, format, err)
			}
			img, format, err := image.Decode(bytes.NewReader(data))
			if err != nil || format != "webp" {
				t.Fatalf("decode %q %v", format, err)
			}
			got := img.(*image.NRGBA)
			hash := sha256.Sum256(got.Pix)
			if got.Bounds() != image.Rect(0, 0, tc.w, tc.h) || hex.EncodeToString(hash[:]) != tc.sha {
				t.Fatalf("got %v with RGBA hash %x, want %dx%d %s", got.Bounds(), hash, tc.w, tc.h, tc.sha)
			}
		})
	}
}

func TestAlphaFilters(t *testing.T) {
	data := vp8Fixture(t, rawAlphaVP8)
	// The same 2x3 alpha raster encoded with each prediction method.
	for filter, residuals := range [][]byte{
		{0, 9, 8, 17, 16, 25},
		{0, 9, 8, 9, 8, 9},
		{0, 9, 8, 8, 8, 8},
		{0, 9, 8, 0, 8, 0},
	} {
		data[38] = byte(filter << 2)
		copy(data[39:], residuals)
		got, err := Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []byte{0, 9, 8, 17, 16, 25} {
			if a := got.(*image.NRGBA).Pix[i*4+3]; a != want {
				t.Errorf("filter %d sample %d: alpha %d want %d", filter, i, a, want)
			}
		}
	}
}

func TestInvalidLossyContainer(t *testing.T) {
	reject := func(data []byte) {
		t.Helper()
		if _, err := DecodeConfig(bytes.NewReader(data)); err == nil {
			t.Errorf("config accepted %x", data)
		}
		if _, err := Decode(bytes.NewReader(data)); err == nil {
			t.Errorf("decode accepted %x", data)
		}
	}
	data := vp8Fixture(t, rawAlphaVP8)
	for i := range data {
		reject(data[:i])
	}
	ext, alpha, frame := data[12:30], data[30:46], data[46:]
	for _, file := range [][]byte{
		riff(ext, frame), riff(frame, frame), riff(alpha, frame), riff(ext, alpha, alpha, frame),
		riff(ext, alpha), riff(frame, alpha), riff(ext, chunk("ALPH", []byte{0, 0}), frame),
		riff(ext, chunk("ALPH", []byte{2, 0}), frame),
		riff(ext, alpha, encoded(t, image.NewNRGBA(image.Rect(0, 0, 2, 3)))[12:]),
	} {
		reject(file)
	}
	for _, mutate := range []func([]byte){
		func(p []byte) { p[20] = 0 },     // alpha without VP8X flag
		func(p []byte) { p[24]++ },       // canvas mismatch
		func(p []byte) { p[54] |= 1 },    // interframe
		func(p []byte) { p[54] &^= 16 },  // hidden frame
		func(p []byte) { p[54] |= 8 },    // reserved version
		func(p []byte) { p[56] = 0xff },  // partition exceeds payload
		func(p []byte) { p[57] = 0 },     // start code
		func(p []byte) { p[60] = 0 },     // zero width
		func(p []byte) { p[63] |= 0x40 }, // scaling
		func(p []byte) { binary.LittleEndian.PutUint32(p[60:], 0x3fff3fff) },
		func(p []byte) { p[24], p[25], p[26] = 255, 255, 255 }, // excessive alpha canvas
	} {
		b := bytes.Clone(data)
		mutate(b)
		reject(b)
	}
}

func TestVP8PartitionBounds(t *testing.T) {
	multi := vp8Fixture(t, twoPartitionsVP8)[20:]
	first := int(binary.LittleEndian.Uint32(multi)&0xffffff) >> 5
	badSize := bytes.Clone(multi)
	copy(badSize[10+first:], []byte{255, 255, 255})
	shortControl := bytes.Clone(multi)
	shortControl[0], shortControl[1] = 0x50, 0
	// Short token partitions cannot borrow from the next partition or chunk.
	shortFirst := bytes.Clone(multi)
	shortFirst[10+first] = 1
	shortLast := multi[:len(multi)-10]
	for _, frame := range [][]byte{badSize, shortControl, shortFirst, shortLast} {
		file := riff(chunk("VP8 ", frame), chunk("EXIF", multi))
		if _, err := Decode(bytes.NewReader(file)); err == nil {
			t.Fatalf("invalid partition accepted: %x", frame)
		}
	}
	ext := vp8Fixture(t, rawAlphaVP8)
	file := riff(ext[12:30], chunk("ALPH", []byte{1, 0}), ext[46:])
	if _, err := Decode(bytes.NewReader(file)); err == nil {
		t.Fatal("truncated VP8L alpha accepted")
	}
}

func FuzzVP8(f *testing.F) {
	for _, seed := range []string{gradientVP8, lowQualityVP8, twoPartitionsVP8, tinyVP8} {
		f.Add(vp8Fixture(f, seed)[20:])
	}
	f.Fuzz(func(t *testing.T, payload []byte) {
		if len(payload) < 10 || len(payload) > 8192 {
			t.Skip()
		}
		file := riff(chunk("VP8 ", payload))
		// Keep the real dimensions of seed frames while bounding allocations.
		file[26] &= 127
		file[27] = 0
		file[28] &= 127
		file[29] = 0
		got, err := Decode(bytes.NewReader(file))
		if err == nil && got.Bounds() != image.Rect(0, 0, int(file[26]), int(file[28])) {
			t.Fatalf("wrong bounds %v", got.Bounds())
		}
	})
}
