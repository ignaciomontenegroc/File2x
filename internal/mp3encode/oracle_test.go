package mp3encode

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"testing"
)

// Opt-in decoder interoperability test. The encoder itself uses no tools.
func TestFFmpegInterop(t *testing.T) {
	ff := os.Getenv("FILE2X_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set FILE2X_TEST_FFMPEG to 1 or the FFmpeg executable")
	}
	if ff == "1" {
		ff = "ffmpeg"
	}
	for _, tc := range []struct {
		name              string
		in, out, channels int
		signal            func(float64, int) float64
		minSNR            float64
	}{
		{"stereo", 44100, 44100, 2, func(t float64, ch int) float64 {
			if ch == 0 {
				return .65 * math.Sin(2*math.Pi*440*t)
			}
			return .46*math.Cos(2*math.Pi*1514*t) + .3*math.Sin(2*math.Pi*12010*t)
		}, 45},
		{"sweep", 44100, 44100, 1, func(t float64, _ int) float64 {
			return .7 * math.Sin(2*math.Pi*(200*t+7900*t*t))
		}, 42},
		{"harmonics", 48000, 48000, 1, func(t float64, _ int) float64 {
			var x float64
			for j := 1.; j <= 56; j++ {
				x += .3 / math.Pow(j, .85) * math.Sin(2*math.Pi*185*j*t+.07*j)
			}
			return x
		}, 34},
		{"upsample", 16000, 32000, 1, func(t float64, _ int) float64 { return .6 * math.Sin(2*math.Pi*820*t) }, 48},
		{"downsample", 96000, 48000, 1, func(t float64, _ int) float64 { return .6 * math.Sin(2*math.Pi*820*t) }, 48},
		{"silence", 32000, 32000, 1, func(float64, int) float64 { return 0 }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wave := fixture(tc.in, tc.channels, 16, tc.in, func(i, ch int) float64 {
				return tc.signal(float64(i)/float64(tc.in), ch)
			})
			path := encodeFixture(t, wave)
			cmd := exec.CommandContext(t.Context(), ff, "-nostdin", "-v", "error", "-xerror", "-i", path, "-f", "f32le", "-")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			b, err := cmd.Output()
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("FFmpeg decode: %v %s", err, stderr.Bytes())
			}
			if len(b) != 4*tc.out*tc.channels {
				t.Fatalf("decoded %d bytes, expected %d", len(b), 4*tc.out*tc.channels)
			}
			for ch := range tc.channels {
				var power, noise float64
				for i := range tc.out {
					off := 4 * (i*tc.channels + ch)
					got := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[off:])))
					want := tc.signal(float64(i)/float64(tc.out), ch)
					power += want * want
					noise += (got - want) * (got - want)
				}
				if power == 0 {
					if noise != 0 {
						t.Fatalf("nonzero energy %g during silence", noise)
					}
					continue
				}
				// Compare unaligned samples directly, without fitting gain.
				snr := 10 * math.Log10(power/noise)
				t.Logf("channel %d, %.2f dB SNR", ch, snr)
				if math.IsNaN(snr) || snr < tc.minSNR {
					t.Fatalf("SNR below %.1f dB", tc.minSNR)
				}
			}
		})
	}
}
