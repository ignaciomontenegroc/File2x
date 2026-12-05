package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type muPDFAdapter struct {
	runner processx.Runner
	info   EngineInfo
}

func (a *muPDFAdapter) Name() string { return MuPDF }

func (a *muPDFAdapter) Probe(ctx context.Context, path string, detected media.Format, _ ProbeOptions) (ProbeInfo, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidInput, "cannot read input", err)
	}
	switch detected {
	case media.PDF:
		result, runErr := a.runner.Run(ctx, nil, a.info.Path, "show", path,
			"trailer/Root/Pages/Count",
			"trailer/Root/Names",
			"trailer/Root/OpenAction",
			"trailer/Root/AA",
			"trailer/Root/AcroForm",
		)
		if runErr != nil {
			return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidPDF, "MuPDF PDF validation failed", runErr)
		}
		combined := result.Stdout + "\n" + result.Stderr
		pages, parseErr := parseFirstPositiveInteger(combined)
		if parseErr != nil {
			return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidPDF, "MuPDF returned an invalid or empty page tree", parseErr)
		}
		if token := unsafePDFToken(combined); token != "" {
			return ProbeInfo{}, apperr.New(apperr.KindInvalidPDF, "PDF contains unsafe active content: "+token)
		}
		return ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Items: pages, Pages: pages}, nil
	case media.PNG:
		f, openErr := os.Open(path)
		if openErr != nil {
			return ProbeInfo{}, apperr.Wrap(apperr.KindOutputValidation, "cannot open rendered PNG", openErr)
		}
		defer f.Close()
		config, _, decodeErr := image.DecodeConfig(io.LimitReader(f, 16<<20))
		if decodeErr != nil || config.Width <= 0 || config.Height <= 0 {
			return ProbeInfo{}, apperr.Wrap(apperr.KindOutputValidation, "rendered PNG is invalid", decodeErr)
		}
		return ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Width: config.Width, Height: config.Height, Items: 1}, nil
	case media.SVG:
		detection, detectErr := media.Detect(path)
		if detectErr != nil || detection.Format != media.SVG || len(detection.SecurityRisks) > 0 {
			return ProbeInfo{}, apperr.Wrap(apperr.KindOutputValidation, "rendered SVG is invalid or unsafe", detectErr)
		}
		return ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Items: 1}, nil
	default:
		return ProbeInfo{}, apperr.New(apperr.KindUnsupported, fmt.Sprintf("MuPDF cannot probe %s", detected))
	}
}

func unsafePDFToken(value string) string {
	for _, token := range []string{"/JavaScript", "/JS", "/Launch", "/OpenAction", "/AA", "/EmbeddedFiles", "/RichMedia", "/SubmitForm", "/ImportData"} {
		if strings.Contains(value, token) {
			return token
		}
	}
	return ""
}

func (a *muPDFAdapter) Convert(ctx context.Context, input, output string, _, target media.Format, options ConversionOptions) error {
	if target != media.PNG && target != media.SVG {
		return apperr.New(apperr.KindUnsupported, fmt.Sprintf("MuPDF does not directly emit %s", target))
	}
	page := options.Selection
	if page <= 0 {
		page = 1
	}
	if !filepath.IsAbs(output) {
		return apperr.New(apperr.KindInternal, "MuPDF output path must be absolute so the disk cap can be enforced")
	}
	outputArg := output
	executable := a.info.Path
	spec := processx.Spec{
		MaxOutputBytes: 64 << 10,
		WatchDir:       filepath.Dir(output),
		MaxDiskBytes:   maxMuPDFDiskBytes,
	}
	if target == media.SVG {
		// MuPDF versions differ on whether SVG filenames get an implicit page suffix.
		outputArg = "page-%d.svg"
		spec.Dir = spec.WatchDir
		var err error
		if input, err = filepath.Abs(input); err != nil {
			return apperr.Wrap(apperr.KindInvalidInput, "cannot resolve MuPDF input path", err)
		}
		if filepath.Base(executable) != executable && !filepath.IsAbs(executable) {
			if executable, err = filepath.Abs(executable); err != nil {
				return apperr.Wrap(apperr.KindInternal, "cannot resolve MuPDF executable path", err)
			}
		}
	}
	args := []string{"draw", "-q", "-m", "536870912", "-L", "-F", string(target), "-o", outputArg}
	if target == media.PNG {
		density := options.Density
		if density <= 0 {
			density = 144
		}
		if density < 36 || density > 1200 {
			return apperr.New(apperr.KindInvalidInput, "MuPDF density must be between 36 and 1200 DPI")
		}
		limitWidth, limitHeight, limitErr := muPDFRasterLimits(options.Width, options.Height)
		if limitErr != nil {
			return limitErr
		}
		// With -r set, MuPDF treats -w and -h as maxima and scales a larger page down.
		args = append(args, "-r", strconv.Itoa(density), "-w", strconv.Itoa(limitWidth), "-h", strconv.Itoa(limitHeight))
	}
	args = append(args, input, strconv.Itoa(page))
	specRunner, ok := a.runner.(processx.SpecRunner)
	if !ok {
		return apperr.New(apperr.KindContainment, "process runner cannot enforce the MuPDF disk cap")
	}
	reportProgress(options.Progress, 0)
	if _, err := specRunner.RunSpec(ctx, spec, executable, args...); err != nil {
		var limitErr *processx.LimitError
		if errors.As(err, &limitErr) {
			return apperr.Wrap(apperr.KindLimitExceeded, "MuPDF output exceeded the disk cap", err)
		}
		return classifyEngineError(MuPDF, "PDF rendering failed", err)
	}
	if target == media.SVG {
		generated := filepath.Join(spec.Dir, fmt.Sprintf(outputArg, page))
		if err := os.Rename(generated, output); err != nil {
			return apperr.Wrap(apperr.KindOutputValidation, "cannot collect rendered SVG page", err)
		}
	}
	reportProgress(options.Progress, 1)
	return nil
}

func parseFirstPositiveInteger(value string) (int, error) {
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.FieldsFunc(line, func(r rune) bool { return r < '0' || r > '9' })
		for index := len(fields) - 1; index >= 0; index-- {
			parsed, err := strconv.Atoi(fields[index])
			if err == nil && parsed > 0 {
				return parsed, nil
			}
		}
		break
	}
	return 0, fmt.Errorf("no positive integer in %q", strings.TrimSpace(value))
}

const (
	maxMuPDFDimension               = 8192
	maxMuPDFPixels            int64 = 32 << 20
	maxLibreOfficeOutputBytes int64 = 1 << 30
)

var (
	maxMuPDFDiskBytes       int64 = 1 << 30
	maxLibreOfficeDiskBytes int64 = 1536 << 20
)

func muPDFRasterLimits(width, height int) (int, int, error) {
	if width < 0 || height < 0 {
		return 0, 0, apperr.New(apperr.KindInvalidInput, "MuPDF width and height must be non-negative")
	}
	if width > maxMuPDFDimension || height > maxMuPDFDimension {
		return 0, 0, apperr.New(apperr.KindLimitExceeded, fmt.Sprintf("MuPDF raster dimensions exceed the %d pixel side cap", maxMuPDFDimension))
	}
	if width > 0 && height > 0 && int64(width)*int64(height) > maxMuPDFPixels {
		return 0, 0, apperr.New(apperr.KindLimitExceeded, fmt.Sprintf("MuPDF raster size exceeds the %d pixel cap", maxMuPDFPixels))
	}
	limitWidth, limitHeight := width, height
	if limitWidth == 0 {
		limitWidth = maxMuPDFDimension
	}
	if limitHeight == 0 {
		limitHeight = maxMuPDFDimension
	}
	if int64(limitWidth)*int64(limitHeight) > maxMuPDFPixels {
		switch {
		case width == 0 && height == 0:
			side := int(math.Sqrt(float64(maxMuPDFPixels)))
			limitWidth, limitHeight = side, side
		case width == 0:
			limitWidth = int(maxMuPDFPixels / int64(limitHeight))
		default:
			limitHeight = int(maxMuPDFPixels / int64(limitWidth))
		}
	}
	if limitWidth < 1 || limitHeight < 1 || int64(limitWidth)*int64(limitHeight) > maxMuPDFPixels {
		return 0, 0, apperr.New(apperr.KindLimitExceeded, fmt.Sprintf("MuPDF raster size exceeds the %d pixel cap", maxMuPDFPixels))
	}
	return limitWidth, limitHeight, nil
}

type libreOfficeAdapter struct {
	runner processx.Runner
	info   EngineInfo
}

func (a *libreOfficeAdapter) Name() string { return LibreOffice }

func (a *libreOfficeAdapter) Probe(_ context.Context, path string, detected media.Format, _ ProbeOptions) (ProbeInfo, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidInput, "cannot read Office input", err)
	}
	return ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Items: 1}, nil
}

func (a *libreOfficeAdapter) Convert(ctx context.Context, input, output string, source, target media.Format, options ConversionOptions) error {
	if target != media.PDF {
		return apperr.New(apperr.KindUnsupported, "LibreOffice adapter only emits PDF")
	}
	// Mode 0700 on Unix. On Windows, MkdirTemp applies an owner-only inheritable DACL.
	workDir, err := fsguard.MkdirTemp(filepath.Dir(output), ".file2x-libreoffice-")
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create isolated LibreOffice directory", err)
	}
	defer os.RemoveAll(workDir)
	profileDir := filepath.Join(workDir, "profile")
	outDir := filepath.Join(workDir, "output")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create isolated LibreOffice profile", err)
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create LibreOffice output directory", err)
	}
	filter := officePDFFilter(source)
	if filter == "" {
		return apperr.New(apperr.KindUnsupported, fmt.Sprintf("LibreOffice PDF filter is not declared for %s", source))
	}
	args := []string{
		"-env:UserInstallation=" + fileURI(profileDir),
		"--headless", "--nologo", "--nodefault", "--nofirststartwizard", "--norestore", "--nolockcheck",
		"--convert-to", "pdf:" + filter, "--outdir", outDir, input,
	}
	reportProgress(options.Progress, 0)
	spec := processx.Spec{
		Env:            []string{"SAL_DISABLE_OPENCL=1"},
		MaxOutputBytes: 64 << 10,
		WatchDir:       workDir,
		MaxDiskBytes:   maxLibreOfficeDiskBytes,
	}
	var runErr error
	if specRunner, ok := a.runner.(processx.SpecRunner); ok {
		_, runErr = specRunner.RunSpec(ctx, spec, a.info.Path, args...)
	} else {
		_, runErr = a.runner.Run(ctx, spec.Env, a.info.Path, args...)
	}
	if runErr != nil {
		var limitErr *processx.LimitError
		if errors.As(runErr, &limitErr) {
			return apperr.Wrap(apperr.KindLimitExceeded, "LibreOffice output exceeded the disk cap", runErr)
		}
		return classifyEngineError(LibreOffice, "Office-to-PDF conversion failed", runErr)
	}
	generated := filepath.Join(outDir, strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))+".pdf")
	stat, err := os.Stat(generated)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return apperr.Wrap(apperr.KindEngine, "LibreOffice did not produce the expected PDF", err)
	}
	if stat.Size() > maxLibreOfficeOutputBytes {
		return apperr.New(apperr.KindLimitExceeded, "LibreOffice PDF exceeds the 1 GiB output cap")
	}
	if err := os.Rename(generated, output); err != nil {
		return apperr.Wrap(apperr.KindEngine, "cannot collect LibreOffice PDF", err)
	}
	reportProgress(options.Progress, 1)
	return nil
}

func officePDFFilter(source media.Format) string {
	switch source.Kind() {
	case media.KindDocument:
		return "writer_pdf_Export"
	case media.KindSpreadsheet:
		return "calc_pdf_Export"
	case media.KindPresentation:
		return "impress_pdf_Export"
	default:
		return ""
	}
}

func fileURI(path string) string {
	clean := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	return (&url.URL{Scheme: "file", Path: clean}).String()
}

type routeAdapter struct {
	runner processx.Runner
	route  Route
	infos  map[string]EngineInfo
}

func (a *routeAdapter) Name() string { return a.route.EngineName() }

func (a *routeAdapter) Probe(ctx context.Context, path string, detected media.Format, options ProbeOptions) (ProbeInfo, error) {
	if detected == a.route.To && len(a.route.Validators) > 0 {
		return a.adapter(RouteStep{Engine: a.route.Validators[0]}).Probe(ctx, path, detected, options)
	}
	if detected == a.route.From {
		return a.adapter(a.route.Steps[0]).Probe(ctx, path, detected, options)
	}
	last := a.route.Steps[len(a.route.Steps)-1]
	return a.adapter(last).Probe(ctx, path, detected, options)
}

func (a *routeAdapter) Convert(ctx context.Context, input, output string, source, target media.Format, options ConversionOptions) error {
	current := input
	for index, step := range a.route.Steps {
		next := output
		if index < len(a.route.Steps)-1 {
			temp, err := os.CreateTemp(filepath.Dir(output), ".file2x-step-*."+string(step.To))
			if err != nil {
				return apperr.Wrap(apperr.KindInternal, "cannot reserve route intermediate", err)
			}
			next = temp.Name()
			if err := temp.Close(); err != nil {
				_ = os.Remove(next)
				return apperr.Wrap(apperr.KindInternal, "cannot close route intermediate", err)
			}
			_ = os.Remove(next)
			defer os.Remove(next)
		}
		stepOptions := options
		base := float64(index) / float64(len(a.route.Steps))
		span := 1 / float64(len(a.route.Steps))
		stepOptions.Progress = func(fraction float64) { reportProgress(options.Progress, base+fraction*span) }
		if err := a.adapter(step).Convert(ctx, current, next, step.From, step.To, stepOptions); err != nil {
			return err
		}
		current = next
	}
	return nil
}

func (a *routeAdapter) adapter(step RouteStep) Adapter {
	info := a.infos[step.Engine].forStep(step)
	switch step.Engine {
	case ImageMagick:
		return &imageMagickAdapter{runner: a.runner, info: info}
	case FFmpeg:
		return &ffmpegAdapter{runner: a.runner, info: info}
	case MuPDF:
		return &muPDFAdapter{runner: a.runner, info: info}
	case LibreOffice:
		return &libreOfficeAdapter{runner: a.runner, info: info}
	case Calibre:
		return &calibreAdapter{runner: a.runner, info: info}
	default:
		return nil
	}
}
