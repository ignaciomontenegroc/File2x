package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

const (
	maxCalibreOutputBytes   int64 = 1 << 30
	maxCalibreTempDiskBytes int64 = 1536 << 20
	maxCalibreLogBytes            = 64 << 10
	maxCalibreRuntime             = 5 * time.Minute
)

var calibreSlots = make(chan struct{}, 2)

type calibreAdapter struct {
	runner processx.Runner
	info   EngineInfo
}

func (a *calibreAdapter) Name() string { return Calibre }

func (a *calibreAdapter) Probe(_ context.Context, filePath string, detected media.Format, options ProbeOptions) (ProbeInfo, error) {
	if detected != media.EPUB {
		return ProbeInfo{}, apperr.New(apperr.KindUnsupportedEPUB, "Calibre EPUB adapter probes EPUB input only")
	}
	if _, err := media.PreflightEPUBWithOptions(filePath, media.EPUBPreflightOptions{AllowExternalHyperlinks: options.AllowExternalHyperlinks, Hyperlinks: options.EPUBHyperlinks}); err != nil {
		return ProbeInfo{}, mapEPUBError(err)
	}
	stat, err := os.Stat(filePath)
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindUnsupportedEPUB, "cannot stat EPUB input", err)
	}
	return ProbeInfo{Format: media.EPUB, Kind: media.KindDocument, Size: stat.Size(), Items: 1}, nil
}

func (a *calibreAdapter) Convert(ctx context.Context, input, output string, source, target media.Format, options ConversionOptions) error {
	if source != media.EPUB || target != media.PDF {
		return apperr.New(apperr.KindUnsupported, "Calibre adapter supports EPUB to PDF only")
	}
	if options.HighAssurance {
		return apperr.New(apperr.KindContainment, "high-assurance EPUB conversion requires OS-enforced filesystem and network containment, which this transaction runner does not provide")
	}
	if a.info.Trust != "verified" || !a.info.Managed {
		return apperr.New(apperr.KindCalibreUntrusted, "Calibre conversion requires a verified managed receipt")
	}
	specRunner, ok := a.runner.(processx.SpecRunner)
	if !ok {
		return apperr.New(apperr.KindContainment, "process runner cannot enforce the EPUB transaction policy")
	}
	select {
	case calibreSlots <- struct{}{}:
		defer func() { <-calibreSlots }()
	case <-ctx.Done():
		return apperr.Wrap(apperr.KindTimeout, "waiting for bounded Calibre concurrency", ctx.Err())
	}
	// Mode 0700 on Unix. On Windows, MkdirTemp applies an owner-only inheritable DACL.
	transaction, err := fsguard.MkdirTemp(filepath.Dir(output), ".file2x-calibre-")
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create Calibre transaction directory", err)
	}
	defer os.RemoveAll(transaction)
	dirs := map[string]string{}
	for _, name := range []string{"input", "output", "config", "cache", "temp", "home"} {
		dirs[name] = filepath.Join(transaction, name)
		if err := os.Mkdir(dirs[name], 0o700); err != nil {
			return apperr.Wrap(apperr.KindInternal, "cannot create isolated Calibre "+name+" directory", err)
		}
	}
	transactionInput := filepath.Join(dirs["input"], "book.epub")
	transactionOutput := filepath.Join(dirs["output"], "book.pdf")
	if err := copyRegularBounded(input, transactionInput, media.MaxEPUBInputBytes); err != nil {
		return err
	}
	if _, err := media.PreflightEPUBWithOptions(transactionInput, media.EPUBPreflightOptions{AllowExternalHyperlinks: options.AllowExternalHyperlinks, Hyperlinks: options.EPUBHyperlinks}); err != nil {
		return mapEPUBError(err)
	}
	env := calibreEnvironment(transaction, dirs)
	runCtx, cancel := context.WithTimeout(ctx, maxCalibreRuntime)
	defer cancel()
	_, err = specRunner.RunSpec(runCtx, processx.Spec{
		Dir: transaction, Env: env, ReplaceEnv: true, MaxOutputBytes: maxCalibreLogBytes,
		WatchDir: transaction, MaxDiskBytes: maxCalibreTempDiskBytes,
		Redact: []string{transaction, input, output},
	}, a.info.Path, transactionInput, transactionOutput)
	if err != nil {
		var limitErr *processx.LimitError
		switch {
		case errors.As(err, &limitErr):
			return apperr.Wrap(apperr.KindLimitExceeded, "Calibre transaction exceeded a resource limit", err)
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			return apperr.Wrap(apperr.KindTimeout, "Calibre conversion timed out or was canceled", err)
		default:
			return &apperr.Error{Kind: apperr.KindConverterFailure, Engine: Calibre, Message: "EPUB-to-PDF converter failed with bounded diagnostic tail", Cause: err}
		}
	}
	if err := validateCalibreOutput(transactionOutput, maxCalibreOutputBytes); err != nil {
		return err
	}
	if err := os.Rename(transactionOutput, output); err != nil {
		return apperr.Wrap(apperr.KindConverterFailure, "cannot collect Calibre PDF from the transaction", err)
	}
	reportProgress(options.Progress, 1)
	return nil
}

func validateCalibreOutput(filePath string, maximum int64) error {
	stat, err := os.Lstat(filePath)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return apperr.Wrap(apperr.KindInvalidPDF, "Calibre output must be a nonempty regular PDF", err)
	}
	if stat.Size() > maximum {
		return apperr.New(apperr.KindLimitExceeded, fmt.Sprintf("Calibre PDF output exceeds the %d byte limit", maximum))
	}
	file, err := os.Open(filePath)
	if err != nil {
		return apperr.Wrap(apperr.KindInvalidPDF, "cannot open Calibre PDF output", err)
	}
	header := make([]byte, 5)
	_, readErr := io.ReadFull(file, header)
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || string(header) != "%PDF-" {
		if readErr == nil {
			readErr = closeErr
		}
		return apperr.Wrap(apperr.KindInvalidPDF, "Calibre output does not start with %PDF-", readErr)
	}
	return nil
}

func calibreEnvironment(transaction string, dirs map[string]string) []string {
	env := []string{
		"CALIBRE_CONFIG_DIRECTORY=" + dirs["config"],
		"CALIBRE_CACHE_DIRECTORY=" + dirs["cache"],
		"CALIBRE_TEMP_DIR=" + dirs["temp"],
		"CALIBRE_ALLOW_PYTHON_TEMPLATES=0",
		"CALIBRE_NO_DEFAULT_PROGRAMS=1",
		"HOME=" + dirs["home"],
		"USERPROFILE=" + dirs["home"],
		"TMP=" + dirs["temp"],
		"TEMP=" + dirs["temp"],
		"TMPDIR=" + dirs["temp"],
		"XDG_CONFIG_HOME=" + dirs["config"],
		"XDG_CACHE_HOME=" + dirs["cache"],
		"XDG_DATA_HOME=" + dirs["home"],
		"PATH=" + dirs["home"],
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
		"TZ=UTC",
		"FILE2X_TRANSACTION=" + transaction,
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"SystemRoot", "WINDIR"} {
			if value := os.Getenv(name); value != "" {
				env = append(env, name+"="+value)
			}
		}
	}
	return env
}

func copyRegularBounded(sourcePath, destinationPath string, maximum int64) error {
	before, err := os.Lstat(sourcePath)
	if err != nil || !before.Mode().IsRegular() || before.Size() > maximum {
		return apperr.Wrap(apperr.KindLimitExceeded, "EPUB source is not a bounded regular file", err)
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return apperr.Wrap(apperr.KindUnsupportedEPUB, "cannot open EPUB source", err)
	}
	defer source.Close()
	after, err := source.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return apperr.Wrap(apperr.KindUnsafeEPUB, "EPUB source changed or became unsafe before copying", err)
	}
	destination, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create transaction EPUB copy", err)
	}
	written, copyErr := io.Copy(destination, io.LimitReader(source, maximum+1))
	closeErr := destination.Close()
	if copyErr != nil || closeErr != nil || written != before.Size() || written > maximum {
		_ = os.Remove(destinationPath)
		if copyErr == nil {
			copyErr = closeErr
		}
		return apperr.Wrap(apperr.KindLimitExceeded, "EPUB source copy exceeded its bound or changed while copying", copyErr)
	}
	return nil
}

func mapEPUBError(err error) error {
	message := strings.TrimSpace(err.Error())
	switch media.EPUBErrorCodeOf(err) {
	case media.EPUBUnsafe:
		return apperr.Wrap(apperr.KindUnsafeEPUB, message, err)
	case media.EPUBDRM:
		return apperr.Wrap(apperr.KindEPUBDRM, message, err)
	case media.EPUBLimit:
		return apperr.Wrap(apperr.KindLimitExceeded, message, err)
	default:
		return apperr.Wrap(apperr.KindUnsupportedEPUB, message, err)
	}
}
