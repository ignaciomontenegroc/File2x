package cli

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
)

const progressWidth = 30

func writeConversionStart(writer io.Writer, now time.Time, plans []convertx.Plan, jobs int) {
	estimate := convertx.EstimateBatchDuration(plans, jobs)
	lower, upper := convertx.EstimateWindow(estimate)
	label := "conversion"
	if len(plans) != 1 {
		label = "conversions"
	}
	duration := formatEstimatedDuration(estimate)
	if estimate >= time.Second {
		duration = "about " + duration
	}
	_, _ = fmt.Fprintf(writer, "Starting %d %s. Estimated completion: %s to %s (typically %s).\n", len(plans), label, completionTime(now, lower), completionTime(now, upper), duration)
}

func completionTime(now time.Time, duration time.Duration) string {
	duration = time.Duration(math.Ceil(duration.Seconds())) * time.Second
	return now.Add(duration).Format("15:04:05")
}

func formatEstimatedDuration(duration time.Duration) string {
	if duration < time.Second {
		return "under 1 second"
	}
	if duration < time.Minute {
		seconds := int(math.Ceil(duration.Seconds()))
		return fmt.Sprintf("%d %s", seconds, plural(seconds, "second", "seconds"))
	}
	minutes := int(math.Ceil(duration.Minutes()))
	if minutes < 60 {
		return fmt.Sprintf("%d %s", minutes, plural(minutes, "minute", "minutes"))
	}
	hours := int(math.Ceil(float64(minutes) / 60))
	return fmt.Sprintf("%d %s", hours, plural(hours, "hour", "hours"))
}

func plural(value int, singular, plural string) string {
	if value == 1 {
		return singular
	}
	return plural
}

type progressBar struct {
	mu        sync.Mutex
	writer    io.Writer
	total     int
	enabled   bool
	written   bool
	lastWidth int
	fractions []float64
}

func newProgressBar(writer io.Writer, total int, requested bool) *progressBar {
	return &progressBar{writer: writer, total: total, enabled: requested && isTerminal(writer), fractions: make([]float64, total)}
}

func (p *progressBar) Update(index int, name string, update convertx.Progress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled || p.total <= 0 {
		return
	}
	if index < 0 || index >= p.total {
		return
	}
	if len(p.fractions) != p.total {
		p.fractions = make([]float64, p.total)
	}
	fraction := clampProgress(update.Fraction)
	if fraction > p.fractions[index] {
		p.fractions[index] = fraction
	}
	overall := 0.0
	for _, current := range p.fractions {
		overall += current
	}
	overall /= float64(p.total)
	percent := int(math.Round(overall * 100))
	filled := int(math.Round(overall * progressWidth))
	if filled > progressWidth {
		filled = progressWidth
	}
	bar := strings.Repeat("#", filled) + strings.Repeat("-", progressWidth-filled)
	line := fmt.Sprintf("[%s] %3d%% (%d/%d) %-10s %s", bar, percent, index+1, p.total, update.Stage, name)
	padding := ""
	if len(line) < p.lastWidth {
		padding = strings.Repeat(" ", p.lastWidth-len(line))
	}
	_, _ = fmt.Fprintf(p.writer, "\r%s%s", line, padding)
	p.written = true
	p.lastWidth = len(line)
}

func (p *progressBar) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.enabled && p.written {
		_, _ = fmt.Fprintln(p.writer)
		p.written = false
		p.lastWidth = 0
	}
}

func isTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func clampProgress(fraction float64) float64 {
	if fraction < 0 {
		return 0
	}
	if fraction > 1 {
		return 1
	}
	return fraction
}
