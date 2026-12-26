package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/deps"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/spf13/cobra"
)

type BuildInfo struct {
	PublicVersion  string
	ReleaseVersion string
	Dirty          bool
}

type versionData struct {
	Version string `json:"version"`
}

type App struct {
	out        io.Writer
	errOut     io.Writer
	build      BuildInfo
	json       bool
	noProgress bool
	timeout    time.Duration
	root       *cobra.Command
	settings   *settingsStore
	registry   interface {
		Discover(context.Context) engine.Inventory
		AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter
	}
	converter    *convertx.Service
	runTestSuite testSuiteRunner
	updater      selfUpdateRunner
	initErr      error
}

type envelope struct {
	OK      bool          `json:"ok"`
	Command string        `json:"command"`
	Data    any           `json:"data,omitempty"`
	Error   *errorPayload `json:"error,omitempty"`
}

type errorPayload struct {
	Kind     apperr.Kind `json:"kind"`
	Message  string      `json:"message"`
	ExitCode int         `json:"exit_code"`
}

func New(out, errOut io.Writer, build BuildInfo) *App {
	rootPath, rootErr := deps.DefaultRoot()
	registry := engine.BuiltinRegistry{}
	app := &App{
		out: out, errOut: errOut, build: build, timeout: 5 * time.Minute,
		settings: newSettingsStore(rootPath), registry: registry, initErr: rootErr,
		runTestSuite: runLocalTestSuite,
		updater:      newDefaultUpdateRunner(build),
	}
	app.converter = convertx.NewService(registry)
	app.root = app.newRoot()
	return app
}

func (a *App) JSONEnabled() bool { return a.json }

func (a *App) Execute(ctx context.Context, args []string) error {
	for _, arg := range args {
		if arg == "--json" {
			a.json = true
		}
		if strings.HasPrefix(arg, "--json=") {
			if value, err := strconv.ParseBool(strings.TrimPrefix(arg, "--json=")); err == nil {
				a.json = value
			}
		}
	}
	a.root.SetArgs(args)
	err := a.root.ExecuteContext(ctx)
	if err != nil {
		var typed *apperr.Error
		if !errors.As(err, &typed) {
			err = apperr.Wrap(apperr.KindInvalidInput, "invalid command invocation", err)
		}
	}
	if err != nil && a.json {
		_ = a.writeJSON(envelope{OK: false, Command: commandName(args), Error: &errorPayload{Kind: apperr.KindOf(err), Message: err.Error(), ExitCode: apperr.ExitCode(err)}})
	}
	return err
}

func (a *App) newRoot() *cobra.Command {
	var output, outputDir, mode, speed string
	var overwrite, highAssurance, allowExternalHyperlinks bool
	var policyFlags linkPolicies
	var jobs, selection, density, width, height int
	root := &cobra.Command{
		Use:   "file2x <format> <input> [input...]",
		Short: "Convert files locally with one self-contained executable",
		Long:  "Convert files with: file2x <output-format> <input-path>. Run file2x formats to list built-in conversions. No conversion programs or downloads are required.",
		Example: `  file2x png photo.jpg
  file2x ico logo.svg --icon-sizes 16,32,48,256
  file2x flac recording.wav
  file2x mp4 video.mov --overwrite`,
		Args: minArgs(2),
		RunE: func(command *cobra.Command, args []string) error {
			policies, explicit, err := a.resolveLinkPolicies(command, policyFlags, allowExternalHyperlinks)
			if err != nil {
				return err
			}
			return a.runConvert(command, args[1:], args[0], output, outputDir, overwrite, highAssurance, anyHyperlinks(policies.EPUB), explicit, policies, mode, speed, jobs, selection, density, width, height)
		},
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetOut(a.out)
	root.SetErr(a.errOut)
	root.PersistentFlags().BoolVar(&a.json, "json", false, "emit JSON for supported result commands, not help or test output")
	root.PersistentFlags().DurationVar(&a.timeout, "timeout", 5*time.Minute, "maximum time for each operation")
	root.Flags().StringVarP(&output, "output", "o", "", "exact output path for one input")
	root.Flags().StringVar(&outputDir, "output-dir", "", "directory for generated output names")
	root.Flags().BoolVar(&overwrite, "overwrite", false, "replace existing regular output files transactionally")
	root.Flags().BoolVar(&highAssurance, "high-assurance", false, "fail closed when EPUB conversion lacks OS-enforced filesystem or network containment")
	root.Flags().BoolVar(&allowExternalHyperlinks, "allow-external-hyperlinks", false, "override the saved EPUB hyperlink default for this command without fetching links")
	policyFlags.bind(root)
	root.Flags().StringVar(&mode, "mode", string(engine.ModeAuto), "auto, transcode (decode and encode), or copy (compatible streams only)")
	root.Flags().StringVar(&speed, "speed", string(engine.SpeedBalanced), "encoding profile: fast, balanced, or quality")
	root.Flags().Int("webp-quality", 0, "encode lossy WebP at quality 1-100 (omit for lossless WebP)")
	root.Flags().String("background", "", "set the image background to transparent, a color name or hex (e.g. '#123456'). SVG to PNG keeps transparency by default")
	root.Flags().String("icon-sizes", "", "create square ICO entries from one image, e.g. 16,32,48,256 (up to 16 distinct sizes from 1 to 256)")
	root.Flags().IntVar(&jobs, "jobs", 0, "parallel conversions (0 selects a bounded automatic value)")
	root.Flags().IntVar(&selection, "select", 0, "1-based page, frame, or image item to convert when selection is required")
	root.Flags().IntVar(&density, "density", 144, "PDF or SVG rasterization density in DPI")
	root.Flags().IntVar(&width, "width", 0, "maximum raster output width in pixels (0 preserves aspect-derived width)")
	root.Flags().IntVar(&height, "height", 0, "maximum raster output height in pixels (0 preserves aspect-derived height)")
	root.Flags().BoolVar(&a.noProgress, "no-progress", false, "disable the conversion ETA and interactive progress bar")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return apperr.Wrap(apperr.KindInvalidInput, "invalid flags", err)
	})
	root.AddCommand(a.formatsCommand(), a.infoCommand(), a.configCommand(), a.settingsCommand(), a.doctorCommand(), a.depsCommand(), a.testCommand(), a.updateCommand(), a.versionCommand())
	return root
}

func (a *App) operationContext(parent context.Context) (context.Context, context.CancelFunc, error) {
	if a.initErr != nil {
		return nil, func() {}, apperr.Wrap(apperr.KindDependency, "cannot resolve File2X user directory", a.initErr)
	}
	if a.timeout <= 0 {
		return nil, func() {}, apperr.New(apperr.KindInvalidInput, "--timeout must be greater than zero")
	}
	ctx, cancel := context.WithTimeout(parent, a.timeout)
	return ctx, cancel, nil
}

func (a *App) runConvert(command *cobra.Command, inputs []string, targetValue, output, outputDir string, overwrite, highAssurance, allowExternalHyperlinks, externalHyperlinksExplicit bool, policies linkPolicies, modeValue, speedValue string, jobs, selection, density, width, height int) error {
	target, err := media.ParseFormat(targetValue)
	if err != nil {
		return apperr.Wrap(apperr.KindInvalidInput, "invalid target format", err)
	}
	webpQuality, err := command.Flags().GetInt("webp-quality")
	if err != nil || command.Flags().Changed("webp-quality") && (webpQuality < 1 || webpQuality > 100 || target != media.WebP) {
		return apperr.New(apperr.KindInvalidInput, "--webp-quality requires WebP output and a value from 1 to 100")
	}
	background, err := command.Flags().GetString("background")
	if err != nil || command.Flags().Changed("background") && strings.TrimSpace(background) == "" {
		return apperr.New(apperr.KindInvalidInput, "--background requires a color or transparent")
	}
	var iconSizes []int
	if command.Flags().Changed("icon-sizes") {
		if command.Flags().Changed("width") || command.Flags().Changed("height") {
			return apperr.New(apperr.KindInvalidInput, "--icon-sizes cannot be combined with --width or --height")
		}
		raw, err := command.Flags().GetString("icon-sizes")
		if err != nil || strings.Count(raw, ",") >= 16 {
			return apperr.New(apperr.KindInvalidInput, "--icon-sizes accepts up to 16 sizes")
		}
		for _, value := range strings.Split(raw, ",") {
			size, err := strconv.ParseUint(strings.TrimSpace(value), 10, 16)
			if err != nil {
				return apperr.New(apperr.KindInvalidInput, "--icon-sizes requires comma-separated integers such as 16,32,48,256")
			}
			iconSizes = append(iconSizes, int(size))
		}
	}
	if output != "" && (len(inputs) != 1 || outputDir != "") {
		return apperr.New(apperr.KindInvalidInput, "--output requires one input and cannot be combined with --output-dir")
	}
	mode, err := engine.ParseMode(modeValue)
	if err != nil {
		return apperr.Wrap(apperr.KindInvalidInput, "invalid --mode", err)
	}
	speed, err := engine.ParseSpeed(speedValue)
	if err != nil {
		return apperr.Wrap(apperr.KindInvalidInput, "invalid --speed", err)
	}
	if jobs < 0 || jobs > 64 {
		return apperr.New(apperr.KindInvalidInput, "--jobs must be between 0 and 64")
	}
	if selection < 0 {
		return apperr.New(apperr.KindInvalidInput, "--select must be a positive 1-based item number")
	}
	if density < 36 || density > 1200 {
		return apperr.New(apperr.KindInvalidInput, "--density must be between 36 and 1200 DPI")
	}
	if width < 0 || height < 0 || width > 1_000_000 || height > 1_000_000 {
		return apperr.New(apperr.KindInvalidInput, "--width and --height must be between 0 and 1000000")
	}
	ctx, cancel, err := a.operationContext(command.Context())
	if err != nil {
		return err
	}
	defer cancel()
	plans := make([]convertx.Plan, 0, len(inputs))
	seen := map[string]bool{}
	for _, input := range inputs {
		destination := output
		if destination == "" {
			destination = convertx.DefaultOutput(input, target, outputDir)
		}
		key, keyErr := filepath.Abs(destination)
		if keyErr != nil {
			return apperr.Wrap(apperr.KindInvalidInput, "cannot resolve output", keyErr)
		}
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return apperr.New(apperr.KindOutputConflict, fmt.Sprintf("multiple inputs resolve to %s", destination))
		}
		seen[key] = true
		plan, planErr := a.converter.Plan(ctx, input, destination, target, convertx.Options{
			Mode: mode, Speed: speed, WebPQuality: webpQuality, Background: background,
			Selection: selection, Density: density, Width: width, Height: height, IconSizes: iconSizes,
			HighAssurance: highAssurance, AllowExternalHyperlinks: allowExternalHyperlinks,
			ExternalHyperlinksExplicit: externalHyperlinksExplicit, OfficeLinks: policies.Office,
			EPUBLinks: &policies.EPUB, SVGLinks: policies.SVG,
		})
		if planErr != nil {
			return planErr
		}
		if samePath(plan.Input, plan.Output) {
			return apperr.New(apperr.KindOutputConflict, "input and output paths are identical")
		}
		plans = append(plans, plan)
	}
	for _, plan := range plans {
		if _, err := os.Lstat(plan.Output); err == nil && !overwrite {
			return apperr.New(apperr.KindOutputConflict, fmt.Sprintf("output exists: %s (use --overwrite)", plan.Output))
		}
	}
	if jobs == 0 {
		jobs = automaticJobs(plans)
	} else if jobs > len(plans) {
		jobs = len(plans)
	}
	if !a.json && !a.noProgress {
		writeConversionStart(a.errOut, time.Now(), plans, jobs)
	}
	bar := newProgressBar(a.errOut, len(plans), !a.json && !a.noProgress)
	results, err := executePlans(ctx, plans, jobs, func(runCtx context.Context, index int, plan convertx.Plan) (convertx.Result, error) {
		return a.converter.ExecuteWithProgress(runCtx, plan, overwrite, func(update convertx.Progress) {
			bar.Update(index, filepath.Base(plan.Input), update)
		})
	})
	bar.Close()
	if err != nil {
		return err
	}
	if a.json {
		return a.writeJSON(envelope{OK: true, Command: "convert", Data: results})
	}
	for _, result := range results {
		writeConversionResult(a.out, result)
	}
	return nil
}

func writeConversionResult(out io.Writer, result convertx.Result) {
	_, _ = fmt.Fprintf(out, "%s -> %s (%s/%s, %d bytes, %.1f ms)\n", result.Input, result.Output, result.Engine, result.Method, result.Bytes, result.Timings.TotalMS)
	if result.Source == media.MOV && result.Target == media.MP4 && result.Method == engine.MethodCopy {
		notes := append([]string{"  Saved without re-encoding."}, result.Limitations...)
		_, _ = fmt.Fprintln(out, strings.Join(notes, " "))
		return
	}
	for _, limitation := range result.Limitations {
		_, _ = fmt.Fprintln(out, "  Limitation:", limitation)
	}
}

type planExecutor func(context.Context, int, convertx.Plan) (convertx.Result, error)

func executePlans(ctx context.Context, plans []convertx.Plan, jobs int, execute planExecutor) ([]convertx.Result, error) {
	results := make([]convertx.Result, len(plans))
	if len(plans) == 0 {
		return results, nil
	}
	if jobs < 1 {
		jobs = 1
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type indexedPlan struct {
		index int
		plan  convertx.Plan
	}
	queue := make(chan indexedPlan)
	var wait sync.WaitGroup
	var firstErr error
	var errorOnce sync.Once
	worker := func() {
		defer wait.Done()
		for item := range queue {
			if runCtx.Err() != nil {
				continue
			}
			result, err := execute(runCtx, item.index, item.plan)
			if err != nil {
				errorOnce.Do(func() {
					firstErr = err
					cancel()
				})
				continue
			}
			results[item.index] = result
		}
	}
	wait.Add(jobs)
	for range jobs {
		go worker()
	}
	for index, plan := range plans {
		select {
		case queue <- indexedPlan{index: index, plan: plan}:
		case <-runCtx.Done():
			break
		}
		if runCtx.Err() != nil {
			break
		}
	}
	close(queue)
	wait.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, apperr.Wrap(apperr.KindTimeout, "conversion canceled or timed out", err)
	}
	return results, nil
}

func automaticJobs(plans []convertx.Plan) int {
	if len(plans) == 0 {
		return 1
	}
	for _, plan := range plans {
		if plan.Kind == media.KindVideo {
			return 1
		}
	}
	jobs := min(len(plans), runtime.GOMAXPROCS(0), 4)
	if jobs < 1 {
		return 1
	}
	return jobs
}

func (a *App) formatsCommand() *cobra.Command {
	return &cobra.Command{Use: "formats", Short: "List built-in conversions and their limitations", Args: exactArgs(0), RunE: func(command *cobra.Command, _ []string) error {
		ctx, cancel, err := a.operationContext(command.Context())
		if err != nil {
			return err
		}
		defer cancel()
		inventory := a.registry.Discover(ctx)
		data := struct {
			Paths   []engine.Path       `json:"paths"`
			Engines []engine.EngineInfo `json:"engines"`
		}{Paths: inventory.Paths(), Engines: inventory.Engines}
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "formats", Data: data})
		}
		if len(data.Paths) == 0 {
			_, _ = fmt.Fprintln(a.out, "No supported conversion paths detected.")
			return nil
		}
		for _, path := range data.Paths {
			_, _ = fmt.Fprintf(a.out, "%s -> %s\t%s\tselection=%s\n", path.From, path.To, path.Engine, path.Selection)
			for _, limitation := range path.Limitations {
				_, _ = fmt.Fprintln(a.out, "  Limitation:", limitation)
			}
		}
		return nil
	}}
}

func (a *App) infoCommand() *cobra.Command {
	var allowExternalHyperlinks bool
	var policyFlags linkPolicies
	command := &cobra.Command{Use: "info <input>", Short: "Inspect a file and report available and missing routes", Args: exactArgs(1), RunE: func(command *cobra.Command, args []string) error {
		policies, explicit, err := a.resolveLinkPolicies(command, policyFlags, allowExternalHyperlinks)
		if err != nil {
			return err
		}
		allowExternalHyperlinks := anyHyperlinks(policies.EPUB)
		ctx, cancel, err := a.operationContext(command.Context())
		if err != nil {
			return err
		}
		defer cancel()
		path, err := filepath.Abs(args[0])
		if err != nil {
			return apperr.Wrap(apperr.KindInvalidInput, "cannot resolve input", err)
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return apperr.Wrap(apperr.KindInvalidInput, "input must be a regular file", err)
		}
		detection, err := media.DetectWithOptions(path, media.DetectOptions{Office: policies.Office, SVG: policies.SVG, EPUB: media.EPUBPreflightOptions{Hyperlinks: &policies.EPUB}})
		if err != nil {
			return apperr.Wrap(apperr.KindInvalidInput, "cannot inspect input", err)
		}
		if !detection.SignatureMatch && len(detection.SecurityRisks) == 0 {
			return apperr.New(apperr.KindInvalidInput, "unrecognized or corrupt file signature")
		}
		if explicit && allowExternalHyperlinks && detection.Format != media.EPUB {
			return apperr.New(apperr.KindInvalidInput, "--allow-external-hyperlinks is valid only for EPUB input")
		}
		allowExternalHyperlinks = allowExternalHyperlinks && detection.Format == media.EPUB
		if len(detection.SecurityRisks) > 0 {
			data := struct {
				Path      string          `json:"path"`
				Detection media.Detection `json:"detection"`
				Targets   []media.Format  `json:"targets"`
				Policy    linkPolicies    `json:"effective_policy"`
			}{Path: path, Detection: detection, Targets: []media.Format{}, Policy: policies}
			if a.json {
				return a.writeJSON(envelope{OK: true, Command: "info", Data: data})
			}
			_, _ = fmt.Fprintf(a.out, "Path: %s\nType: %s/%s\n", path, detection.Kind, detection.Format)
			writePolicy(a.out, policies)
			for _, risk := range detection.SecurityRisks {
				_, _ = fmt.Fprintf(a.out, "Rejected (%s): %s\n", detection.Rejection, risk)
			}
			return nil
		}
		inventory := a.registry.Discover(ctx)
		engineInfos := map[string]engine.EngineInfo{}
		for _, item := range inventory.Engines {
			engineInfos[item.Name] = item
		}
		type unavailableRoute struct {
			Target media.Format `json:"target"`
			Reason string       `json:"reason"`
		}
		availableRoutes := []engine.Path{}
		unavailableRoutes := []unavailableRoute{}
		targets := []media.Format{}
		var probe engine.ProbeInfo
		engineName := ""
		probeRoute := func(route engine.Route) (engine.ProbeInfo, error) {
			name := route.EngineName()
			if engineName == name {
				return probe, nil
			}
			result, err := a.registry.AdapterForRoute(route, engineInfos).Probe(ctx, path, detection.Format, engine.ProbeOptions{AllowExternalHyperlinks: allowExternalHyperlinks, EPUBHyperlinks: &policies.EPUB})
			if err == nil && engineName == "" {
				engineName, probe = name, result
			}
			return result, err
		}
		for _, route := range inventory.Routes() {
			if route.From != detection.Format {
				continue
			}
			ok, reason := route.Available(inventory)
			limitations := append([]string(nil), route.Limitations...)
			if !ok && route.To == media.WebM && route.Steps[0].Engine == engine.FFmpeg {
				if canProbe, _ := route.AvailableForProbe(inventory); canProbe {
					input, err := probeRoute(route)
					if err != nil {
						return err
					}
					reason = engineInfos[engine.FFmpeg].WebMTranscodeLimitation(input)
					canCopy := engine.CanStreamCopy(input, route.To)
					ok = canCopy || reason == ""
					if canCopy && reason != "" {
						limitations = append(limitations, reason)
					}
				}
			}
			if ok && route.EngineName() == engine.Builtin {
				input, err := probeRoute(route)
				if err != nil {
					return err
				}
				if _, err := engine.BuiltinMethod(input, route.To, engine.ModeAuto, false); err != nil {
					ok, reason = false, err.Error()
				} else {
					limitations = route.LimitationsForProbe(input)
				}
			}
			if ok {
				if detection.Format == media.EPUB && allowExternalHyperlinks {
					limitations = append(limitations, "Strict passive HTML anchor hyperlinks and allowlisted HTTP(S) EPUB 3 OPF accessibility metadata links are allowed without fetching; all rendering and active external references remain blocked")
				}
				pathInfo := engine.Path{From: route.From, To: route.To, Kind: route.From.Kind(), TargetKind: route.To.Kind(), Engine: route.EngineName(), Requires: route.RequiredEngines(), Selection: string(route.Selection), Limitations: limitations}
				availableRoutes = append(availableRoutes, pathInfo)
				targets = append(targets, route.To)
				if engineName == "" {
					if _, err := probeRoute(route); err != nil {
						return err
					}
				}
			} else {
				unavailableRoutes = append(unavailableRoutes, unavailableRoute{Target: route.To, Reason: reason})
			}
		}
		data := struct {
			Path              string             `json:"path"`
			Detection         media.Detection    `json:"detection"`
			Metadata          engine.ProbeInfo   `json:"metadata,omitempty"`
			Engine            string             `json:"engine,omitempty"`
			Targets           []media.Format     `json:"targets"`
			Routes            []engine.Path      `json:"routes"`
			UnavailableRoutes []unavailableRoute `json:"unavailable_routes"`
			Policy            linkPolicies       `json:"effective_policy"`
		}{path, detection, probe, engineName, targets, availableRoutes, unavailableRoutes, policies}
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "info", Data: data})
		}
		_, _ = fmt.Fprintf(a.out, "Path: %s\nType: %s/%s\nEngine: %s\nTargets: %s\n", path, detection.Kind, detection.Format, engineName, joinFormats(targets))
		writeMediaDetails(a.out, probe)
		if len(detection.Features) > 0 {
			fmt.Fprintln(a.out, "Features:", strings.Join(detection.Features, ", "))
		}
		writePolicy(a.out, policies)
		for _, route := range availableRoutes {
			_, _ = fmt.Fprintf(a.out, "Route: %s -> %s via %s (selection=%s)\n", route.From, route.To, route.Engine, route.Selection)
			for _, limitation := range route.Limitations {
				_, _ = fmt.Fprintln(a.out, "  Limitation:", limitation)
			}
		}
		for _, unavailable := range unavailableRoutes {
			_, _ = fmt.Fprintf(a.out, "Unavailable: %s (%s)\n", unavailable.Target, unavailable.Reason)
		}
		return nil
	}}
	command.Flags().BoolVar(&allowExternalHyperlinks, "allow-external-hyperlinks", false, "override the saved EPUB hyperlink default for this command without fetching links")
	policyFlags.bind(command)
	return command
}

func writeMediaDetails(out io.Writer, p engine.ProbeInfo) {
	if p.Size > 0 {
		fmt.Fprintf(out, "Size: %d bytes\n", p.Size)
	}
	if p.Width > 0 && p.Height > 0 {
		fmt.Fprintf(out, "Dimensions: %d x %d pixels\n", p.Width, p.Height)
	}
	if p.Orientation > 1 {
		fmt.Fprintf(out, "EXIF orientation: %d (applied automatically)\n", p.Orientation)
	}
	if p.Pages > 0 {
		fmt.Fprintf(out, "Pages: %d\n", p.Pages)
	}
	if p.Frames > 0 {
		fmt.Fprintf(out, "Frames: %d\n", p.Frames)
	}
	if p.Layers > 0 {
		fmt.Fprintf(out, "Layers: %d\n", p.Layers)
	}
	for i, size := range p.IconSizes {
		fmt.Fprintf(out, "Icon %d: %d x %d pixels\n", i+1, size[0], size[1])
	}
	if p.Duration > 0 {
		fmt.Fprintf(out, "Duration: %.3f s\n", p.Duration)
	}
	for _, stream := range p.Streams {
		fmt.Fprintf(out, "Stream: %s %s", stream.Type, stream.Codec)
		if stream.SampleRate != "" {
			fmt.Fprintf(out, ", %s Hz", stream.SampleRate)
		}
		if stream.Channels > 0 {
			fmt.Fprintf(out, ", channels=%d", stream.Channels)
		}
		fmt.Fprintln(out)
	}
}

const externalHyperlinkSetting = "epub.allow-external-hyperlinks"

type settingsReport struct {
	Path     string       `json:"path"`
	Settings userSettings `json:"settings"`
	Policy   linkPolicies `json:"effective_policy"`
}

func (a *App) configCommand() *cobra.Command {
	parent := &cobra.Command{Use: "config", Short: "Inspect or change persistent File2X defaults", Args: exactArgs(0)}
	parent.AddCommand(&cobra.Command{Use: "show", Short: "Show persistent File2X defaults", Args: exactArgs(0), RunE: func(_ *cobra.Command, _ []string) error {
		if a.initErr != nil {
			return apperr.Wrap(apperr.KindDependency, "cannot resolve File2X user directory", a.initErr)
		}
		value, err := a.settings.load()
		if err != nil {
			return apperr.Wrap(apperr.KindInvalidInput, "cannot load File2X settings", err)
		}
		report := settingsReport{Path: a.settings.path(), Settings: value, Policy: settingsPolicies(value)}
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "config show", Data: report})
		}
		_, _ = fmt.Fprintln(a.out, "Settings:", report.Path)
		_, _ = fmt.Fprintf(a.out, "%s = %t\n", externalHyperlinkSetting, value.EPUB.AllowExternalHyperlinks)
		writePolicy(a.out, report.Policy)
		return nil
	}})
	parent.AddCommand(&cobra.Command{
		Use:     "set <setting> <true|false>",
		Short:   "Set a persistent hyperlink permission; use file2x settings for the local page",
		Long:    "Set epub.allow-external-hyperlinks (all EPUB schemes), or <office|epub|svg>.allow-<http|https|mailto>-hyperlinks. External resources and active content cannot be enabled.",
		Example: "  file2x config set epub.allow-external-hyperlinks true\n  file2x config set epub.allow-external-hyperlinks false",
		Args:    exactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if a.initErr != nil {
				return apperr.Wrap(apperr.KindDependency, "cannot resolve File2X user directory", a.initErr)
			}
			candidate := defaultSettings()
			if !setPolicySetting(&candidate, args[0], false) {
				return apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unknown setting %q", args[0]))
			}
			var allow bool
			switch strings.ToLower(args[1]) {
			case "true":
				allow = true
			case "false":
				allow = false
			default:
				return apperr.New(apperr.KindInvalidInput, "setting value must be true or false")
			}
			value, loadErr := a.settings.load()
			if loadErr != nil {
				if args[0] != externalHyperlinkSetting {
					return apperr.Wrap(apperr.KindInvalidInput, "cannot load File2X settings", loadErr)
				}
				value = defaultSettings() // Compatibility with the schema-1 repair command.
			}
			setPolicySetting(&value, args[0], allow)
			if err := a.settings.save(value); err != nil {
				return apperr.Wrap(apperr.KindInvalidInput, "cannot save File2X settings", err)
			}
			report := settingsReport{Path: a.settings.path(), Settings: value, Policy: settingsPolicies(value)}
			if a.json {
				return a.writeJSON(envelope{OK: true, Command: "config set", Data: report})
			}
			_, _ = fmt.Fprintf(a.out, "%s = %t\n", externalHyperlinkSetting, allow)
			return nil
		},
	})
	return parent
}

type doctorReport struct {
	Healthy          bool                `json:"healthy"`
	Engines          []engine.EngineInfo `json:"engines"`
	Routes           []engine.Path       `json:"routes"`
	Dependencies     deps.Status         `json:"dependencies"`
	Security         []string            `json:"security"`
	CapabilityGaps   []string            `json:"capability_gaps"`
	Remediation      []string            `json:"remediation"`
	DependencyAudits []deps.AuditReport  `json:"dependency_audits"`
}

func (a *App) doctorCommand() *cobra.Command {
	return &cobra.Command{Use: "doctor", Short: "Check built-in conversions and platform support", Args: exactArgs(0), RunE: func(command *cobra.Command, _ []string) error {
		ctx, cancel, err := a.operationContext(command.Context())
		if err != nil {
			return err
		}
		defer cancel()
		inventory := a.registry.Discover(ctx)
		report := doctorReport{
			Healthy:          len(inventory.Paths()) > 0,
			Engines:          inventory.Engines,
			Routes:           inventory.Paths(),
			Dependencies:     builtinStatus(),
			DependencyAudits: []deps.AuditReport{},
			Security:         []string{"Conversions run in process without external programs or downloads", "File signatures and document permissions are checked before conversion", "Outputs are validated before publication"},
			CapabilityGaps:   capabilityGaps(inventory), Remediation: []string{},
		}
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "doctor", Data: report})
		}
		_, _ = fmt.Fprintf(a.out, "File2X has %d built-in conversions on %s/%s. No external conversion programs required.\n", len(report.Routes), runtime.GOOS, runtime.GOARCH)
		for _, gap := range report.CapabilityGaps {
			_, _ = fmt.Fprintln(a.out, "Capability gap:", gap)
		}
		for _, item := range report.Remediation {
			_, _ = fmt.Fprintln(a.out, "Remediation:", item)
		}
		return nil
	}}
}

func capabilityGaps(inventory engine.Inventory) []string {
	gaps := []string{}
	reasonCounts := map[string]int{}
	for _, item := range inventory.Engines {
		if !item.Available {
			gaps = append(gaps, fmt.Sprintf("%s unavailable: %s", item.Name, item.Error))
			continue
		}
	}
	for _, route := range inventory.Routes() {
		if ok, reason := route.Available(inventory); !ok {
			reasonCounts[reason]++
		}
	}
	for reason, count := range reasonCounts {
		gaps = append(gaps, fmt.Sprintf("%d declared route(s) unavailable: %s", count, reason))
	}
	sort.Strings(gaps)
	return gaps
}

func builtinStatus() deps.Status {
	return deps.Status{Platform: runtime.GOOS + "/" + runtime.GOARCH, Managed: []deps.Receipt{}, BinDirs: []string{}, Audits: []deps.AuditReport{}, Guidance: "All conversion code is included in File2X. No additional programs are required."}
}

func (a *App) depsCommand() *cobra.Command {
	parent := &cobra.Command{Use: "deps", Short: "Inspect built-in conversion support", RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return apperr.New(apperr.KindInvalidInput, "File2X includes its converters. Use 'file2x deps status' to inspect them.")
		}
		return cmd.Help()
	}}
	parent.AddCommand(&cobra.Command{Use: "status", Short: "Show the platform and built-in formats", Args: exactArgs(0), RunE: func(command *cobra.Command, _ []string) error {
		ctx, cancel, err := a.operationContext(command.Context())
		if err != nil {
			return err
		}
		defer cancel()
		inventory := a.registry.Discover(ctx)
		data := struct {
			deps.Status
			Engines []engine.EngineInfo `json:"engines"`
			Paths   []engine.Path       `json:"paths"`
		}{builtinStatus(), inventory.Engines, inventory.Paths()}
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "deps status", Data: data})
		}
		_, _ = fmt.Fprintf(a.out, "Platform: %s\n%s\nAvailable directed routes: %d\n", data.Platform, data.Guidance, len(data.Paths))
		return nil
	}})
	return parent
}

func (a *App) versionCommand() *cobra.Command {
	return &cobra.Command{Use: "version", Short: "Print the File2X product version", Args: exactArgs(0), RunE: func(_ *cobra.Command, _ []string) error {
		if a.json {
			return a.writeJSON(envelope{OK: true, Command: "version", Data: versionData{Version: a.build.PublicVersion}})
		}
		_, _ = fmt.Fprintf(a.out, "file2x version %s\n", a.build.PublicVersion)
		return nil
	}}
}

func (a *App) writeJSON(value any) error {
	encoder := json.NewEncoder(a.out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func exactArgs(count int) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != count {
			return apperr.New(apperr.KindInvalidInput, fmt.Sprintf("expected %d argument(s), got %d", count, len(args)))
		}
		return nil
	}
}
func minArgs(count int) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) < count {
			return apperr.New(apperr.KindInvalidInput, fmt.Sprintf("expected at least %d argument(s)", count))
		}
		return nil
	}
}

func commandName(args []string) string {
	if len(args) == 0 {
		return "file2x"
	}
	if _, err := media.ParseFormat(args[0]); err == nil {
		return "convert"
	}
	names := []string{}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		names = append(names, arg)
		if len(names) == 2 && (names[0] == "deps" || names[0] == "config") {
			break
		}
		if names[0] != "deps" && names[0] != "config" {
			break
		}
	}
	return strings.Join(names, " ")
}
func joinFormats(values []media.Format) string {
	stringsList := make([]string, len(values))
	for i, value := range values {
		stringsList[i] = string(value)
	}
	sort.Strings(stringsList)
	if len(stringsList) == 0 {
		return "none"
	}
	return strings.Join(stringsList, ", ")
}
func samePath(first, second string) bool {
	firstAbs, _ := filepath.Abs(first)
	secondAbs, _ := filepath.Abs(second)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(firstAbs, secondAbs)
	}
	return firstAbs == secondAbs
}
