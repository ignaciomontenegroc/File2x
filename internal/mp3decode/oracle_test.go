package mp3decode

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Optional interoperability check. FFmpeg creates encoded fixtures and
// provides the independent signed-16 reference. Production has no subprocesses.
func TestFFmpegOracle(t *testing.T) {
	if os.Getenv("FILE2X_TEST_FFMPEG") != "1" {
		t.Skip("set FILE2X_TEST_FFMPEG=1 for interoperability test")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, ffmpeg, append([]string{"-nostdin", "-loglevel", "error"}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("FFmpeg %v: %v %s", args, err, stderr.Bytes())
		}
		return out
	}
	encoders := run(t, "-encoders")
	for _, tc := range []struct {
		name, codec    string
		rate, channels int
		options        []string
	}{
		{"mono", "libmp3lame", 44100, 1, []string{"-b:a", "96k"}},
		{"stereo", "libmp3lame", 48000, 2, []string{"-b:a", "192k", "-joint_stereo", "0"}},
		{"joint-vbr", "libmp3lame", 44100, 2, []string{"-q:a", "3"}},
		{"headerless", "libmp3lame", 32000, 2, []string{"-b:a", "128k", "-write_xing", "0", "-id3v2_version", "0"}},
		{"shine", "libshine", 44100, 2, []string{"-b:a", "128k"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Contains(encoders, []byte(tc.codec)) {
				t.Skipf("%s unavailable", tc.codec)
			}
			dir := t.TempDir()
			mp3, wav := filepath.Join(dir, "audio.mp3"), filepath.Join(dir, "audio.wav")
			// Partly correlated stereo, swept pitches and brief transients.
			source := "0.22*sin(2*PI*(431+760*t)*t)+0.3*lt(mod(t\\,0.13)\\,0.002)"
			if tc.channels == 2 {
				source += "|0.21*sin(2*PI*(431+760*t)*t)+0.09*sin(2*PI*2317*t)"
			}
			args := []string{"-f", "lavfi", "-i", fmt.Sprintf("aevalsrc=%s:s=%d:d=0.73", source, tc.rate), "-c:a", tc.codec}
			run(t, append(append(args, tc.options...), mp3)...)
			reference := run(t, "-i", mp3, "-f", "s16le", "-")
			info, err := Probe(ctx, mp3)
			if err != nil {
				t.Fatal(err)
			}
			if info.Rate != tc.rate || info.Channels != tc.channels || info.Samples != int64(len(reference)/(2*tc.channels)) {
				t.Fatalf("probe %+v, reference %d bytes", info, len(reference))
			}
			if err := DecodeWAV(ctx, mp3, wav); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(wav)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) != 44+len(reference) {
				t.Fatalf("WAV has %d bytes, reference PCM %d", len(data), len(reference))
			}
			var peak, signal, noise float64
			different := 0
			for i := 0; i < len(reference); i += 2 {
				want := float64(int16(binary.LittleEndian.Uint16(reference[i:])))
				got := float64(int16(binary.LittleEndian.Uint16(data[44+i:])))
				diff := math.Abs(got - want)
				if diff != 0 {
					different++
				}
				peak = max(peak, diff)
				signal += want * want
				noise += diff * diff
			}
			t.Logf("%+v, peak %.0f, %d differing values, SNR %.2f dB", info, peak, different, 10*math.Log10(signal/noise))
			if signal == 0 || peak > 2 || noise > signal/1e8 {
				t.Error("decoded PCM does not match FFmpeg")
			}
		})
	}
}
