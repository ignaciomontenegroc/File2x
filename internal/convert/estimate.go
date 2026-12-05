package convert

import (
	"math"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

const (
	megabyte  = 1024 * 1024
	megapixel = 1_000_000
)

// EstimateDuration predicts end-to-end execution time after planning has
// already completed. The model intentionally uses broad, conservative
// throughput bands because external engine speed depends on codecs, document
// complexity, storage, and CPU load.
func EstimateDuration(plan Plan) time.Duration {
	seconds := estimateSeconds(plan)
	if math.IsNaN(seconds) || seconds < 0.25 {
		seconds = 0.25
	}
	seconds = math.Min(seconds, (30 * 24 * time.Hour).Seconds())
	return time.Duration(math.Ceil(seconds*10)) * 100 * time.Millisecond
}

// EstimateWindow describes the expected runtime variation around an estimate.
// It keeps the CLI honest about load and external-engine variability instead
// of presenting the central estimate as an exact deadline.
func EstimateWindow(estimate time.Duration) (time.Duration, time.Duration) {
	lower := max(estimate/2, 250*time.Millisecond)
	upper := max(estimate*3/2, estimate+time.Second)
	return lower, upper
}

func estimateSeconds(plan Plan) float64 {
	probe := plan.Probe
	steps := max(len(plan.Route.Steps), 1)
	startup := 0.20 + 0.15*float64(steps)
	validation := 0.15
	if len(plan.Route.Validators) > 0 {
		validation += 0.25 * float64(len(plan.Route.Validators))
	}

	if plan.Method == engine.MethodCopy {
		return startup + validation + float64(probe.Size)/(220*megabyte)
	}

	speedFactor := map[engine.Speed]float64{
		engine.SpeedFast:     1.65,
		engine.SpeedBalanced: 1,
		engine.SpeedQuality:  0.62,
	}[plan.Speed]
	if speedFactor == 0 {
		speedFactor = 1
	}

	kind := plan.Kind
	if plan.Target.Kind() == media.KindAudio {
		kind = media.KindAudio
	}
	switch kind {
	case media.KindAudio:
		if probe.Duration > 0 {
			return startup + validation + probe.Duration/(24*speedFactor)
		}
		return startup + validation + float64(probe.Size)/(18*megabyte*speedFactor)

	case media.KindVideo:
		if probe.Duration > 0 {
			pixels := videoPixels(probe)
			resolutionFactor := math.Max(0.35, pixels/(1920*1080))
			codecCost := videoCodecCost(plan)
			return startup + validation + probe.Duration*resolutionFactor*codecCost/speedFactor
		}
		return startup + validation + float64(probe.Size)/(8*megabyte*speedFactor)

	case media.KindRaster:
		items := max(probe.Items, 1)
		if plan.Selection > 0 {
			items = 1
		}
		pixels := float64(max(probe.Width, 1)) * float64(max(probe.Height, 1)) * float64(items)
		workloadEstimate := startup + validation + pixels/(1.8*megapixel*speedFactor)
		liveLoadEstimate := plan.Timings.InputProbeMS / 1000 * 8
		return math.Max(workloadEstimate, liveLoadEstimate)

	case media.KindDocument:
		return startup + validation + estimateDocumentSeconds(plan, speedFactor)

	default:
		return startup + validation + float64(probe.Size)/(16*megabyte*speedFactor)
	}
}

func videoCodecCost(plan Plan) float64 {
	codec := plan.Engine.Codecs[plan.Target]
	switch codec {
	case "libvpx-vp9":
		return 37.5
	case "libvpx":
		return 12
	case "libx264":
		return 0.75
	case "mpeg4":
		return 0.45
	case "mpeg2video":
		return 0.35
	default:
		return 0.75
	}
}

func estimateDocumentSeconds(plan Plan, speedFactor float64) float64 {
	probe := plan.Probe
	switch plan.Source {
	case media.PDF:
		pages := max(probe.Pages, probe.Items, 1)
		if plan.Selection > 0 {
			pages = 1
		}
		density := max(plan.Density, 144)
		densityFactor := math.Pow(float64(density)/144, 2)
		return float64(pages)*0.42*densityFactor/speedFactor + float64(probe.Size)/(35*megabyte)
	case media.DOC, media.DOCX, media.XLS, media.XLSX, media.PPT, media.PPTX:
		return 120 + float64(probe.Size)/(8*megabyte*speedFactor)
	case media.EPUB:
		return 15 + float64(probe.Size)/(5*megabyte*speedFactor)
	default:
		return 0.8 + float64(probe.Size)/(12*megabyte*speedFactor)
	}
}

func videoPixels(probe engine.ProbeInfo) float64 {
	width, height := probe.Width, probe.Height
	for _, stream := range probe.Streams {
		if stream.Type == "video" && stream.Width > 0 && stream.Height > 0 {
			width, height = stream.Width, stream.Height
			break
		}
	}
	if width <= 0 || height <= 0 {
		return 1920 * 1080
	}
	return float64(width) * float64(height)
}

// EstimateBatchDuration models the same fixed worker pool used by the CLI.
func EstimateBatchDuration(plans []Plan, jobs int) time.Duration {
	if len(plans) == 0 {
		return 0
	}
	jobs = min(max(jobs, 1), len(plans))
	lanes := make([]time.Duration, jobs)
	for _, plan := range plans {
		lane := 0
		for index := 1; index < len(lanes); index++ {
			if lanes[index] < lanes[lane] {
				lane = index
			}
		}
		lanes[lane] += EstimateDuration(plan)
	}
	longest := lanes[0]
	for _, duration := range lanes[1:] {
		longest = max(longest, duration)
	}
	return longest
}
