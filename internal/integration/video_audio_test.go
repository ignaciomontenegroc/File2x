package integration

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestLiveFFmpegVideoAudioExtraction(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.FFmpeg)
	requireLiveEngine(t, info)
	if !info.SupportsWrite(media.MP3) || !info.SupportsWrite(media.WAV) {
		liveUnavailable(t, "FFmpeg MP3 or WAV encoder unavailable")
	}
	wantCodec := map[media.Format]string{media.MP3: "mp3", media.WAV: "pcm_s16le"}
	adapter := registry.Adapter(info)
	for _, source := range []media.Format{media.MOV, media.MP4} {
		t.Run(string(source), func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "clip with spaces ü."+string(source))
			generate := exec.CommandContext(ctx, info.Path, "-nostdin", "-hide_banner", "-loglevel", "error",
				"-f", "lavfi", "-i", "color=c=blue:s=64x64:d=0.5",
				"-f", "lavfi", "-i", "sine=frequency=440:duration=0.5",
				"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", input)
			if data, err := generate.CombinedOutput(); err != nil {
				liveUnavailable(t, "FFmpeg fixture unavailable: %v: %s", err, data)
			}
			original, err := os.ReadFile(input)
			if err != nil {
				t.Fatal(err)
			}
			for _, target := range []media.Format{media.MP3, media.WAV} {
				for _, mode := range []engine.Mode{engine.ModeAuto, engine.ModeTranscode} {
					output := filepath.Join(dir, string(mode)+"."+string(target))
					plan, err := service.Plan(ctx, input, output, target, convertx.Options{Mode: mode})
					if err != nil {
						t.Fatal(err)
					}
					if plan.Source != source || plan.Method != engine.MethodTranscode {
						t.Fatalf("unexpected extraction plan: source=%s method=%s", plan.Source, plan.Method)
					}
					result, err := service.Execute(ctx, plan, false)
					if err != nil || result.Bytes <= 0 {
						t.Fatalf("extraction failed: %+v err=%v", result, err)
					}
					probe, err := adapter.Probe(ctx, output, target, engine.ProbeOptions{})
					if err != nil {
						t.Fatal(err)
					}
					if len(probe.Streams) != 1 || probe.Streams[0].Type != "audio" || probe.Streams[0].Codec != wantCodec[target] || math.Abs(probe.Duration-plan.Probe.Duration) > 0.2 {
						t.Fatalf("unexpected extracted %s: %+v", target, probe)
					}
					decode := exec.CommandContext(ctx, info.Path, "-nostdin", "-v", "error", "-i", output, "-f", "null", "-")
					if data, err := decode.CombinedOutput(); err != nil {
						t.Fatalf("%s is not decodable: %v: %s", target, err, data)
					}
				}
				if _, err := service.Plan(ctx, input, filepath.Join(dir, "copy."+string(target)), target, convertx.Options{Mode: engine.ModeCopy}); apperr.KindOf(err) != apperr.KindUnsupported {
					t.Fatalf("copy extraction to %s should be unsupported, got %v", target, err)
				}
			}
			if source == media.MOV {
				for _, mode := range []engine.Mode{engine.ModeAuto, engine.ModeCopy, engine.ModeTranscode} {
					output := filepath.Join(dir, string(mode)+".mp4")
					plan, err := service.Plan(ctx, input, output, media.MP4, convertx.Options{Mode: mode})
					if err != nil {
						t.Fatal(err)
					}
					wantMethod := engine.MethodCopy
					if mode == engine.ModeTranscode {
						wantMethod = engine.MethodTranscode
					}
					if plan.Method != wantMethod {
						t.Fatalf("MOV to MP4 mode %s chose %s, want %s", mode, plan.Method, wantMethod)
					}
					if _, err := service.Execute(ctx, plan, false); err != nil {
						t.Fatal(err)
					}
					probe, err := adapter.Probe(ctx, output, media.MP4, engine.ProbeOptions{})
					if err != nil || len(probe.Streams) != 2 || probe.Streams[0].Codec != "h264" || probe.Streams[1].Codec != "aac" || math.Abs(probe.Duration-plan.Probe.Duration) > 0.2 {
						t.Fatalf("unexpected MP4: %+v err=%v", probe, err)
					}
				}
			}
			current, err := os.ReadFile(input)
			if err != nil || !bytes.Equal(original, current) {
				t.Fatalf("source changed: %v", err)
			}

			silent := filepath.Join(dir, "silent."+string(source))
			generate = exec.CommandContext(ctx, info.Path, "-nostdin", "-v", "error", "-i", input, "-an", "-c:v", "copy", "-y", silent)
			if data, err := generate.CombinedOutput(); err != nil {
				t.Fatalf("silent fixture failed: %v: %s", err, data)
			}
			for _, target := range []media.Format{media.MP3, media.WAV} {
				output := filepath.Join(dir, "silent."+string(target))
				if _, err := service.Plan(ctx, silent, output, target, convertx.Options{}); apperr.KindOf(err) != apperr.KindInvalidInput || !strings.Contains(err.Error(), "no audio stream") {
					t.Fatalf("silent video to %s should be rejected during planning, got %v", target, err)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("silent video unexpectedly published %s output: %v", target, err)
				}
			}
		})
	}
}
