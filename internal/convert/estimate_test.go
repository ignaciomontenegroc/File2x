package convert

import (
	"testing"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestEstimateDurationUsesRouteWorkload(t *testing.T) {
	tests := []struct {
		name string
		plan Plan
		min  time.Duration
		max  time.Duration
	}{
		{
			name: "small raster",
			plan: estimatePlan(media.PNG, media.WebP, media.KindRaster, engine.ProbeInfo{Width: 2000, Height: 1500, Items: 1}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  2 * time.Second,
			max:  3 * time.Second,
		},
		{
			name: "one minute audio",
			plan: estimatePlan(media.WAV, media.MP3, media.KindAudio, engine.ProbeInfo{Duration: 60}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  2 * time.Second,
			max:  4 * time.Second,
		},
		{
			name: "one minute video audio extraction",
			plan: estimatePlan(media.MOV, media.MP3, media.KindVideo, engine.ProbeInfo{Duration: 60, Width: 3840, Height: 2160}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  2 * time.Second,
			max:  4 * time.Second,
		},
		{
			name: "one minute 1080p video",
			plan: estimatePlan(media.MP4, media.WebM, media.KindVideo, engine.ProbeInfo{Duration: 60, Streams: []engine.Stream{{Type: "video", Width: 1920, Height: 1080}}}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  40 * time.Second,
			max:  50 * time.Second,
		},
		{
			name: "video stream copy",
			plan: estimatePlan(media.MP4, media.MKV, media.KindVideo, engine.ProbeInfo{Size: 220 * megabyte, Duration: 600}, engine.MethodCopy, engine.SpeedBalanced),
			min:  time.Second,
			max:  2 * time.Second,
		},
		{
			name: "ten page high density PDF",
			plan: func() Plan {
				plan := estimatePlan(media.PDF, media.PNG, media.KindDocument, engine.ProbeInfo{Pages: 10, Items: 10}, engine.MethodTranscode, engine.SpeedBalanced)
				plan.Density = 288
				return plan
			}(),
			min: 16 * time.Second,
			max: 19 * time.Second,
		},
		{
			name: "Office cold start",
			plan: estimatePlan(media.DOCX, media.PDF, media.KindDocument, engine.ProbeInfo{Size: megabyte}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  2 * time.Minute,
			max:  125 * time.Second,
		},
		{
			name: "EPUB renderer startup",
			plan: estimatePlan(media.EPUB, media.PDF, media.KindDocument, engine.ProbeInfo{Size: megabyte}, engine.MethodTranscode, engine.SpeedBalanced),
			min:  15 * time.Second,
			max:  17 * time.Second,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := EstimateDuration(test.plan)
			if got < test.min || got > test.max {
				t.Fatalf("estimate %s outside realistic band [%s, %s]", got, test.min, test.max)
			}
		})
	}
}

func TestEstimateDurationAccountsForSelectedVideoCodec(t *testing.T) {
	h264 := estimatePlan(media.MP4, media.MOV, media.KindVideo, engine.ProbeInfo{Duration: 8, Width: 1280, Height: 720}, engine.MethodTranscode, engine.SpeedBalanced)
	h264.Engine.Codecs = map[media.Format]string{media.MOV: "libx264"}
	vp9 := estimatePlan(media.MP4, media.WebM, media.KindVideo, h264.Probe, engine.MethodTranscode, engine.SpeedBalanced)
	vp9.Engine.Codecs = map[media.Format]string{media.WebM: "libvpx-vp9"}

	if EstimateDuration(vp9) < 2*time.Minute {
		t.Fatalf("VP9 estimate %s does not reflect measured encoder cost", EstimateDuration(vp9))
	}
	if EstimateDuration(h264) >= 10*time.Second {
		t.Fatalf("H.264 estimate %s is unexpectedly slow", EstimateDuration(h264))
	}
}

func TestEstimateDurationReflectsSpeedAndSelection(t *testing.T) {
	fast := estimatePlan(media.PNG, media.WebP, media.KindRaster, engine.ProbeInfo{Width: 6000, Height: 4000, Items: 4}, engine.MethodTranscode, engine.SpeedFast)
	quality := fast
	quality.Speed = engine.SpeedQuality
	selected := quality
	selected.Selection = 2

	if EstimateDuration(fast) >= EstimateDuration(quality) {
		t.Fatal("fast profile should estimate less time than quality")
	}
	if EstimateDuration(selected) >= EstimateDuration(quality) {
		t.Fatal("one selected item should estimate less time than all items")
	}
}

func TestEstimateDurationUsesRasterProbeAsLiveLoadSignal(t *testing.T) {
	plan := estimatePlan(media.PNG, media.WebP, media.KindRaster, engine.ProbeInfo{Width: 4096, Height: 3072, Items: 1}, engine.MethodTranscode, engine.SpeedBalanced)
	baseline := EstimateDuration(plan)
	plan.Timings.InputProbeMS = 2000
	loaded := EstimateDuration(plan)
	if loaded != 16*time.Second || loaded <= baseline {
		t.Fatalf("loaded estimate = %s, baseline = %s; want 16s and a live-load increase", loaded, baseline)
	}
}

func TestEstimateBatchDurationModelsParallelWorkers(t *testing.T) {
	plan := estimatePlan(media.WAV, media.MP3, media.KindAudio, engine.ProbeInfo{Duration: 60}, engine.MethodTranscode, engine.SpeedBalanced)
	one := EstimateDuration(plan)
	plans := []Plan{plan, plan, plan}
	if got := EstimateBatchDuration(plans, 1); got != 3*one {
		t.Fatalf("serial estimate = %s, want %s", got, 3*one)
	}
	if got := EstimateBatchDuration(plans, 2); got != 2*one {
		t.Fatalf("two-worker estimate = %s, want %s", got, 2*one)
	}
}

func TestEstimateWindowRepresentsRuntimeVariation(t *testing.T) {
	lower, upper := EstimateWindow(10 * time.Second)
	if lower != 5*time.Second || upper != 15*time.Second {
		t.Fatalf("window = %s to %s, want 5s to 15s", lower, upper)
	}
	lower, upper = EstimateWindow(500 * time.Millisecond)
	if lower != 250*time.Millisecond || upper != 1500*time.Millisecond {
		t.Fatalf("short window = %s to %s, want 250ms to 1.5s", lower, upper)
	}
}

func estimatePlan(source, target media.Format, kind media.Kind, probe engine.ProbeInfo, method engine.Method, speed engine.Speed) Plan {
	return Plan{
		Source: source, Target: target, Kind: kind, Probe: probe, Method: method, Speed: speed,
		Route: engine.Route{From: source, To: target, Steps: []engine.RouteStep{{Engine: "test", From: source, To: target}}},
	}
}
