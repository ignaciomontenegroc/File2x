package convert

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type Registry interface {
	DiscoverEngineForRoute(context.Context, string, engine.Route) engine.EngineInfo
	Adapter(engine.EngineInfo) engine.Adapter
	AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter
}

type Service struct{ registry Registry }

func NewService(registry Registry) *Service { return &Service{registry: registry} }

type Plan struct {
	IconSizes               []int                        `json:"icon_sizes,omitempty"`
	Background              *color.NRGBA                 `json:"background,omitempty"`
	WebPQuality             int                          `json:"webp_quality,omitempty"`
	Input                   string                       `json:"input"`
	Output                  string                       `json:"output"`
	Source                  media.Format                 `json:"source"`
	Target                  media.Format                 `json:"target"`
	Kind                    media.Kind                   `json:"kind"`
	Engine                  engine.EngineInfo            `json:"-"`
	Engines                 map[string]engine.EngineInfo `json:"-"`
	Route                   engine.Route                 `json:"route"`
	EngineName              string                       `json:"engine"`
	Detection               media.Detection              `json:"detection"`
	Probe                   engine.ProbeInfo             `json:"probe"`
	Mode                    engine.Mode                  `json:"requested_mode"`
	Method                  engine.Method                `json:"method"`
	Speed                   engine.Speed                 `json:"speed"`
	Selection               int                          `json:"selection,omitempty"`
	Density                 int                          `json:"density,omitempty"`
	Width                   int                          `json:"width,omitempty"`
	Height                  int                          `json:"height,omitempty"`
	Preserve                bool                         `json:"preserve_all,omitempty"`
	HighAssurance           bool                         `json:"high_assurance,omitempty"`
	AllowExternalHyperlinks bool                         `json:"allow_external_hyperlinks,omitempty"`
	OfficeLinks             media.OfficeLinkPolicy       `json:"office_links"`
	EPUBLinks               *media.OfficeLinkPolicy      `json:"epub_links,omitempty"`
	SVGLinks                media.OfficeLinkPolicy       `json:"svg_links"`
	Limitations             []string                     `json:"limitations,omitempty"`
	Timings                 Timings                      `json:"timings"`
}

type Result struct {
	Input         string        `json:"input"`
	Output        string        `json:"output"`
	Source        media.Format  `json:"source"`
	Target        media.Format  `json:"target"`
	Engine        string        `json:"engine"`
	RequestedMode engine.Mode   `json:"requested_mode"`
	Method        engine.Method `json:"method"`
	Speed         engine.Speed  `json:"speed"`
	Selection     int           `json:"selection,omitempty"`
	PreservedAll  bool          `json:"preserved_all,omitempty"`
	Limitations   []string      `json:"limitations,omitempty"`
	Bytes         int64         `json:"bytes"`
	Timings       Timings       `json:"timings"`
}

type Options struct {
	IconSizes                  []int
	Background                 string
	WebPQuality                int
	Mode                       engine.Mode
	Speed                      engine.Speed
	Selection                  int
	Density                    int
	Width                      int
	Height                     int
	HighAssurance              bool
	AllowExternalHyperlinks    bool
	ExternalHyperlinksExplicit bool
	OfficeLinks                media.OfficeLinkPolicy
	EPUBLinks                  *media.OfficeLinkPolicy
	SVGLinks                   media.OfficeLinkPolicy
}

type Timings struct {
	DetectionMS        float64 `json:"detection_ms"`
	DiscoveryMS        float64 `json:"discovery_ms"`
	InputProbeMS       float64 `json:"input_probe_ms"`
	ConversionMS       float64 `json:"conversion_ms"`
	OutputValidationMS float64 `json:"output_validation_ms"`
	PublishMS          float64 `json:"publish_ms"`
	TotalMS            float64 `json:"total_ms"`
}

type Progress struct {
	Fraction float64
	Stage    string
}

type ProgressFunc func(Progress)

func (s *Service) Plan(ctx context.Context, input, output string, target media.Format, options Options) (Plan, error) {
	started := time.Now()
	if len(options.IconSizes) != 0 {
		if target != media.ICO || options.Width != 0 || options.Height != 0 {
			return Plan{}, apperr.New(apperr.KindInvalidInput, "--icon-sizes requires ICO output without --width or --height")
		}
		var seen [257]bool
		for _, size := range options.IconSizes {
			if len(options.IconSizes) > 16 || size < 1 || size > 256 || seen[size] {
				return Plan{}, apperr.New(apperr.KindInvalidInput, "--icon-sizes accepts up to 16 distinct sizes between 1 and 256")
			}
			seen[size] = true
		}
	}
	if options.WebPQuality < 0 || options.WebPQuality > 100 || options.WebPQuality != 0 && target != media.WebP {
		return Plan{}, apperr.New(apperr.KindInvalidInput, "--webp-quality requires WebP output and a value from 1 to 100")
	}
	if options.Mode == "" {
		options.Mode = engine.ModeAuto
	}
	if options.Speed == "" {
		options.Speed = engine.SpeedBalanced
	}
	absInput, err := filepath.Abs(input)
	if err != nil {
		return Plan{}, apperr.Wrap(apperr.KindInvalidInput, "cannot resolve input path", err)
	}
	stat, err := os.Lstat(absInput)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Plan{}, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("input does not exist: %s", input))
		}
		return Plan{}, apperr.Wrap(apperr.KindInvalidInput, "cannot access input", err)
	}
	if !stat.Mode().IsRegular() {
		return Plan{}, apperr.New(apperr.KindInvalidInput, "input must be a regular file")
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return Plan{}, apperr.Wrap(apperr.KindInvalidInput, "cannot resolve output path", err)
	}
	outputInfo, _ := os.Stat(absOutput)
	if samePath(absInput, absOutput) || (outputInfo != nil && os.SameFile(stat, outputInfo)) {
		return Plan{}, apperr.New(apperr.KindOutputConflict, "input and output paths are identical; conversion must create a separate file")
	}
	detection, err := media.DetectWithOptions(absInput, media.DetectOptions{Office: options.OfficeLinks, SVG: options.SVGLinks, EPUB: media.EPUBPreflightOptions{AllowExternalHyperlinks: options.AllowExternalHyperlinks, Hyperlinks: options.EPUBLinks}})
	if err != nil {
		return Plan{}, apperr.Wrap(apperr.KindInvalidInput, "cannot inspect input signature", err)
	}
	if len(detection.SecurityRisks) > 0 {
		return Plan{}, apperr.New(epubRejectionKind(detection.Rejection), "input rejected by security preflight: "+strings.Join(detection.SecurityRisks, "; "))
	}
	if !detection.SignatureMatch {
		return Plan{}, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unrecognized or corrupt file signature (extension hint: %s)", detection.ExtensionHint))
	}
	allowExternalHyperlinks := options.AllowExternalHyperlinks
	if allowExternalHyperlinks && (detection.Format != media.EPUB || target != media.PDF) {
		if options.ExternalHyperlinksExplicit {
			return Plan{}, apperr.New(apperr.KindInvalidInput, "--allow-external-hyperlinks is valid only for EPUB-to-PDF conversion")
		}
		allowExternalHyperlinks = false
	}
	timings := Timings{DetectionMS: durationMS(time.Since(started))}
	findRoute := engine.FindRoute
	if catalog, ok := s.registry.(interface {
		FindRoute(media.Format, media.Format) (engine.Route, bool)
	}); ok {
		findRoute = catalog.FindRoute
	}
	route, ok := findRoute(detection.Format, target)
	if !ok {
		return Plan{}, apperr.New(apperr.KindUnsupported, fmt.Sprintf("no supported conversion from %s to %s (see file2x formats)", detection.Format, target))
	}
	background, err := engine.ParseBackground(options.Background, detection.Format, target)
	if err != nil {
		return Plan{}, err
	}
	if detection.Format == media.EPUB && options.HighAssurance {
		return Plan{}, apperr.New(apperr.KindContainment, "high-assurance EPUB conversion requires OS-enforced filesystem and network containment, which is unavailable")
	}
	discoveryStarted := time.Now()
	engineInfos := map[string]engine.EngineInfo{}
	for _, engineName := range route.RequiredEngines() {
		engineInfos[engineName] = s.registry.DiscoverEngineForRoute(ctx, engineName, route)
	}
	timings.DiscoveryMS = durationMS(time.Since(discoveryStarted))
	for _, engineName := range route.RequiredEngines() {
		engineInfo := engineInfos[engineName]
		if engineInfo.Available {
			continue
		}
		if ctx.Err() != nil {
			return Plan{}, apperr.Wrap(apperr.KindTimeout, "capability discovery was canceled or timed out", ctx.Err())
		}
		if engineInfo.ErrorKind == engine.FailureTimeout {
			return Plan{}, apperr.New(apperr.KindTimeout, fmt.Sprintf("%s capability probe timed out: %s", engineName, engineInfo.Error))
		}
		if engineName == engine.Calibre {
			switch engineInfo.ErrorKind {
			case engine.FailureMissing:
				return Plan{}, apperr.New(apperr.KindCalibreMissing, engineInfo.Error)
			case engine.FailureOld:
				return Plan{}, apperr.New(apperr.KindCalibreOld, engineInfo.Error)
			case engine.FailureTrust:
				return Plan{}, apperr.New(apperr.KindCalibreUntrusted, engineInfo.Error)
			}
		}
		message := fmt.Sprintf("%s is required", engineName)
		if engineInfo.Error != "" {
			message += ": " + engineInfo.Error
		}
		return Plan{}, apperr.New(apperr.KindMissingCapability, message)
	}
	engineList := make([]engine.EngineInfo, 0, len(engineInfos))
	for _, name := range route.RequiredEngines() {
		engineList = append(engineList, engineInfos[name])
	}
	if available, reason := route.AvailableForProbe(engine.Inventory{Engines: engineList}); !available {
		return Plan{}, apperr.New(apperr.KindUnsupported, fmt.Sprintf("route %s to %s is unavailable: %s", detection.Format, target, reason))
	}
	adapter := s.registry.AdapterForRoute(route, engineInfos)
	probeStarted := time.Now()
	probe, err := adapter.Probe(ctx, absInput, detection.Format, engine.ProbeOptions{
		Target: target, RequireFrames: options.Mode == engine.ModeTranscode || options.Width != 0 || options.Height != 0,
		Width: options.Width, Height: options.Height, Density: options.Density, IconSizes: options.IconSizes,
		AllowExternalHyperlinks: allowExternalHyperlinks, EPUBHyperlinks: options.EPUBLinks,
	})
	timings.InputProbeMS = durationMS(time.Since(probeStarted))
	if err != nil {
		return Plan{}, err
	}
	selection, preserve, err := selectItems(route, probe, options.Selection)
	if err != nil {
		return Plan{}, err
	}
	if preserve && len(options.IconSizes) != 0 {
		return Plan{}, apperr.New(apperr.KindInvalidInput, "--icon-sizes needs a single source image. Choose one with --select")
	}
	primary := engineInfos[route.Steps[0].Engine]
	var method engine.Method
	if primary.Name == engine.Builtin {
		method, err = engine.BuiltinMethod(probe, target, options.Mode, options.Width != 0 || options.Height != 0)
	} else {
		method, err = conversionMethod(options.Mode, probe, target)
	}
	if err != nil {
		return Plan{}, err
	}
	if method == engine.MethodCopy {
		if !primary.SupportsMux(target) {
			return Plan{}, apperr.New(apperr.KindUnsupported, fmt.Sprintf("%s cannot mux %s in this runtime", route.Steps[0].Engine, target))
		}
	} else if primary.Name == engine.FFmpeg && target == media.WebM {
		if limitation := primary.WebMTranscodeLimitation(probe); limitation != "" {
			return Plan{}, apperr.New(apperr.KindUnsupported, limitation)
		}
	}
	timings.TotalMS = durationMS(time.Since(started))
	limitations := append([]string(nil), route.Limitations...)
	if slices.Contains(detection.Features, media.C2PAManifest) {
		limitations = append(limitations, "The source SVG contains Content Credentials. File2X does not verify or transfer them to the output")
	}
	if detection.Format == media.EPUB && allowExternalHyperlinks {
		limitations = append(limitations, "Strict passive HTML anchor hyperlinks and allowlisted HTTP(S) EPUB 3 OPF accessibility metadata links are allowed without fetching; all rendering and active external references remain blocked")
	}
	return Plan{
		Input: absInput, Output: absOutput, Source: detection.Format, Target: target, Kind: detection.Kind,
		Engine: primary, Engines: engineInfos, Route: route, EngineName: route.EngineName(), Detection: detection,
		Probe: probe, Mode: options.Mode, Method: method, Speed: options.Speed, Selection: selection,
		Density: options.Density, Width: options.Width, Height: options.Height, Preserve: preserve,
		WebPQuality: options.WebPQuality, Background: background, IconSizes: append([]int(nil), options.IconSizes...),
		HighAssurance: options.HighAssurance, AllowExternalHyperlinks: allowExternalHyperlinks,
		OfficeLinks: options.OfficeLinks, EPUBLinks: options.EPUBLinks, SVGLinks: options.SVGLinks,
		Limitations: limitations, Timings: timings,
	}, nil
}

func (s *Service) Execute(ctx context.Context, plan Plan, overwrite bool) (Result, error) {
	return s.ExecuteWithProgress(ctx, plan, overwrite, nil)
}

func (s *Service) ExecuteWithProgress(ctx context.Context, plan Plan, overwrite bool, progress ProgressFunc) (Result, error) {
	started := time.Now()
	timings := plan.Timings
	report(progress, 0, "Preparing")
	if err := validateDestination(plan.Output, overwrite); err != nil {
		return Result{}, err
	}
	outputDir := filepath.Dir(plan.Output)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Result{}, apperr.Wrap(apperr.KindInvalidInput, "cannot create output directory", err)
	}
	// Mode 0700 on Unix. On Windows, MkdirTemp applies an owner-only inheritable DACL.
	tempDir, err := fsguard.MkdirTemp(outputDir, ".file2x-")
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindInternal, "cannot create conversion directory", err)
	}
	defer os.RemoveAll(tempDir)
	tempOutput := filepath.Join(tempDir, "output."+string(plan.Target))
	adapter := s.registry.AdapterForRoute(plan.Route, plan.Engines)
	report(progress, 0.05, "Converting")
	conversionStarted := time.Now()
	if err := adapter.Convert(ctx, plan.Input, tempOutput, plan.Source, plan.Target, engine.ConversionOptions{
		Method:                  plan.Method,
		Speed:                   plan.Speed,
		WebPQuality:             plan.WebPQuality,
		Background:              plan.Background,
		IconSizes:               plan.IconSizes,
		Duration:                plan.Probe.Duration,
		Selection:               plan.Selection,
		Density:                 plan.Density,
		Width:                   plan.Width,
		Height:                  plan.Height,
		Preserve:                plan.Preserve,
		HighAssurance:           plan.HighAssurance,
		AllowExternalHyperlinks: plan.AllowExternalHyperlinks,
		EPUBHyperlinks:          plan.EPUBLinks,
		Progress: func(fraction float64) {
			report(progress, 0.05+clamp(fraction)*0.80, "Converting")
		},
	}); err != nil {
		return Result{}, err
	}
	timings.ConversionMS = durationMS(time.Since(conversionStarted))
	report(progress, 0.88, "Validating")
	validationStarted := time.Now()
	stat, err := os.Stat(tempOutput)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "engine did not produce a non-empty regular file", err)
	}
	detection, err := media.Detect(tempOutput)
	if err != nil || !detection.SignatureMatch || !formatsCompatible(detection.Format, plan.Target) {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, fmt.Sprintf("output signature is %s, expected %s", detection.Format, plan.Target), err)
	}
	checkFrames := plan.Method == engine.MethodTranscode && (plan.Target.Kind() == media.KindVideo || plan.Source.Kind() == media.KindVideo && plan.Target == media.GIF)
	outputProbe, err := adapter.Probe(ctx, tempOutput, plan.Target, engine.ProbeOptions{OutputValidation: true, ValidateFrames: checkFrames})
	if ctx.Err() != nil {
		return Result{}, apperr.Wrap(apperr.KindTimeout, "conversion canceled during validation", ctx.Err())
	}
	if err != nil {
		kind := apperr.KindOutputValidation
		if plan.Target == media.PDF {
			kind = apperr.KindInvalidPDF
		}
		return Result{}, apperr.Wrap(kind, "output failed engine validation", err)
	}
	for i, size := range plan.IconSizes {
		if len(outputProbe.IconSizes) != len(plan.IconSizes) || outputProbe.IconSizes[i] != [2]int{size, size} {
			return Result{}, apperr.New(apperr.KindOutputValidation, "output icon directory does not match the requested sizes")
		}
	}
	if plan.Preserve && plan.Probe.Items > 1 && outputProbe.Items > 0 && outputProbe.Items != plan.Probe.Items {
		return Result{}, apperr.New(apperr.KindOutputValidation, fmt.Sprintf("output preserved %d of %d items", outputProbe.Items, plan.Probe.Items))
	}
	if checkFrames && plan.EngineName == engine.Builtin {
		// A fixed-rate AVI can repeat frames to preserve a variable timeline.
		if outputProbe.Frames < plan.Probe.Frames || plan.Target != media.AVI && plan.Probe.Frames != outputProbe.Frames {
			return Result{}, apperr.New(apperr.KindOutputValidation, fmt.Sprintf("output preserved %d of %d video frames", outputProbe.Frames, plan.Probe.Frames))
		}
		if diff := outputProbe.Duration - plan.Probe.Duration; diff > 0.010001 || diff < -0.010001 {
			return Result{}, apperr.New(apperr.KindOutputValidation, "video duration changed during conversion")
		}
	}
	timings.OutputValidationMS = durationMS(time.Since(validationStarted))
	report(progress, 0.97, "Publishing")
	if err := ctx.Err(); err != nil {
		return Result{}, apperr.Wrap(apperr.KindTimeout, "conversion canceled before publication", err)
	}
	publishStarted := time.Now()
	if err := commitOutput(tempOutput, plan.Output, overwrite); err != nil {
		return Result{}, err
	}
	timings.PublishMS = durationMS(time.Since(publishStarted))
	timings.TotalMS += durationMS(time.Since(started))
	report(progress, 1, "Done")
	return Result{
		Input: plan.Input, Output: plan.Output, Source: plan.Source, Target: plan.Target, Engine: plan.EngineName,
		RequestedMode: plan.Mode, Method: plan.Method, Speed: plan.Speed, Selection: plan.Selection,
		PreservedAll: plan.Preserve, Limitations: append([]string(nil), plan.Limitations...), Bytes: stat.Size(), Timings: timings,
	}, nil
}

func epubRejectionKind(rejection string) apperr.Kind {
	switch media.EPUBErrorCode(rejection) {
	case media.EPUBUnsafe:
		return apperr.KindUnsafeEPUB
	case media.EPUBDRM:
		return apperr.KindEPUBDRM
	case media.EPUBLimit:
		return apperr.KindLimitExceeded
	case media.EPUBUnsupported:
		return apperr.KindUnsupportedEPUB
	default:
		return apperr.KindInvalidInput
	}
}

func selectItems(route engine.Route, probe engine.ProbeInfo, requested int) (int, bool, error) {
	if requested < 0 {
		return 0, false, apperr.New(apperr.KindInvalidInput, "--select must be a positive 1-based item number")
	}
	items := probe.Items
	if items <= 0 {
		items = 1
	}
	if requested > items {
		return 0, false, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("--select %d exceeds the %d available items", requested, items))
	}
	switch route.Selection {
	case engine.SelectionIfMultiple:
		if items > 1 && requested == 0 {
			return 0, false, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("%s contains %d items; choose one explicitly with --select 1-%d", route.From, items, items))
		}
		return requested, false, nil
	case engine.SelectionPreserve:
		return requested, requested == 0 && items > 1, nil
	case engine.SelectionComposite:
		if requested != 0 {
			return 0, false, apperr.New(apperr.KindInvalidInput, "PSD routes use the flattened composite and do not accept --select")
		}
		return 0, false, nil
	default:
		if requested != 0 {
			return 0, false, apperr.New(apperr.KindInvalidInput, "--select is not supported for this route")
		}
		return 0, false, nil
	}
}

func conversionMethod(mode engine.Mode, probe engine.ProbeInfo, target media.Format) (engine.Method, error) {
	if target.Kind() != media.KindVideo {
		if mode == engine.ModeCopy {
			return "", apperr.New(apperr.KindUnsupported, "copy mode is available only for compatible video containers")
		}
		if probe.Kind == media.KindVideo && target.Kind() == media.KindAudio {
			hasAudio := false
			for _, stream := range probe.Streams {
				hasAudio = hasAudio || stream.Type == "audio"
			}
			if !hasAudio {
				return "", apperr.New(apperr.KindInvalidInput, "video has no audio stream to extract")
			}
		}
		return engine.MethodTranscode, nil
	}
	compatible := engine.CanStreamCopy(probe, target)
	switch mode {
	case engine.ModeAuto:
		if compatible {
			return engine.MethodCopy, nil
		}
		return engine.MethodTranscode, nil
	case engine.ModeTranscode:
		return engine.MethodTranscode, nil
	case engine.ModeCopy:
		if !compatible {
			return "", apperr.New(apperr.KindUnsupported, fmt.Sprintf("streams are not compatible with %s copy mode", target))
		}
		return engine.MethodCopy, nil
	default:
		return "", apperr.New(apperr.KindInvalidInput, fmt.Sprintf("invalid conversion mode %q", mode))
	}
}

func durationMS(duration time.Duration) float64 {
	return float64(duration.Microseconds()) / 1000
}

func report(progress ProgressFunc, fraction float64, stage string) {
	if progress != nil {
		progress(Progress{Fraction: clamp(fraction), Stage: stage})
	}
}

func clamp(fraction float64) float64 {
	if fraction < 0 {
		return 0
	}
	if fraction > 1 {
		return 1
	}
	return fraction
}

func validateDestination(path string, overwrite bool) error {
	stat, err := os.Lstat(path)
	if err == nil {
		if stat.Mode()&os.ModeSymlink != 0 || hasReparsePoint(stat) {
			return apperr.New(apperr.KindOutputConflict, "refusing to replace a symbolic link or reparse point")
		}
		if !stat.Mode().IsRegular() {
			return apperr.New(apperr.KindOutputConflict, "output path is not a regular file")
		}
		if !overwrite {
			return apperr.New(apperr.KindOutputConflict, fmt.Sprintf("output exists: %s (use --overwrite)", path))
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return apperr.Wrap(apperr.KindInvalidInput, "cannot inspect output path", err)
	}
	return nil
}

func commitOutput(tempPath, finalPath string, overwrite bool) error {
	if !overwrite {
		return publishNoReplace(tempPath, finalPath)
	}
	if err := validateDestination(finalPath, true); err != nil {
		return err
	}
	if _, err := os.Lstat(finalPath); errors.Is(err, os.ErrNotExist) {
		return publishNoReplace(tempPath, finalPath)
	}
	if runtime.GOOS != "windows" {
		if err := os.Rename(tempPath, finalPath); err != nil {
			return apperr.Wrap(apperr.KindOutputValidation, "cannot atomically replace output", err)
		}
		return nil
	}
	backup, err := os.CreateTemp(filepath.Dir(finalPath), ".file2x-backup-")
	if err != nil {
		return apperr.Wrap(apperr.KindOutputValidation, "cannot reserve overwrite backup", err)
	}
	backupPath := backup.Name()
	if err := backup.Close(); err != nil {
		_ = os.Remove(backupPath)
		return apperr.Wrap(apperr.KindOutputValidation, "cannot close overwrite backup", err)
	}
	if err := os.Remove(backupPath); err != nil {
		return apperr.Wrap(apperr.KindOutputValidation, "cannot prepare overwrite backup", err)
	}
	if err := os.Rename(finalPath, backupPath); err != nil {
		return apperr.Wrap(apperr.KindOutputValidation, "cannot preserve existing output", err)
	}
	if err := os.Rename(tempPath, finalPath); err != nil {
		if restoreErr := os.Rename(backupPath, finalPath); restoreErr != nil {
			return apperr.Wrap(apperr.KindOutputValidation, fmt.Sprintf("cannot replace output or restore original; original retained at %s", backupPath), errors.Join(err, restoreErr))
		}
		return apperr.Wrap(apperr.KindOutputValidation, "cannot replace output; original was restored", err)
	}
	if err := os.Remove(backupPath); err != nil {
		return apperr.Wrap(apperr.KindOutputValidation, "output replaced but backup cleanup failed", err)
	}
	return nil
}

func publishNoReplace(tempPath, finalPath string) error {
	if err := os.Link(tempPath, finalPath); err != nil {
		if _, statErr := os.Lstat(finalPath); statErr == nil {
			return apperr.New(apperr.KindOutputConflict, "output appeared during conversion")
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return apperr.Wrap(apperr.KindOutputValidation, "cannot inspect final output during publication", statErr)
		}
		return apperr.Wrap(apperr.KindOutputValidation, "filesystem cannot publish output without overwrite risk", err)
	}
	_ = os.Remove(tempPath)
	return nil
}

func formatsCompatible(actual, expected media.Format) bool {
	if actual == expected {
		return true
	}
	return (actual == media.HEIC || actual == media.HEIF) && (expected == media.HEIC || expected == media.HEIF)
}

func DefaultOutput(input string, target media.Format, outputDir string) string {
	base := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input)) + "." + string(target)
	if outputDir != "" {
		return filepath.Join(outputDir, base)
	}
	return filepath.Join(filepath.Dir(input), base)
}

func samePath(first, second string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(first, second)
	}
	return first == second
}
