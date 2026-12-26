package nativevideo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// The fixtures are synthetic 600 ms clips of solid red at 5 fps with mono
// silence, encoded once with FFmpeg (libx264/AAC or libvpx-vp9/libopus).
// Tests and application code need no external programs.
func fixture(f media.Format) string { return filepath.Join("testdata", "clip."+string(f)) }

func load(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRemux(t *testing.T) {
	for _, pair := range [][2]media.Format{{media.MP4, media.MOV}, {media.MOV, media.MP4}, {media.MKV, media.WebM}, {media.WebM, media.MKV}, {media.MP4, media.M4A}, {media.MOV, media.M4A}} {
		from, to := pair[0], pair[1]
		t.Run(string(from)+"-"+string(to), func(t *testing.T) {
			ctx := t.Context()
			input := fixture(from)
			output := filepath.Join(t.TempDir(), "out."+string(to))
			before, err := Probe(ctx, input, from)
			if err != nil {
				t.Fatal(err)
			}
			v, a := "h264", "aac"
			if from == media.MKV || from == media.WebM {
				v, a = "vp9", "opus"
			}
			want := []Stream{{Type: "video", Codec: v, Width: 48, Height: 32}, {Type: "audio", Codec: a, Rate: 48000, Channels: 1}}
			if before.Duration < .599 || before.Duration > .61 || !reflect.DeepEqual(before.Streams, want) {
				t.Fatalf("probe = %+v", before)
			}
			var last float64
			if err := Convert(ctx, input, output, from, to, func(p float64) {
				if p < last || p > 1 {
					t.Errorf("progress %f after %f", p, last)
				}
				last = p
			}); err != nil {
				t.Fatal(err)
			}
			if last != 1 {
				t.Fatalf("progress = %v", last)
			}
			detected, err := media.Detect(output)
			if err != nil || detected.Format != to {
				t.Fatalf("detection = %+v %v", detected, err)
			}
			after, err := Probe(ctx, output, to)
			if err != nil {
				t.Fatal(err)
			}
			if to == media.M4A {
				before.Streams = before.Streams[1:]
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("before %+v after %+v", before, after)
			}
			src, dst := load(t, input), load(t, output)
			if a == "aac" {
				payload := func(b []byte) []byte {
					n := bytes.Index(b, []byte("mdat"))
					return b[n+4 : n-4+int(be.Uint32(b[n-4:]))]
				}
				if to == media.M4A {
					if len(payload(dst)) >= len(payload(src)) || bytes.Contains(dst, []byte("avc1")) {
						t.Fatal("video retained")
					}
				} else if !bytes.Equal(payload(src), payload(dst)) || bytes.Equal(src[32:], dst[32:]) {
					t.Fatal("expected unchanged samples in a rebuilt container")
				}
			} else {
				if bytes.Contains(dst, integer(0x1254c367)) || !bytes.Contains(dst, []byte("File2x")) {
					t.Fatal("stale metadata")
				}
				if !bytes.Equal(blocks(t, src), blocks(t, dst)) {
					t.Fatal("encoded packets changed")
				}
			}
		})
	}
}

func TestQuickTimeCameraMOV(t *testing.T) {
	// Add a timed metadata sample at the end of the fixture's mdat. Existing
	// audio and video offsets stay valid because moov is the last box.
	src := load(t, fixture(media.MOV))
	mdat := bytes.Index(src, []byte("mdat")) - 4
	moov := bytes.Index(src, []byte("moov")) - 4
	payload := []byte("camera metadata")
	words := func(values ...uint32) []byte {
		var b []byte
		for _, v := range values {
			b = be.AppendUint32(b, v)
		}
		return b
	}
	tkhd := make([]byte, 84)
	copy(tkhd[12:], words(3, 0, 600))
	mdhd := make([]byte, 24)
	copy(mdhd[12:], words(1000, 600))
	hdlr := make([]byte, 24)
	copy(hdlr[4:], "mhlrmeta")
	stbl := atom("stbl",
		atom("stsd", words(0, 1), atom("mebx", words(0, 1))),
		atom("stts", words(0, 1, 1, 600)), atom("stsc", words(0, 1, 1, 1, 1)),
		atom("stsz", words(0, uint32(len(payload)), 1)), atom("stco", words(0, 1, uint32(moov))))
	minf := atom("minf", atom("dinf", atom("dref", localReference("alis"))), stbl)
	meta := atom("trak", atom("tkhd", tkhd), atom("tref", atom("cdsc", words(1))),
		atom("mdia", atom("mdhd", mdhd), atom("hdlr", hdlr), minf))
	b := bytes.Join([][]byte{src[:mdat], atom("mdat", src[mdat+8:moov], payload),
		atom("moov", src[moov+8:], meta)}, nil)
	b = bytes.ReplaceAll(b, localReference("url "), localReference("alis"))
	// Replace the fixture's 16-byte pixel aspect ratio box with a 12-byte
	// extension and QuickTime's four-byte terminator.
	i := bytes.Index(b, []byte("pasp")) - 4
	copy(b[i:], append(atom("free", words(0)), words(0)...))

	dir := t.TempDir()
	in, out := filepath.Join(dir, "camera.mov"), filepath.Join(dir, "out.mp4")
	if err := os.WriteFile(in, b, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := Probe(t.Context(), fixture(media.MOV), media.MOV)
	if err != nil {
		t.Fatal(err)
	}
	camera := want
	camera.TimedMetadataTracks = 1
	if got, err := Probe(t.Context(), in, media.MOV); err != nil || !reflect.DeepEqual(got, camera) {
		t.Fatalf("camera probe: %+v, %v", got, err)
	}
	if err := Convert(t.Context(), in, out, media.MOV, media.MP4, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := Probe(t.Context(), out, media.MP4); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("MP4 probe: %+v, %v", got, err)
	}
	dst := load(t, out)
	if !bytes.Contains(dst, atom("mdat", src[mdat+8:moov])) || bytes.Contains(dst, []byte("mebx")) || bytes.Contains(dst, payload) {
		t.Fatal("expected only the original audio and video samples")
	}
	for name, pos := range map[string]int{
		"external video alias":    bytes.Index(b, []byte("alis")) + 7,
		"external metadata alias": bytes.LastIndex(b, []byte("alis")) + 7,
		"bad terminator":          i + 15,
		"bad metadata offset":     bytes.LastIndex(b, []byte("stco")) + 12,
		"unknown metadata codec":  bytes.LastIndex(b, []byte("mebx")),
	} {
		t.Run(name, func(t *testing.T) {
			bad := bytes.Clone(b)
			bad[pos] ^= 1
			if err := os.WriteFile(in, bad, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Probe(t.Context(), in, media.MOV); err == nil {
				t.Fatal("accepted invalid camera file")
			}
		})
	}
}

func blocks(t *testing.T, b []byte) []byte {
	t.Helper()
	var out []byte
	err := elements(b, func(id uint64, p []byte) error {
		if id != segmentID {
			return nil
		}
		return elements(p, func(id uint64, p []byte) error {
			if id != clusterID {
				return nil
			}
			return elements(p, func(id uint64, p []byte) error {
				if id == 0xa3 || id == 0xa0 {
					out = put(out, id, p)
				}
				return nil
			})
		})
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("blocks: %v", err)
	}
	return out
}

func TestReject(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to media.Format
		tag      string
		offset   int
		replace  []byte
	}{
		{"external reference", media.MP4, media.MOV, "url ", 7, []byte{0}},
		{"fake codec", media.MP4, media.MOV, "stsd", 16, []byte("encv")},
		{"bad SPS", media.MOV, media.MP4, "avcC", 10, []byte{0xff, 0xff}},
		{"bad offset", media.MP4, media.MOV, "stco", 12, []byte{0, 0, 0, 0}},
		{"bad sample count", media.MOV, media.MP4, "stsz", 12, []byte{255, 255, 255, 255}},
		{"huge box", media.MP4, media.MOV, "moov", -4, []byte{255, 255, 255, 255}},
		{"wrong doc type", media.WebM, media.MKV, "webm", 0, []byte("fake")},
		{"wrong codec", media.MKV, media.WebM, "V_VP9", 0, []byte("V_AVC")},
		{"bad track", media.WebM, media.MKV, "OpusHead", 9, []byte{0}},
		{"empty width", media.MKV, media.WebM, "\xb0\x81\x30", 2, []byte{0}},
		{"invalid time", media.MKV, media.WebM, "\x44\x89\x88", 3, []byte{0x7f, 0xf8}},
		{"invalid block", media.MKV, media.WebM, "\xa3\x87\x82", 2, []byte{0x83}},
		{"laced block", media.WebM, media.MKV, "\xa3\x87\x82", 5, []byte{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := load(t, fixture(tc.from))
			i := bytes.Index(b, []byte(tc.tag))
			if i < 0 {
				t.Fatal("missing test marker")
			}
			copy(b[i+tc.offset:], tc.replace)
			dir := t.TempDir()
			in, out := filepath.Join(dir, "input"), filepath.Join(dir, "out")
			if err := os.WriteFile(in, b, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Probe(t.Context(), in, tc.from); err == nil {
				t.Error("accepted invalid file")
			}
			if err := Convert(t.Context(), in, out, tc.from, tc.to, nil); err == nil {
				t.Error("converted invalid file")
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Error("partial output left behind")
			}
		})
	}
}

func TestTruncation(t *testing.T) {
	for _, f := range []media.Format{media.MP4, media.MOV, media.WebM, media.MKV} {
		b := load(t, fixture(f))
		path := filepath.Join(t.TempDir(), "truncated")
		for _, n := range []int{0, 17, len(b) / 2, len(b) - 1} {
			if err := os.WriteFile(path, b[:n], 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Probe(t.Context(), path, f); err == nil {
				t.Errorf("accepted %s truncated to %d bytes", f, n)
			}
		}
	}
}

func TestCancelAndNoOverwrite(t *testing.T) {
	for _, pair := range [][2]media.Format{{media.MP4, media.MOV}, {media.MKV, media.WebM}} {
		in, out := fixture(pair[0]), filepath.Join(t.TempDir(), "out")
		ctx, cancel := context.WithCancel(t.Context())
		err := Convert(ctx, in, out, pair[0], pair[1], func(float64) { cancel() })
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("partial output")
		}
		if err := os.WriteFile(out, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Convert(t.Context(), in, out, pair[0], pair[1], nil); !errors.Is(err, os.ErrExist) || string(load(t, out)) != "existing" {
			t.Fatal("overwrote existing output")
		}
	}
}
