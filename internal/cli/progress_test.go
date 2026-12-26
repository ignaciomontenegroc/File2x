package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestProgressBarAggregatesBatchProgress(t *testing.T) {
	var output bytes.Buffer
	bar := &progressBar{writer: &output, total: 2, enabled: true}
	bar.Update(0, "a.mp4", convertx.Progress{Fraction: 1, Stage: "Done"})
	bar.Update(1, "b.mp4", convertx.Progress{Fraction: 0.5, Stage: "Converting"})
	bar.Close()
	if !strings.Contains(output.String(), " 75% (2/2) Converting b.mp4") {
		t.Fatalf("unexpected progress bar: %q", output.String())
	}
}

func TestWriteConversionStartMentionsEstimatedCompletion(t *testing.T) {
	var output bytes.Buffer
	plans := []convertx.Plan{{
		Kind: media.KindAudio, Source: media.WAV, Target: media.MP3, Method: engine.MethodTranscode, Speed: engine.SpeedBalanced,
		Probe: engine.ProbeInfo{Duration: 60}, Route: engine.Route{Steps: []engine.RouteStep{{Engine: engine.FFmpeg}}},
	}}
	writeConversionStart(&output, time.Date(2026, 7, 26, 15, 4, 0, 0, time.Local), plans, 1)
	if got := output.String(); !strings.Contains(got, "Starting 1 conversion. Estimated completion: 15:04:02 to 15:04:05 (typically about 3 seconds).") {
		t.Fatalf("unexpected start message: %q", got)
	}
}

func TestWriteConversionStartForShortCopy(t *testing.T) {
	var output bytes.Buffer
	plans := []convertx.Plan{{Source: media.MOV, Target: media.MP4, Method: engine.MethodCopy, Probe: engine.ProbeInfo{Size: 28_279_500}}}
	writeConversionStart(&output, time.Time{}, plans, 1)
	if got := output.String(); !strings.Contains(got, "(typically under 1 second)") {
		t.Fatalf("unexpected start message: %q", got)
	}
}

func TestFormatEstimatedDurationRoundsForPeople(t *testing.T) {
	tests := map[time.Duration]string{
		400 * time.Millisecond:  "under 1 second",
		1200 * time.Millisecond: "2 seconds",
		61 * time.Second:        "2 minutes",
		61 * time.Minute:        "2 hours",
	}
	for duration, want := range tests {
		if got := formatEstimatedDuration(duration); got != want {
			t.Errorf("formatEstimatedDuration(%s) = %q, want %q", duration, got, want)
		}
	}
}

func TestProgressBarAggregatesConcurrentFilesWithoutMovingBackward(t *testing.T) {
	var output bytes.Buffer
	bar := &progressBar{writer: &output, total: 2, enabled: true}
	bar.Update(1, "b.mp4", convertx.Progress{Fraction: 0.8, Stage: "Converting"})
	bar.Update(0, "a.mp4", convertx.Progress{Fraction: 0.2, Stage: "Converting"})
	bar.Update(1, "b.mp4", convertx.Progress{Fraction: 0.5, Stage: "Converting"})
	if !strings.Contains(output.String(), " 50% (1/2) Converting a.mp4") || !strings.HasSuffix(output.String(), " 50% (2/2) Converting b.mp4") {
		t.Fatalf("unexpected concurrent progress: %q", output.String())
	}
}

func TestProgressBarClearsLongerPreviousLine(t *testing.T) {
	var output bytes.Buffer
	bar := &progressBar{writer: &output, total: 2, enabled: true}
	bar.Update(0, "a-very-long-file-name.mp4", convertx.Progress{Fraction: 1, Stage: "Converting"})
	firstWidth := bar.lastWidth
	bar.Update(1, "b.mp4", convertx.Progress{Fraction: 1, Stage: "Done"})
	if bar.lastWidth >= firstWidth || !strings.HasSuffix(output.String(), strings.Repeat(" ", firstWidth-bar.lastWidth)) {
		t.Fatalf("shorter update did not clear previous content: %q", output.String())
	}
}
