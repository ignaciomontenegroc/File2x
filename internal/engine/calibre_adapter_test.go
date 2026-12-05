package engine

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type calibreSpecRunner struct {
	calls       int
	spec        processx.Spec
	args        []string
	executable  string
	fail        error
	invalidPDF  bool
	transaction string
}

func TestCalibreGranularEPUBPolicyOnProbeAndTransaction(t *testing.T) {
	input := filepath.Join(t.TempDir(), "links.epub")
	writeEngineEPUBWithChapter(t, input, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`)
	runner := &calibreSpecRunner{}
	adapter := &calibreAdapter{runner: runner, info: EngineInfo{Path: "ebook-convert", Managed: true, Trust: "verified"}}
	if _, err := adapter.Probe(context.Background(), input, media.EPUB, ProbeOptions{EPUBHyperlinks: &media.OfficeLinkPolicy{AllowHTTPS: true}}); err != nil {
		t.Fatalf("probe did not propagate HTTPS permission: %v", err)
	}
	for _, policy := range []*media.OfficeLinkPolicy{{}, {AllowHTTP: true}, {AllowMailto: true}} {
		_, err := adapter.Probe(context.Background(), input, media.EPUB, ProbeOptions{AllowExternalHyperlinks: true, EPUBHyperlinks: policy})
		if apperr.KindOf(err) != apperr.KindUnsafeEPUB || !strings.Contains(err.Error(), "epub.allow-https-hyperlinks") {
			t.Fatalf("probe did not enforce per-scheme override: %v", err)
		}
		err = adapter.Convert(context.Background(), input, filepath.Join(t.TempDir(), "output.pdf"), media.EPUB, media.PDF, ConversionOptions{AllowExternalHyperlinks: true, EPUBHyperlinks: policy})
		if apperr.KindOf(err) != apperr.KindUnsafeEPUB || runner.calls != 0 {
			t.Fatalf("transaction did not reject before launch: %v calls=%d", err, runner.calls)
		}
	}
}

func (r *calibreSpecRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	return processx.Result{}, nil
}

func (r *calibreSpecRunner) RunSpec(_ context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	r.calls++
	r.spec = spec
	r.args = append([]string(nil), args...)
	r.executable = executable
	r.transaction = spec.Dir
	for _, name := range []string{"input", "output", "config", "cache", "temp", "home"} {
		stat, err := os.Stat(filepath.Join(spec.Dir, name))
		if err != nil || !stat.IsDir() {
			return processx.Result{}, errors.New("missing transaction directory " + name)
		}
	}
	if r.fail != nil {
		return processx.Result{}, r.fail
	}
	content := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	if r.invalidPDF {
		content = []byte("not a PDF")
	}
	return processx.Result{}, os.WriteFile(args[1], content, 0o600)
}

func TestCalibreUsesExactArgvReplacementEnvironmentAndTransaction(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "hostile name $(ignored).epub")
	output := filepath.Join(dir, "output.pdf")
	writeEngineEPUBWithChapter(t, input, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`)
	runner := &calibreSpecRunner{}
	adapter := &calibreAdapter{runner: runner, info: EngineInfo{Path: "trusted-ebook-convert", Managed: true, Trust: "verified"}}
	if err := adapter.Convert(context.Background(), input, output, media.EPUB, media.PDF, ConversionOptions{Method: MethodTranscode, Speed: SpeedQuality, Selection: 99, Density: 999, Width: 123, Height: 456, Preserve: true, AllowExternalHyperlinks: true}); err != nil {
		t.Fatal(err)
	}
	if runner.calls != 1 || runner.executable != "trusted-ebook-convert" || len(runner.args) != 2 {
		t.Fatalf("unexpected invocation: calls=%d executable=%q args=%#v", runner.calls, runner.executable, runner.args)
	}
	if runner.args[0] != filepath.Join(runner.spec.Dir, "input", "book.epub") || runner.args[1] != filepath.Join(runner.spec.Dir, "output", "book.pdf") || !runner.spec.ReplaceEnv || runner.spec.Dir == "" {
		t.Fatalf("transaction argv/spec mismatch: args=%#v spec=%+v", runner.args, runner.spec)
	}
	wantEnv := map[string]string{
		"CALIBRE_CONFIG_DIRECTORY":       filepath.Join(runner.spec.Dir, "config"),
		"CALIBRE_CACHE_DIRECTORY":        filepath.Join(runner.spec.Dir, "cache"),
		"CALIBRE_TEMP_DIR":               filepath.Join(runner.spec.Dir, "temp"),
		"CALIBRE_ALLOW_PYTHON_TEMPLATES": "0",
		"CALIBRE_NO_DEFAULT_PROGRAMS":    "1",
		"HOME":                           filepath.Join(runner.spec.Dir, "home"),
		"USERPROFILE":                    filepath.Join(runner.spec.Dir, "home"),
		"TMP":                            filepath.Join(runner.spec.Dir, "temp"),
		"TEMP":                           filepath.Join(runner.spec.Dir, "temp"),
		"TMPDIR":                         filepath.Join(runner.spec.Dir, "temp"),
		"XDG_CONFIG_HOME":                filepath.Join(runner.spec.Dir, "config"),
		"XDG_CACHE_HOME":                 filepath.Join(runner.spec.Dir, "cache"),
		"XDG_DATA_HOME":                  filepath.Join(runner.spec.Dir, "home"),
		"PATH":                           filepath.Join(runner.spec.Dir, "home"),
		"LANG":                           "C.UTF-8",
		"LC_ALL":                         "C.UTF-8",
		"TZ":                             "UTC",
		"FILE2X_TRANSACTION":             runner.spec.Dir,
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"SystemRoot", "WINDIR"} {
			if value := os.Getenv(name); value != "" {
				wantEnv[name] = value
			}
		}
	}
	gotEnv := map[string]string{}
	for _, assignment := range runner.spec.Env {
		name, value, ok := strings.Cut(assignment, "=")
		_, duplicate := gotEnv[name]
		if !ok || name == "" || duplicate {
			t.Fatalf("malformed or duplicate environment assignment %q", assignment)
		}
		gotEnv[name] = value
	}
	if len(gotEnv) != len(wantEnv) {
		t.Fatalf("replacement environment has unexpected variables: got=%#v want=%#v", gotEnv, wantEnv)
	}
	for name, value := range wantEnv {
		if gotEnv[name] != value {
			t.Fatalf("environment %s=%q, want %q; full env=%#v", name, gotEnv[name], value, gotEnv)
		}
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("PDF output not collected: %v", err)
	}
	if _, err := os.Stat(runner.transaction); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Calibre transaction was not cleaned")
	}
}

func TestCalibrePreflightFailureNeverLaunchesAndPreservesSource(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "bad.epub")
	original := []byte("not a zip")
	if err := os.WriteFile(input, original, 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &calibreSpecRunner{}
	adapter := &calibreAdapter{runner: runner, info: EngineInfo{Path: "ebook-convert", Managed: true, Trust: "verified"}}
	err := adapter.Convert(context.Background(), input, filepath.Join(dir, "output.pdf"), media.EPUB, media.PDF, ConversionOptions{})
	if apperr.KindOf(err) != apperr.KindUnsupportedEPUB || runner.calls != 0 {
		t.Fatalf("preflight should reject without launch: err=%v calls=%d", err, runner.calls)
	}
	after, _ := os.ReadFile(input)
	if !slices.Equal(after, original) {
		t.Fatal("failed conversion changed the source EPUB")
	}
}

func TestCalibreFailureAndInvalidPDFCleanTransaction(t *testing.T) {
	for _, test := range []struct {
		name string
		run  *calibreSpecRunner
		kind apperr.Kind
	}{
		{name: "converter", run: &calibreSpecRunner{fail: errors.New("private path diagnostic")}, kind: apperr.KindConverterFailure},
		{name: "invalid PDF", run: &calibreSpecRunner{invalidPDF: true}, kind: apperr.KindInvalidPDF},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "book.epub")
			output := filepath.Join(dir, "book.pdf")
			writeEngineEPUB(t, input)
			adapter := &calibreAdapter{runner: test.run, info: EngineInfo{Path: "ebook-convert", Managed: true, Trust: "verified"}}
			err := adapter.Convert(context.Background(), input, output, media.EPUB, media.PDF, ConversionOptions{})
			if apperr.KindOf(err) != test.kind {
				t.Fatalf("kind = %s, want %s: %v", apperr.KindOf(err), test.kind, err)
			}
			if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failure left output")
			}
			if _, err := os.Stat(test.run.transaction); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failure leaked transaction")
			}
		})
	}
}

func TestCalibreOutputLimitIsTyped(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "large.pdf")
	if err := os.WriteFile(filePath, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateCalibreOutput(filePath, 5); apperr.KindOf(err) != apperr.KindLimitExceeded {
		t.Fatalf("expected output limit error, got %v", err)
	}
}

func TestCalibreHighAssuranceFailsBeforeLaunch(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "book.epub")
	writeEngineEPUB(t, input)
	runner := &calibreSpecRunner{}
	adapter := &calibreAdapter{runner: runner, info: EngineInfo{Path: "ebook-convert", Managed: true, Trust: "verified"}}
	err := adapter.Convert(context.Background(), input, filepath.Join(dir, "book.pdf"), media.EPUB, media.PDF, ConversionOptions{HighAssurance: true})
	if apperr.KindOf(err) != apperr.KindContainment || runner.calls != 0 {
		t.Fatalf("high assurance did not fail closed: err=%v calls=%d", err, runner.calls)
	}
}

func writeEngineEPUB(t *testing.T, path string) {
	writeEngineEPUBWithChapter(t, path, `<?xml version="1.0"?><html><body>safe</body></html>`)
}

func writeEngineEPUBWithChapter(t *testing.T, path, chapter string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entries := []struct {
		name, content string
		method        uint16
	}{
		{"mimetype", "application/epub+zip", zip.Store},
		{"META-INF/container.xml", `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, zip.Deflate},
		{"OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata/><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`, zip.Deflate},
		{"OEBPS/c.xhtml", chapter, zip.Deflate},
	}
	for _, item := range entries {
		header := &zip.FileHeader{Name: item.name, Method: item.method}
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(item.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
