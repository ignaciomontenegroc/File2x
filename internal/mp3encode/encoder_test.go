package mp3encode

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func fixture(rate, channels, depth, samples int, signal func(int, int) float64) []byte {
	le := binary.LittleEndian
	stride := channels * depth / 8
	n := samples * stride
	// Include an odd, padded unknown chunk ahead of fmt.
	b := make([]byte, 54+n+n%2)
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEJUNK\x01\x00\x00\x00x\x00fmt ")
	le.PutUint32(b[26:], 16)
	le.PutUint16(b[30:], 1)
	le.PutUint16(b[32:], uint16(channels))
	le.PutUint32(b[34:], uint32(rate))
	le.PutUint32(b[38:], uint32(rate*stride))
	le.PutUint16(b[42:], uint16(stride))
	le.PutUint16(b[44:], uint16(depth))
	copy(b[46:], "data")
	le.PutUint32(b[50:], uint32(n))
	for i := range samples {
		for ch := range channels {
			v := int32(math.Round(signal(i, ch) * math.Exp2(float64(depth-1))))
			if depth == 8 {
				v += 128
			}
			for j := range depth / 8 {
				b[54+i*stride+ch*(depth/8)+j] = byte(v >> (8 * j))
			}
		}
	}
	return b
}

func encodeFixture(t *testing.T, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "input.wav"), filepath.Join(dir, "out.mp3")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EncodeWAV(t.Context(), src, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func tone(i, ch int) float64 {
	return .5 * math.Sin(float64(i)*(0.04+.13*float64(ch)))
}

func TestEncodeAndProbe(t *testing.T) {
	for _, tc := range []struct{ in, out, channels, depth, n int }{
		{8000, 32000, 1, 8, 1}, {11025, 44100, 2, 16, 731}, {12000, 48000, 1, 24, 1507},
		{16000, 32000, 2, 32, 1200}, {22050, 44100, 1, 8, 3001}, {24000, 48000, 2, 16, 1257},
		{32000, 32000, 1, 24, 1152}, {44100, 44100, 2, 16, 44100}, {48000, 48000, 1, 32, 2200},
		{64000, 32000, 1, 16, 1271}, {88200, 44100, 2, 24, 4087}, {96000, 48000, 2, 32, 8007},
		{176400, 44100, 1, 16, 10005}, {192000, 48000, 2, 24, 9445},
	} {
		t.Run(fmt.Sprint(tc.in), func(t *testing.T) {
			path := encodeFixture(t, fixture(tc.in, tc.channels, tc.depth, tc.n, tone))
			got, err := Probe(t.Context(), path)
			want := Info{tc.out, tc.channels, (int64(tc.n)*int64(tc.out) + int64(tc.in) - 1) / int64(tc.in)}
			if err != nil || got != want {
				t.Fatalf("probe = %+v, %v, want %+v", got, err, want)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			n := (want.Samples+1151)/1152 + 2
			if b[0] != 0xff || b[1] != 0xfb || int64(len(b)) != n*144*160000*int64(tc.channels)/int64(tc.out) {
				t.Fatal("wrong frame size or MPEG version")
			}
		})
	}
}

func TestInvalidWaveAndExclusiveOutput(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "input.wav"), filepath.Join(dir, "out.mp3")
	good := fixture(44100, 1, 16, 1800, tone)
	for _, off := range []int{0, 6, 16, 26, 30, 32, 34, 38, 42, 44, 50} {
		b := bytes.Clone(good)
		b[off] ^= 0x81
		if err := os.WriteFile(src, b, 0600); err != nil {
			t.Fatal(err)
		}
		if err := EncodeWAV(t.Context(), src, dst); err == nil {
			t.Fatalf("accepted bad byte %d", off)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("left output after error")
		}
	}
	if err := os.WriteFile(src, good, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EncodeWAV(t.Context(), src, src); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive open: %v", err)
	}
	if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, good) {
		t.Fatal("changed input")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := EncodeWAV(ctx, src, dst); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Probe(ctx, src); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestExtensibleAndLateFailure(t *testing.T) {
	b := fixture(48000, 1, 24, 5000, tone)
	b = append(b[:46:46], append(make([]byte, 24), b[46:]...)...)
	le := binary.LittleEndian
	le.PutUint32(b[4:], uint32(len(b)-8))
	le.PutUint32(b[26:], 40)
	le.PutUint16(b[30:], 0xfffe)
	le.PutUint16(b[46:], 22)
	le.PutUint16(b[48:], 20)
	copy(b[54:], "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71")
	for i := 78; i < len(b); i += 3 {
		b[i] &= 0xf0
	}
	encodeFixture(t, b)
	b[len(b)-3] |= 1
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "input.wav"), filepath.Join(dir, "out.mp3")
	if err := os.WriteFile(src, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EncodeWAV(t.Context(), src, dst); err == nil {
		t.Fatal("accepted nonzero padding bits")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("incomplete output after late failure")
	}
}

func TestProbeRejectsDamage(t *testing.T) {
	path := encodeFixture(t, fixture(32000, 1, 16, 1600, tone))
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []int{1, 2, 21, 33, 162, 720, 725, 800, len(good) - 1, len(good)} {
		b := bytes.Clone(good)
		if off == len(b) {
			b = b[:off-1]
		} else {
			b[off] ^= 0x80
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Probe(t.Context(), path); err == nil {
			t.Fatalf("accepted corruption at byte %d", off)
		}
	}
}

func TestBitBudget(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 37))
	for j := range 100 {
		var spectrum [576]float64
		for i := range spectrum {
			if rng.IntN(10) <= j%10 {
				spectrum[i] = rng.NormFloat64() * math.Exp2(-float64((i+j)%20))
			}
		}
		budget := 1800 + rng.IntN(2296)
		g := quantize(&spectrum, j%3, budget)
		w := bitWriter{data: make([]byte, 512)}
		g.writeMain(&w, &spectrum, &boundaries[j%3])
		if w.pos != g.length || g.length > budget {
			t.Fatalf("wrote %d, counted %d, budget %d", w.pos, g.length, budget)
		}
	}
}
