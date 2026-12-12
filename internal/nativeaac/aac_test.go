package nativeaac

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/nativevideo"
)

// A single mono silent AAC-LC frame at 48 kHz, with a seven-byte ADTS header.
var silence = []byte{0xff, 0xf1, 0x4c, 0x40, 0x01, 0x7f, 0xfc, 0x01, 0x18, 0x20, 0x07}

func put(t *testing.T, path string, b []byte) string {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func remux(t *testing.T, in, out string, from, to media.Format) {
	t.Helper()
	var last float64
	err := Convert(t.Context(), in, out, from, to, func(p float64) {
		if p < last || p > 1 {
			t.Errorf("progress %v after %v", p, last)
		}
		last = p
	})
	if err != nil || last != 1 {
		t.Fatalf("convert %s to %s: progress %v, error %v", from, to, last, err)
	}
	d, err := media.Detect(out)
	if err != nil || d.Format != to {
		t.Fatalf("detect: %+v %v", d, err)
	}
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	a, m, b := filepath.Join(dir, "a.aac"), filepath.Join(dir, "m.m4a"), filepath.Join(dir, "b.aac")
	// A leading ID3v2 tag and a protected ADTS frame; neither transport
	// header nor CRC is part of the encoded packet.
	tagged := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x01x"), 0xff, 0xf0, 0x4c, 0x40, 1, 0xbf, 0xfc, 0, 0)
	tagged = append(tagged, silence[7:]...)
	put(t, a, append(tagged, silence...))
	remux(t, a, m, media.AAC, media.M4A)
	remux(t, m, b, media.M4A, media.AAC)
	if !bytes.Equal(read(t, b), bytes.Repeat(silence, 2)) {
		t.Fatal("encoded audio changed")
	}
	for p, f := range map[string]media.Format{a: media.AAC, m: media.M4A, b: media.AAC} {
		if info, err := Probe(t.Context(), p, f); err != nil || info != (Info{48000, 1, 2048}) {
			t.Fatalf("%s probe %+v %v", p, info, err)
		}
	}
	v, err := nativevideo.Probe(t.Context(), m, media.M4A)
	if err != nil || len(v.Streams) != 1 || v.Streams[0].Channels != 1 || v.Streams[0].Rate != 48000 {
		t.Fatalf("independent probe %+v %v", v, err)
	}
}

func TestVideoExtraction(t *testing.T) {
	for _, from := range []media.Format{media.MP4, media.MOV} {
		t.Run(string(from), func(t *testing.T) {
			dir := t.TempDir()
			clip := filepath.Join("..", "nativevideo", "testdata", "clip."+string(from))
			m, a, b := filepath.Join(dir, "m.m4a"), filepath.Join(dir, "a.aac"), filepath.Join(dir, "b.m4a")
			if err := nativevideo.Convert(t.Context(), clip, m, from, media.M4A, nil); err != nil {
				t.Fatal(err)
			}
			remux(t, m, a, media.M4A, media.AAC)
			remux(t, a, b, media.AAC, media.M4A)
			for p, f := range map[string]media.Format{m: media.M4A, a: media.AAC, b: media.M4A} {
				if info, err := Probe(t.Context(), p, f); err != nil || info != (Info{48000, 1, 30 * 1024}) {
					t.Fatalf("%s probe %+v %v", p, info, err)
				}
			}
			payload := func(path string) []byte {
				data := read(t, path)
				offset := bytes.Index(data, []byte("mdat")) + 4
				if be.Uint32(data[offset-8:]) == 1 {
					offset += 8
				}
				return data[offset : bytes.Index(data, []byte("moov"))-4]
			}
			if !bytes.Equal(payload(m), payload(b)) {
				t.Fatal("M4A packet payloads changed")
			}
		})
	}
}

func reject(t *testing.T, data []byte, from media.Format) {
	t.Helper()
	dir := t.TempDir()
	p := put(t, filepath.Join(dir, "in"), data)
	out := filepath.Join(dir, "out")
	to := media.AAC
	if from == media.AAC {
		to = media.M4A
	}
	if _, err := Probe(t.Context(), p, from); err == nil {
		t.Fatal("invalid input passed probe")
	}
	if err := Convert(t.Context(), p, out, from, to, nil); err == nil {
		t.Fatal("invalid input converted")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("partial output: %v", err)
	}
}

func TestMalformedADTS(t *testing.T) {
	for _, b := range [][]byte{nil, silence[:6], silence[:10], []byte("ID3\x04\x00\x00\x00\x00\x00\x00"), []byte("ID3\x04\x00\x00\xff\x00\x00\x00")} {
		reject(t, b, media.AAC)
	}
	for name, change := range map[string]func([]byte){
		"sync":            func(b []byte) { b[0] = 0 },
		"profile":         func(b []byte) { b[2] |= 0x80 },
		"layer":           func(b []byte) { b[1] |= 2 },
		"multiple blocks": func(b []byte) { b[6] |= 1 },
		"rate":            func(b []byte) { b[2] = 0x50 },
		"layout":          func(b []byte) { b[3] = 0x80 },
		"program config":  func(b []byte) { b[3] = 0 },
		"reserved rate":   func(b []byte) { b[2] = 0x7c },
		"MPEG ID":         func(b []byte) { b[1] |= 8 },
		"empty":           func(b []byte) { b[4] = 0; b[5] = 0xff },
	} {
		t.Run(name, func(t *testing.T) {
			b := bytes.Repeat(silence, 2)
			change(b[len(silence):])
			reject(t, b, media.AAC)
		})
	}
}

func TestMalformedM4A(t *testing.T) {
	dir := t.TempDir()
	a := put(t, filepath.Join(dir, "a"), bytes.Repeat(silence, 2))
	m := filepath.Join(dir, "m")
	remux(t, a, m, media.AAC, media.M4A)
	data := read(t, m)
	reject(t, data[:len(data)-1], media.M4A)
	for name, change := range map[string]func([]byte){
		"missing track":      func(b []byte) { copy(b[bytes.Index(b, []byte("trak")):], "free") },
		"video only":         func(b []byte) { copy(b[bytes.Index(b, []byte("soun")):], "vide") },
		"external":           func(b []byte) { b[bytes.Index(b, []byte("url "))+7] = 0 },
		"invalid size":       func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("moov"))-4:], 0xffffffff) },
		"invalid large size": func(b []byte) { be.PutUint64(b[bytes.Index(b, []byte("mdat"))+4:], ^uint64(0)) },
		"wrong description":  func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("stsc"))+20:], 2) },
		"outside mdat":       func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("stco"))+12:], 1) },
		"oversized packet":   func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("stsz"))+16:], maxPacket+1) },
		"oversized count":    func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("stsz"))+12:], 0xffffffff) },
		"timing":             func(b []byte) { be.PutUint32(b[bytes.Index(b, []byte("stts"))+16:], 960) },
		"bad descriptor":     func(b []byte) { b[bytes.Index(b, []byte("esds"))+9] = 127 },
		"HE-AAC":             func(b []byte) { b[bytes.Index(b, []byte{5, 2, 0x11, 0x88})+2] = 0x29 },
	} {
		t.Run(name, func(t *testing.T) {
			b := bytes.Clone(data)
			change(b)
			reject(t, b, media.M4A)
		})
	}
}

func TestCancelAndNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	p := put(t, filepath.Join(dir, "in"), bytes.Repeat(silence, 256))
	out := filepath.Join(dir, "out")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := Convert(ctx, p, out, media.AAC, media.M4A, func(float64) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("partial output")
	}
	put(t, out, []byte("keep"))
	if err := Convert(t.Context(), p, out, media.AAC, media.M4A, nil); err == nil || string(read(t, out)) != "keep" {
		t.Fatal("overwrote output")
	}
}

// Optional independent interoperability check. Only tests run FFmpeg, and
// only when explicitly requested. The normal suite uses local fixtures.
func TestFFmpegInterop(t *testing.T) {
	ff := os.Getenv("FILE2X_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set FILE2X_TEST_FFMPEG to the FFmpeg executable")
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), ff, append([]string{"-nostdin", "-v", "error", "-xerror"}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil || stderr.Len() != 0 {
			t.Fatalf("FFmpeg: %v %s", err, stderr.Bytes())
		}
		return data
	}
	for _, rate := range []string{"44100", "96000"} {
		t.Run(rate, func(t *testing.T) {
			dir := t.TempDir()
			m, a, b := filepath.Join(dir, "m.m4a"), filepath.Join(dir, "a.aac"), filepath.Join(dir, "b.m4a")
			run("-f", "lavfi", "-i", "sine=frequency=731:sample_rate="+rate+":duration=0.31", "-ac", "2", "-c:a", "aac", "-movflags", "+faststart", m)
			remux(t, m, a, media.M4A, media.AAC)
			remux(t, a, b, media.AAC, media.M4A)
			adts := run("-i", m, "-c:a", "copy", "-f", "adts", "-")
			if !bytes.Equal(read(t, a), adts) || !bytes.Equal(run("-i", b, "-c:a", "copy", "-f", "adts", "-"), adts) {
				t.Fatal("packet data differs from FFmpeg")
			}
			decode := func(p string) []byte { return run("-i", p, "-f", "s16le", "-") }
			pcm := decode(a)
			if len(pcm) == 0 || !bytes.Equal(pcm, decode(b)) {
				t.Fatal("decoded samples differ")
			}
		})
	}
}
func TestChunkIndex(t *testing.T) {
	// Fixed sample sizes, two runs, 64-bit offsets and gaps in mdat.
	dir := t.TempDir()
	p := put(t, filepath.Join(dir, "in"), []byte("..abcd.efghijkl"))
	in, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	st := boxes{
		"stsz": words(0, 4, 3),
		"stts": words(0, 1, 3, 1024),
		"stsc": words(0, 2, 1, 1, 1, 2, 2, 1),
		"co64": words(0, 2, 0, 2, 0, 7),
	}
	s := source{ctx: t.Context(), in: in, out: out, size: 15}
	c := config{3, 1}
	if _, err := s.samples(st, c, 0, 15, 3072); err != nil {
		t.Fatal(err)
	}
	var want []byte
	for _, packet := range []string{"abcd", "efgh", "ijkl"} {
		want = append(want, silence[:7]...)
		want = append(want, packet...)
	}
	if !bytes.Equal(read(t, out.Name()), want) {
		t.Fatal("wrong packet order or gap copied")
	}
	s.out = nil
	for _, offset := range []uint64{5, 8, 1<<32 + 7, ^uint64(0)} {
		be.PutUint64(st["co64"][16:], offset)
		if _, err := s.samples(st, c, 0, 15, 3072); err == nil {
			t.Fatalf("invalid second chunk offset %d", offset)
		}
	}
}
