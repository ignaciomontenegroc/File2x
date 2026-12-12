package nativeaudio

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A plain PCM fixture with an odd unknown chunk, a nonstandard rate and
// a mixture of predictable data and full-range samples.
func wave(depth, channels, n int) []byte {
	stride := channels * depth / 8
	h := make([]byte, 54+n*stride+(n*stride&1))
	copy(h, "RIFF")
	le.PutUint32(h[4:], uint32(len(h)-8))
	copy(h[8:], "WAVEJUNK\x01\x00\x00\x00x\x00fmt \x10\x00\x00\x00\x01\x00")
	le.PutUint16(h[32:], uint16(channels))
	le.PutUint32(h[34:], 32000)
	le.PutUint32(h[38:], uint32(stride*32000))
	le.PutUint16(h[42:], uint16(stride))
	le.PutUint16(h[44:], uint16(depth))
	copy(h[46:], "data")
	le.PutUint32(h[50:], uint32(n*stride))
	for i := range n * channels {
		v := uint32(i * 3)
		if i/channels >= blockSize {
			v = uint32(i) * 0x9e3779b1
		}
		if i < 4 {
			v = []uint32{0, 1 << (depth - 1), (1 << (depth - 1)) - 1, 0xffffffff}[i]
		}
		for j := range depth / 8 {
			h[54+i*(depth/8)+j] = byte(v >> (8 * j))
		}
	}
	return h
}

func TestLosslessRoutes(t *testing.T) {
	for _, tc := range []struct{ depth, ch, n int }{{8, 1, 1}, {8, 1, 8193}, {16, 2, 12145}, {24, 6, 8323}, {32, 8, 8197}, {16, 1, blockSize*130 + 2}} {
		t.Run(fmt.Sprintf("%dbit-%dch-%d", tc.depth, tc.ch, tc.n), func(t *testing.T) {
			raw := wave(tc.depth, tc.ch, tc.n)
			src := writeFile(t, raw)
			for _, route := range [][]media.Format{{media.WAV, media.AIFF, media.FLAC, media.WAV}, {media.WAV, media.FLAC, media.AIFF, media.WAV}} {
				path := src
				for i, next := range route[1:] {
					out := filepath.Join(t.TempDir(), "output")
					prev := -1.0
					err := Convert(t.Context(), path, out, route[i], next, func(f float64) {
						if f < prev || f > 1 || (prev < 0 && f != 0) {
							t.Errorf("invalid progress %v after %v", f, prev)
						}
						prev = f
					})
					if err != nil || prev != 1 {
						t.Fatalf("%s to %s progress %v: %v", route[i], next, prev, err)
					}
					info, err := Probe(t.Context(), out, next)
					if err != nil || info.Rate != 32000 || info.Bits != tc.depth || info.Channels != tc.ch || info.Samples != int64(tc.n) || info.Codec == "" {
						t.Fatalf("%s probe %+v: %v", next, info, err)
					}
					path = out
				}
				got := readFile(t, path)
				if !bytes.Equal(got[len(got)-len(raw)+54:], raw[54:]) {
					t.Fatal("PCM changed")
				}
			}
		})
	}
}

// A 32-frame ramp encoded with FFmpeg's FLAC encoder (-ch_mode mid_side
// -compression_level 8), with the optional comment removed. Exercises LPC,
// wasted bits, mid/side, constant subframes and an unknown stream length.
func externalFLAC(t *testing.T) []byte {
	t.Helper()
	data, err := hex.DecodeString("664c61438000002212001200000000004a580ac442f00000000000000000000000000000000000000000" +
		"fff869a8001f08471fc1fc5fc9fcde6297eb4b0331ff8a801ff24924924924210842021fff9da0")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDecodeLPC(t *testing.T) {
	path := writeFile(t, externalFLAC(t))
	info, err := Probe(t.Context(), path, media.FLAC)
	if err != nil || info.Samples != 32 {
		t.Fatalf("probe %+v: %v", info, err)
	}
	out := filepath.Join(t.TempDir(), "output.wav")
	if err := Convert(t.Context(), path, out, media.FLAC, media.WAV, nil); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, out)[44:]
	for i := -16; i < 16; i++ {
		for c := range 2 {
			v := int16(le.Uint16(got[(i+16)*4+c*2:]))
			if int(v) != i*64+c*32 {
				t.Fatalf("frame %d channel %d got %d", i, c, v)
			}
		}
	}
}

func TestAIFFOffsetAndSigned8(t *testing.T) {
	src := wave(8, 1, 3)
	copy(src[54:], []byte{0, 128, 255})
	out := filepath.Join(t.TempDir(), "test.aiff")
	if err := Convert(t.Context(), writeFile(t, src), out, media.WAV, media.AIFF, nil); err != nil {
		t.Fatal(err)
	}
	b := readFile(t, out)
	if !bytes.Equal(b[54:], []byte{128, 0, 127, 0}) || be.Uint32(b[42:]) != 11 || int(be.Uint32(b[4:])) != len(b)-8 {
		t.Fatalf("incorrect AIFF %x", b)
	}
	b = append(append(b[:54:54], 1, 2), b[54:]...)
	be.PutUint32(b[46:], 2)
	be.PutUint32(b[42:], 13)
	be.PutUint32(b[4:], uint32(len(b)-8))
	dst := filepath.Join(t.TempDir(), "test.wav")
	if err := Convert(t.Context(), writeFile(t, b), dst, media.AIFF, media.WAV, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, dst)[44:], src[54:]) {
		t.Fatal("wrong signed PCM")
	}
	be.PutUint32(b[46:], 99)
	if _, err := Probe(t.Context(), writeFile(t, b), media.AIFF); err == nil {
		t.Fatal("invalid AIFF offset accepted")
	}
}

func TestRejectCorruption(t *testing.T) {
	for _, at := range []int{0, 7, 8, 18, 25, 26, 42, 48, 58, 80} {
		p := externalFLAC(t)
		p[at] ^= 1
		path := writeFile(t, p)
		if _, err := Probe(t.Context(), path, media.FLAC); err == nil {
			t.Errorf("accepted FLAC corruption at %d", at)
		}
		out := filepath.Join(t.TempDir(), "out")
		if err := Convert(t.Context(), path, out, media.FLAC, media.WAV, nil); err == nil {
			t.Errorf("converted damaged FLAC at %d", at)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Error("partial file left behind")
		}
	}
	for _, at := range []int{0, 4, 8, 16, 26, 30, 32, 38, 42, 44, 50} {
		p := wave(16, 2, 10)
		p[at] ^= 0x80
		if _, err := Probe(t.Context(), writeFile(t, p), media.WAV); err == nil {
			t.Errorf("accepted WAV corruption at %d", at)
		}
	}
}

func TestCancellationAndExistingOutput(t *testing.T) {
	src := writeFile(t, wave(16, 2, 10000))
	out := filepath.Join(t.TempDir(), "out")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := Convert(ctx, src, out, media.WAV, media.FLAC, func(f float64) {
		if f > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("partial file left behind")
	}
	if _, err := Probe(ctx, src, media.WAV); !errors.Is(err, context.Canceled) {
		t.Fatalf("probe cancellation: %v", err)
	}
	before := readFile(t, src)
	if err := Convert(t.Context(), src, src, media.WAV, media.AIFF, nil); err == nil || !bytes.Equal(before, readFile(t, src)) {
		t.Fatal("overwrote input")
	}
}

func TestPackedAndExtensiblePCM(t *testing.T) {
	for _, depth := range []int{4, 7, 12, 20, 25, 31} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			width := (depth + 7) / 8
			p := wave(width*8, 1, 259)
			le.PutUint16(p[44:], uint16(depth))
			for i := range 259 {
				p[54+i*width] &= byte(0xff << (width*8 - depth))
			}
			src := writeFile(t, p)
			for _, route := range [][2]media.Format{{media.WAV, media.FLAC}, {media.FLAC, media.AIFF}, {media.AIFF, media.WAV}} {
				out := filepath.Join(t.TempDir(), "result")
				if err := Convert(t.Context(), src, out, route[0], route[1], nil); err != nil {
					t.Fatal(err)
				}
				info, err := Probe(t.Context(), out, route[1])
				if err != nil || info.Bits != depth || info.Samples != 259 {
					t.Fatalf("%s probe %+v: %v", route[1], info, err)
				}
				src = out
			}
			b := readFile(t, src)
			if !bytes.Equal(b[68:], p[54:]) {
				t.Fatal("packed PCM changed")
			}
			b[68] |= 1
			if err := Convert(t.Context(), writeFile(t, b), filepath.Join(t.TempDir(), "out"), media.WAV, media.FLAC, nil); err == nil {
				t.Fatal("accepted nonzero padding bits")
			}
		})
	}
}

func TestLittleEndianAIFC(t *testing.T) {
	p := wave(16, 2, 7)
	path := filepath.Join(t.TempDir(), "out.aiff")
	if err := Convert(t.Context(), writeFile(t, p), path, media.WAV, media.AIFF, nil); err != nil {
		t.Fatal(err)
	}
	b := readFile(t, path)
	aifc := append(b[:38:38], []byte("sowt\x00\x00")...)
	aifc = append(aifc, b[38:54]...)
	aifc = append(aifc, p[54:]...)
	copy(aifc[8:], "AIFC")
	be.PutUint32(aifc[4:], uint32(len(aifc)-8))
	be.PutUint32(aifc[16:], 24)
	dst := filepath.Join(t.TempDir(), "out.wav")
	if err := Convert(t.Context(), writeFile(t, aifc), dst, media.AIFF, media.WAV, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, dst)[44:], p[54:]) {
		t.Fatal("AIFF-C byte order changed")
	}
	copy(aifc[38:], "fl32")
	if _, err := Probe(t.Context(), writeFile(t, aifc), media.AIFF); err == nil {
		t.Fatal("accepted floating point AIFF-C")
	}
}

func TestTruncatedFLAC(t *testing.T) {
	p := externalFLAC(t)
	for i := range len(p) {
		s, err := readFLAC(t.Context(), bytes.NewReader(p[:i]), int64(i))
		if err == nil {
			_, err = s.decodeFLAC(t.Context(), nil)
		}
		if err == nil {
			t.Fatalf("accepted %d out of %d bytes", i, len(p))
		}
	}
}

func TestFLACCompression(t *testing.T) {
	raw := wave(16, 2, blockSize)
	path := filepath.Join(t.TempDir(), "out.flac")
	if err := Convert(t.Context(), writeFile(t, raw), path, media.WAV, media.FLAC, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(readFile(t, path)); n >= len(raw)/2 {
		t.Fatalf("expected a compressed ramp, got %d bytes for %d input bytes", n, len(raw))
	}
}
