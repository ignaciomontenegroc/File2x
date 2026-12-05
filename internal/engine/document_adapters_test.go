package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func TestMuPDFArgumentsCarryPageAndRasterBounds(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input folder.pdf")
	output := filepath.Join(dir, "output folder.png")
	runner := &recordingRunner{}
	adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: "mutool"}}
	if err := adapter.Convert(context.Background(), input, output, media.PDF, media.PNG, ConversionOptions{Selection: 3, Density: 200, Width: 1600, Height: 1200}); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"-m", "536870912"}, {"-r", "200"}, {"-w", "1600"}, {"-h", "1200"}} {
		if !containsAdjacent(runner.args, pair[0], pair[1]) {
			t.Fatalf("missing %q %q from %#v", pair[0], pair[1], runner.args)
		}
	}
	if !slices.Contains(runner.args, input) || runner.args[len(runner.args)-1] != "3" {
		t.Fatalf("input or page was not preserved as a literal argument: %#v", runner.args)
	}
	if runner.spec.WatchDir != dir || runner.spec.MaxDiskBytes != maxMuPDFDiskBytes || runner.specCalls != 1 {
		t.Fatalf("MuPDF disk cap was not applied: %+v calls=%d", runner.spec, runner.specCalls)
	}

	svg := filepath.Join(dir, "page.svg")
	svgRunner := &muPDFSVGRecordingRunner{}
	adapter.runner = svgRunner
	if err := adapter.Convert(context.Background(), input, svg, media.PDF, media.SVG, ConversionOptions{Selection: 2}); err != nil {
		t.Fatal(err)
	}
	if containsAdjacent(svgRunner.args, "-w", "1600") || slices.Contains(svgRunner.args, "-h") {
		t.Fatalf("SVG rendering forced raster dimensions: %#v", svgRunner.args)
	}
	if svgRunner.spec.WatchDir != dir || svgRunner.spec.MaxDiskBytes != maxMuPDFDiskBytes {
		t.Fatalf("SVG rendering omitted the disk cap: %+v", svgRunner.spec)
	}
	if svgRunner.spec.Dir != dir || !containsAdjacent(svgRunner.args, "-o", "page-%d.svg") || svgRunner.args[len(svgRunner.args)-1] != "2" {
		t.Fatalf("SVG rendering did not ask for page 2 in the staging directory: %+v %#v", svgRunner.spec, svgRunner.args)
	}
	if data, err := os.ReadFile(svg); err != nil || string(data) != "<svg/>" {
		t.Fatalf("SVG output at the requested name = %q, %v", data, err)
	}
}

type muPDFSVGRecordingRunner struct{ recordingRunner }

func (r *muPDFSVGRecordingRunner) RunSpec(ctx context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	result, err := r.recordingRunner.RunSpec(ctx, spec, executable, args...)
	if err != nil {
		return result, err
	}
	return result, os.WriteFile(filepath.Join(spec.Dir, "page-2.svg"), []byte("<svg/>"), 0o600)
}

func TestMuPDFRasterLimitsCapDimensionsAndPixels(t *testing.T) {
	side, sideHeight, err := muPDFRasterLimits(0, 0)
	if err != nil || side != sideHeight || int64(side)*int64(sideHeight) > maxMuPDFPixels || side > maxMuPDFDimension {
		t.Fatalf("unspecified raster limits = %d x %d, err=%v", side, sideHeight, err)
	}
	width, height, err := muPDFRasterLimits(8000, 0)
	if err != nil || width != 8000 || height != int(maxMuPDFPixels/8000) || int64(width)*int64(height) > maxMuPDFPixels {
		t.Fatalf("partial raster limits = %d x %d, err=%v", width, height, err)
	}
	if _, _, err := muPDFRasterLimits(8000, 8000); apperr.KindOf(err) != apperr.KindLimitExceeded {
		t.Fatalf("8000x8000 raster was accepted: %v", err)
	}
	if _, _, err := muPDFRasterLimits(maxMuPDFDimension+1, 100); apperr.KindOf(err) != apperr.KindLimitExceeded {
		t.Fatalf("oversized side was accepted: %v", err)
	}
	dir := t.TempDir()
	runner := &recordingRunner{}
	adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: "mutool"}}
	err = adapter.Convert(context.Background(), filepath.Join(dir, "in.pdf"), filepath.Join(dir, "out.png"), media.PDF, media.PNG, ConversionOptions{Width: 8000, Height: 8000})
	if apperr.KindOf(err) != apperr.KindLimitExceeded || runner.specCalls != 0 {
		t.Fatalf("oversized render launched MuPDF: %v calls=%d", err, runner.specCalls)
	}
	if err := adapter.Convert(context.Background(), filepath.Join(dir, "in.pdf"), "relative.png", media.PDF, media.PNG, ConversionOptions{}); err == nil {
		t.Fatal("relative MuPDF output was accepted")
	}
	plain := &muPDFAdapter{runner: runOnlyRunner{}, info: EngineInfo{Path: "mutool"}}
	if err := plain.Convert(context.Background(), filepath.Join(dir, "in.pdf"), filepath.Join(dir, "out.png"), media.PDF, media.PNG, ConversionOptions{}); apperr.KindOf(err) != apperr.KindContainment {
		t.Fatalf("runner without a disk cap was accepted: %v", err)
	}
	if err := adapter.Convert(context.Background(), filepath.Join(dir, "in.pdf"), filepath.Join(dir, "default.png"), media.PDF, media.PNG, ConversionOptions{}); err != nil {
		t.Fatal(err)
	}
	if !containsAdjacent(runner.args, "-w", strconv.Itoa(side)) || !containsAdjacent(runner.args, "-h", strconv.Itoa(sideHeight)) {
		t.Fatalf("default raster ceilings were not applied: %#v", runner.args)
	}
}

func TestMuPDFProbeParsesPageCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{result: processx.Result{Stdout: "5\nnull\nnull\nnull\nnull\n"}}
	adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: "mutool"}}
	probe, err := adapter.Probe(context.Background(), path, media.PDF, ProbeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if probe.Pages != 5 || probe.Items != 5 {
		t.Fatalf("unexpected page probe: %+v", probe)
	}
	if runner.calls != 1 {
		t.Fatalf("PDF validation launched MuPDF %d times, want 1", runner.calls)
	}
	for _, path := range []string{"trailer/Root/Pages/Count", "trailer/Root/Names", "trailer/Root/OpenAction", "trailer/Root/AA", "trailer/Root/AcroForm"} {
		if !slices.Contains(runner.args, path) {
			t.Fatalf("combined PDF validation omitted %s: %#v", path, runner.args)
		}
	}
}

func TestMuPDFProbeRejectsZeroPagePDF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{result: processx.Result{Stdout: "0"}}
	adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: "mutool"}}
	if _, err := adapter.Probe(context.Background(), path, media.PDF, ProbeOptions{}); apperr.KindOf(err) != apperr.KindInvalidPDF {
		t.Fatalf("zero-page PDF was accepted: %v", err)
	}
}

func TestMuPDFProbeRejectsUnsafeActiveContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &sequenceRunner{results: []processx.Result{{Stdout: "1\n<< /JavaScript 4 0 R >>\nnull\nnull\nnull\n"}}}
	adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: "mutool"}}
	if _, err := adapter.Probe(context.Background(), path, media.PDF, ProbeOptions{}); err == nil || !strings.Contains(err.Error(), "/JavaScript") {
		t.Fatalf("unsafe PDF active content was accepted: %v", err)
	}
	if runner.calls != 1 {
		t.Fatalf("unsafe PDF validation launched MuPDF %d times, want 1", runner.calls)
	}
}

func TestLibreOfficeUsesIsolatedProfileAndDeclaredFilter(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "proposal with spaces.docx")
	output := filepath.Join(dir, "proposal.pdf")
	if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &libreOfficeRecordingRunner{}
	adapter := &libreOfficeAdapter{runner: runner, info: EngineInfo{Path: "soffice"}}
	if err := adapter.Convert(context.Background(), input, output, media.DOCX, media.PDF, ConversionOptions{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(runner.args, "--headless") || !containsAdjacent(runner.args, "--convert-to", "pdf:writer_pdf_Export") {
		t.Fatalf("missing headless PDF conversion arguments: %#v", runner.args)
	}
	profileFound := false
	for _, arg := range runner.args {
		if strings.HasPrefix(arg, "-env:UserInstallation=file:") && strings.Contains(arg, "profile") {
			profileFound = true
		}
	}
	if !profileFound {
		t.Fatalf("isolated profile argument missing: %#v", runner.args)
	}
	if runner.spec.WatchDir == "" || runner.spec.MaxDiskBytes != maxLibreOfficeDiskBytes {
		t.Fatalf("LibreOffice disk cap was not applied: %+v", runner.spec)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("expected collected PDF: %v", err)
	}
}

type libreOfficeRecordingRunner struct {
	args []string
	spec processx.Spec
}

type sequenceRunner struct {
	results []processx.Result
	calls   int
}

func (r *sequenceRunner) Run(_ context.Context, _ []string, _ string, _ ...string) (processx.Result, error) {
	if r.calls >= len(r.results) {
		return processx.Result{}, nil
	}
	result := r.results[r.calls]
	r.calls++
	return result, nil
}

func (r *libreOfficeRecordingRunner) RunSpec(_ context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	r.spec = spec
	return r.Run(context.Background(), spec.Env, executable, args...)
}

func (r *libreOfficeRecordingRunner) Run(_ context.Context, _ []string, _ string, args ...string) (processx.Result, error) {
	r.args = append([]string(nil), args...)
	for index, arg := range args {
		if arg == "--outdir" && index+2 < len(args) {
			outDir := args[index+1]
			input := args[len(args)-1]
			generated := filepath.Join(outDir, strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))+".pdf")
			return processx.Result{}, os.WriteFile(generated, []byte("%PDF-1.7\n"), 0o600)
		}
	}
	return processx.Result{}, nil
}
