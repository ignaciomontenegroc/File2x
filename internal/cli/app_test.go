package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/deps"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func TestVersionJSONContract(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0", Dirty: true})
	if err := app.Execute(context.Background(), []string{"version", "--json"}); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "{\"ok\":true,\"command\":\"version\",\"data\":{\"version\":\"1.0\"}}\n"; got != want {
		t.Fatalf("version contract = %q, want %q", got, want)
	}
}

func TestInvalidInvocationJSONContract(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	err := app.Execute(context.Background(), []string{"png", "--json"})
	if err == nil {
		t.Fatal("expected error")
	}
	var response struct {
		OK    bool `json:"ok"`
		Error struct {
			Kind     string `json:"kind"`
			ExitCode int    `json:"exit_code"`
		} `json:"error"`
	}
	if json.Unmarshal(output.Bytes(), &response) != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if response.OK || response.Error.Kind != "invalid_input" || response.Error.ExitCode != 2 {
		t.Fatalf("unexpected error contract: %s", output.String())
	}
}

func TestUnknownFormatAndMissingInputAreInvalidInput(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown format": {"does-not-exist", "input.png", "--json"},
		"missing input":  {"png", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			app := New(&output, &bytes.Buffer{}, BuildInfo{})
			err := app.Execute(context.Background(), args)
			if err == nil {
				t.Fatal("expected error")
			}
			var response struct {
				Error struct {
					Kind     string `json:"kind"`
					ExitCode int    `json:"exit_code"`
				} `json:"error"`
			}
			if json.Unmarshal(output.Bytes(), &response) != nil {
				t.Fatalf("invalid JSON: %s", output.String())
			}
			if response.Error.Kind != "invalid_input" || response.Error.ExitCode != 2 {
				t.Fatalf("unexpected error contract: %s", output.String())
			}
		})
	}
}

func TestInvalidPerformanceFlagsAreInvalidInput(t *testing.T) {
	for name, args := range map[string][]string{
		"mode":  {"png", "missing.png", "--mode", "turbo", "--json"},
		"speed": {"png", "missing.png", "--speed", "instant", "--json"},
		"jobs":  {"png", "missing.png", "--jobs", "65", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			app := New(&output, &bytes.Buffer{}, BuildInfo{})
			if err := app.Execute(context.Background(), args); apperr.KindOf(err) != apperr.KindInvalidInput {
				t.Fatalf("expected invalid input, got %v", err)
			}
		})
	}
}

func TestFormatFirstInvocationUsesConvertJSONCommand(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	err := app.Execute(context.Background(), []string{"png", "missing-file.heic", "--json"})
	if err == nil {
		t.Fatal("expected missing input error")
	}
	var response struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if response.Command != "convert" {
		t.Fatalf("command = %q, want convert", response.Command)
	}
}

func TestLegacyConvertInvocationIsRejected(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	err := app.Execute(context.Background(), []string{"convert", "input.pdf", "--to", "png", "--json"})
	if apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("expected legacy invocation to be rejected as invalid input, got %v", err)
	}
	var response struct {
		OK      bool   `json:"ok"`
		Command string `json:"command"`
		Error   struct {
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if response.OK || response.Command != "convert" || response.Error.Kind != "invalid_input" {
		t.Fatalf("unexpected legacy invocation contract: %s", output.String())
	}
}

func TestRootHelpDocumentsFormatFirstShortcut(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "file2x png photo.heic") {
		t.Fatalf("shortcut missing from help:\n%s", output.String())
	}
	if strings.Contains(output.String(), "file2x convert") {
		t.Fatalf("legacy conversion syntax present in help:\n%s", output.String())
	}
	for _, flag := range []string{"--mode", "--speed", "--jobs", "--high-assurance", "--allow-external-hyperlinks"} {
		if !strings.Contains(output.String(), flag) {
			t.Fatalf("%s missing from help:\n%s", flag, output.String())
		}
	}
	if !strings.Contains(output.String(), "emit JSON for supported result commands, not help or test output") {
		t.Fatalf("JSON scope missing from root help:\n%s", output.String())
	}
}

func TestDependencyInstallHelpScopesDefaultSetAndCalibre(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"deps", "install", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"ImageMagick, FFmpeg, MuPDF, and LibreOffice",
		"Calibre is opt-in",
		"file2x deps install calibre",
	} {
		if !strings.Contains(output.String(), text) {
			t.Fatalf("dependency install help omitted %q:\n%s", text, output.String())
		}
	}
}

func TestInfoHelpDocumentsExternalHyperlinkOptIn(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"info", "--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "--allow-external-hyperlinks") || !strings.Contains(output.String(), "without fetching") {
		t.Fatalf("info help omitted the narrow hyperlink policy:\n%s", output.String())
	}
}

func TestConfigPersistsEPUBHyperlinkDefaultAndFlagsOverrideIt(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FILE2X_HOME", root)
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "linked.epub")
	writeCLIEPUBWithMetadata(t, path, `<link href="https://example.test/report" rel="a11y:certifierReport"/>`)

	var setOutput bytes.Buffer
	if err := New(&setOutput, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"config", "set", externalHyperlinkSetting, "true", "--json"}); err != nil {
		t.Fatal(err)
	}
	var setResponse struct {
		Command string         `json:"command"`
		Data    settingsReport `json:"data"`
	}
	if err := json.Unmarshal(setOutput.Bytes(), &setResponse); err != nil {
		t.Fatalf("invalid config JSON: %s", setOutput.String())
	}
	if setResponse.Command != "config set" || !setResponse.Data.Settings.EPUB.AllowExternalHyperlinks || setResponse.Data.Path != filepath.Join(root, settingsFileName) {
		t.Fatalf("unexpected config response: %s", setOutput.String())
	}

	var defaultOutput bytes.Buffer
	defaultApp := New(&defaultOutput, &bytes.Buffer{}, BuildInfo{})
	defaultApp.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{Timeout: time.Second})
	if err := defaultApp.Execute(context.Background(), []string{"info", path, "--json"}); err != nil {
		t.Fatal(err)
	}
	var defaultResponse struct {
		Data struct {
			Detection media.Detection `json:"detection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(defaultOutput.Bytes(), &defaultResponse); err != nil {
		t.Fatal(err)
	}
	if !defaultResponse.Data.Detection.SignatureMatch || !slices.Contains(defaultResponse.Data.Detection.Features, "external_hyperlinks=1") {
		t.Fatalf("saved allow default was not applied: %s", defaultOutput.String())
	}

	var deniedOutput bytes.Buffer
	deniedApp := New(&deniedOutput, &bytes.Buffer{}, BuildInfo{})
	if err := deniedApp.Execute(context.Background(), []string{"info", path, "--allow-external-hyperlinks=false", "--json"}); err != nil {
		t.Fatal(err)
	}
	var deniedResponse struct {
		Data struct {
			Detection media.Detection `json:"detection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(deniedOutput.Bytes(), &deniedResponse); err != nil {
		t.Fatal(err)
	}
	if deniedResponse.Data.Detection.SignatureMatch || deniedResponse.Data.Detection.Rejection != string(media.EPUBUnsafe) {
		t.Fatalf("explicit false did not override saved allow default: %s", deniedOutput.String())
	}

	if err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"config", "set", externalHyperlinkSetting, "false"}); err != nil {
		t.Fatal(err)
	}
	var allowedOutput bytes.Buffer
	allowedApp := New(&allowedOutput, &bytes.Buffer{}, BuildInfo{})
	allowedApp.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{Timeout: time.Second})
	if err := allowedApp.Execute(context.Background(), []string{"info", path, "--allow-external-hyperlinks=true", "--json"}); err != nil {
		t.Fatal(err)
	}
	var allowedResponse struct {
		Data struct {
			Detection media.Detection `json:"detection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(allowedOutput.Bytes(), &allowedResponse); err != nil {
		t.Fatal(err)
	}
	if !allowedResponse.Data.Detection.SignatureMatch {
		t.Fatalf("explicit true did not override saved deny default: %s", allowedOutput.String())
	}
}

func TestConfigDefaultsToDenyAndRejectsInvalidValues(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	var output bytes.Buffer
	if err := New(&output, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"config", "show", "--json"}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Command string         `json:"command"`
		Data    settingsReport `json:"data"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Command != "config show" || response.Data.Settings.EPUB.AllowExternalHyperlinks {
		t.Fatalf("unexpected default config: %s", output.String())
	}

	for name, args := range map[string][]string{
		"unknown key": {"config", "set", "epub.unknown", "true", "--json"},
		"bad value":   {"config", "set", externalHyperlinkSetting, "sometimes", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			var errorOutput bytes.Buffer
			err := New(&errorOutput, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), args)
			if apperr.KindOf(err) != apperr.KindInvalidInput {
				t.Fatalf("expected invalid input, got %v", err)
			}
			if !strings.Contains(errorOutput.String(), `"command":"config set"`) {
				t.Fatalf("unexpected error command: %s", errorOutput.String())
			}
		})
	}
}

func TestMalformedSettingsFailClosedButExplicitFlagCanOverride(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FILE2X_HOME", root)
	t.Setenv("PATH", t.TempDir())
	if err := os.WriteFile(filepath.Join(root, settingsFileName), []byte(`{"schema_version":1,"epub":{"allow_external_hyperlinks":"yes"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "linked.epub")
	writeCLIEPUBWithChapter(t, path, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`)

	var failedOutput bytes.Buffer
	err := New(&failedOutput, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"info", path, "--json"})
	if apperr.KindOf(err) != apperr.KindInvalidInput || !strings.Contains(err.Error(), "cannot load File2X settings") {
		t.Fatalf("malformed settings did not fail closed: %v", err)
	}

	var explicitOutput bytes.Buffer
	explicitApp := New(&explicitOutput, &bytes.Buffer{}, BuildInfo{})
	explicitApp.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{Timeout: time.Second})
	if err := explicitApp.Execute(context.Background(), []string{"info", path, "--allow-external-hyperlinks=true", "--json"}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Data struct {
			Detection media.Detection `json:"detection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(explicitOutput.Bytes(), &response); err != nil || !response.Data.Detection.SignatureMatch {
		t.Fatalf("explicit policy did not bypass malformed saved default: response=%s err=%v", explicitOutput.String(), err)
	}

	if err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"config", "set", externalHyperlinkSetting, "false"}); err != nil {
		t.Fatalf("config set could not repair malformed settings: %v", err)
	}
}

func TestInfoExplainsInvalidEPUBWithoutEngineDiscovery(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "invalid.epub")
	if err := os.WriteFile(path, []byte("not a ZIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"info", path}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "document/epub") || !strings.Contains(output.String(), "Rejected (unsupported_epub)") || !strings.Contains(output.String(), "not a ZIP") {
		t.Fatalf("invalid EPUB was not explained:\n%s", output.String())
	}
}

func TestInfoWebMWithLimitedEncoders(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("test"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	input := filepath.Join(t.TempDir(), "input.mkv")
	if err := os.WriteFile(input, []byte("\x1a\x45\xdf\xa3matroska"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, video, audio, encoder string
		want                        bool
	}{
		{name: "copy without encoders", video: "vp9", audio: "opus", want: true},
		{name: "incompatible streams without encoders", video: "h264", audio: "aac"},
		{name: "silent transcode", video: "h264", encoder: " V..... libvpx-vp9 VP9\n", want: true},
		{name: "audio transcode without audio encoder", video: "h264", audio: "aac", encoder: " V..... libvpx-vp9 VP9\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &cliWebMRunner{video: tc.video, audio: tc.audio, encoder: tc.encoder}
			var output bytes.Buffer
			app := New(&output, &bytes.Buffer{}, BuildInfo{})
			app.registry = engine.NewRegistry(runner, engine.Options{Timeout: time.Second})
			if err := app.Execute(context.Background(), []string{"info", input, "--json"}); err != nil {
				t.Fatal(err)
			}
			var response struct {
				Data struct {
					Targets []media.Format   `json:"targets"`
					Probe   engine.ProbeInfo `json:"metadata"`
					Missing []struct {
						Target media.Format `json:"target"`
					} `json:"unavailable_routes"`
				} `json:"data"`
			}
			if err := json.Unmarshal(output.Bytes(), &response); err != nil {
				t.Fatalf("invalid info JSON: %v: %s", err, &output)
			}
			missing := false
			for _, route := range response.Data.Missing {
				missing = missing || route.Target == media.WebM
			}
			if runner.probes != 1 || slices.Contains(response.Data.Targets, media.WebM) != tc.want || missing == tc.want || len(response.Data.Probe.Streams) == 0 {
				t.Fatalf("unexpected WebM info after %d probes: %s", runner.probes, &output)
			}
		})
	}
}

type cliWebMRunner struct {
	video, audio, encoder string
	probes                int
}

func (r *cliWebMRunner) Run(_ context.Context, _ []string, executable string, args ...string) (processx.Result, error) {
	switch strings.TrimSuffix(filepath.Base(executable), ".exe") {
	case "ffmpeg":
		switch {
		case slices.Contains(args, "-version"):
			return processx.Result{Stdout: "ffmpeg version 9.0.2"}, nil
		case slices.Contains(args, "-formats"):
			return processx.Result{Stdout: "Formats:\n D  matroska,webm\n  E webm\n"}, nil
		case slices.Contains(args, "-encoders"):
			return processx.Result{Stdout: "Encoders:\n" + r.encoder}, nil
		}
	case "ffprobe":
		if slices.Contains(args, "-demuxers") {
			return processx.Result{Stdout: " D  matroska,webm\n"}, nil
		}
		r.probes++
		audio := ""
		if r.audio != "" {
			audio = fmt.Sprintf(`,{"codec_type":"audio","codec_name":%q}`, r.audio)
		}
		return processx.Result{Stdout: fmt.Sprintf(`{"streams":[{"codec_type":"video","codec_name":%q}%s]}`, r.video, audio)}, nil
	}
	return processx.Result{}, fmt.Errorf("unexpected probe: %s %v", executable, args)
}

func TestInfoDetectsValidEPUBAndReportsUnavailablePDFRoute(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "book.epub")
	writeCLIValidEPUB(t, path)
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	app.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{Timeout: time.Second})
	if err := app.Execute(context.Background(), []string{"info", path, "--json"}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Detection struct {
				Format         media.Format `json:"format"`
				SignatureMatch bool         `json:"signature_match"`
			} `json:"detection"`
			Targets []media.Format `json:"targets"`
			Missing []struct {
				Target media.Format `json:"target"`
				Reason string       `json:"reason"`
			} `json:"unavailable_routes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if !response.OK || response.Data.Detection.Format != media.EPUB || !response.Data.Detection.SignatureMatch || len(response.Data.Targets) != 0 || len(response.Data.Missing) != 1 || response.Data.Missing[0].Target != media.PDF || !strings.Contains(response.Data.Missing[0].Reason, "calibre") {
		t.Fatalf("unexpected valid EPUB info response: %s", output.String())
	}
}

func TestInfoExternalHyperlinkFlagChangesOnlyEPUBPreflightPolicy(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "linked.epub")
	writeCLIEPUBWithChapter(t, path, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`)

	var defaultOutput bytes.Buffer
	defaultApp := New(&defaultOutput, &bytes.Buffer{}, BuildInfo{})
	if err := defaultApp.Execute(context.Background(), []string{"info", path, "--json"}); err != nil {
		t.Fatal(err)
	}
	var defaultResponse struct {
		Data struct {
			Detection media.Detection `json:"detection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(defaultOutput.Bytes(), &defaultResponse); err != nil {
		t.Fatal(err)
	}
	if defaultResponse.Data.Detection.SignatureMatch || defaultResponse.Data.Detection.Rejection != string(media.EPUBUnsafe) {
		t.Fatalf("default info policy accepted external link: %s", defaultOutput.String())
	}

	var allowedOutput bytes.Buffer
	allowedApp := New(&allowedOutput, &bytes.Buffer{}, BuildInfo{})
	allowedApp.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{Timeout: time.Second})
	if err := allowedApp.Execute(context.Background(), []string{"info", path, "--allow-external-hyperlinks", "--json"}); err != nil {
		t.Fatal(err)
	}
	var allowedResponse struct {
		Data struct {
			Detection media.Detection `json:"detection"`
			Targets   []media.Format  `json:"targets"`
		} `json:"data"`
	}
	if err := json.Unmarshal(allowedOutput.Bytes(), &allowedResponse); err != nil {
		t.Fatal(err)
	}
	if !allowedResponse.Data.Detection.SignatureMatch || len(allowedResponse.Data.Detection.SecurityRisks) != 0 || !slices.Contains(allowedResponse.Data.Detection.Features, "external_hyperlinks=1") {
		t.Fatalf("opt-in info policy did not accept the passive link: %s", allowedOutput.String())
	}
}

type cliUnavailableRunner struct{}

func (cliUnavailableRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	return processx.Result{}, fmt.Errorf("engine unavailable in CLI test")
}

func writeCLIValidEPUB(t *testing.T, filePath string) {
	writeCLIEPUBWithChapter(t, filePath, `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello</p></body></html>`)
}

func writeCLIEPUBWithChapter(t *testing.T, filePath, chapter string) {
	writeCLIEPUB(t, filePath, "", chapter)
}

func writeCLIEPUBWithMetadata(t *testing.T, filePath, metadata string) {
	writeCLIEPUB(t, filePath, metadata, `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello</p></body></html>`)
}

func writeCLIEPUB(t *testing.T, filePath, metadata, chapter string) {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entries := []struct {
		name, content string
		method        uint16
	}{
		{"mimetype", "application/epub+zip", zip.Store},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, zip.Deflate},
		{"OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">urn:uuid:test</dc:identifier><dc:title>Test</dc:title>` + metadata + `</metadata><manifest><item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="chapter"/></spine></package>`, zip.Deflate},
		{"OEBPS/chapter.xhtml", chapter, zip.Deflate},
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
	if err := os.WriteFile(filePath, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorSummarizesCapabilityGaps(t *testing.T) {
	inventory := engine.Inventory{Engines: []engine.EngineInfo{
		{Name: engine.ImageMagick, Error: "not found", ErrorKind: engine.FailureMissing},
		{Name: engine.FFmpeg, Available: true, Capabilities: map[media.Format]engine.Capability{
			media.MP3: {Format: media.MP3, Read: true, Write: false},
		}},
	}}
	gaps := capabilityGaps(inventory)
	if !slices.Contains(gaps, "imagemagick unavailable: not found") || !slices.Contains(gaps, "1 declared route(s) unavailable: ffmpeg cannot write wav") {
		t.Fatalf("unexpected gaps: %#v", gaps)
	}
}

func TestDependencyStatusCommandIsRegisteredAndUsesStableArrays(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"deps", "status", "--json"}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Command string `json:"command"`
		Data    struct {
			Managed []deps.Receipt     `json:"managed"`
			BinDirs []string           `json:"bin_dirs"`
			Audits  []deps.AuditReport `json:"audits"`
			Engines []map[string]any   `json:"engines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if response.Command != "deps status" || response.Data.Managed == nil || response.Data.BinDirs == nil || response.Data.Audits == nil {
		t.Fatalf("unexpected dependency status contract: %s", output.String())
	}
	calibreReported := false
	for _, item := range response.Data.Engines {
		if item["name"] != engine.Calibre {
			continue
		}
		calibreReported = true
		for _, field := range []string{"path", "version", "trust", "receipt"} {
			if _, exists := item[field]; !exists {
				t.Fatalf("Calibre dependency status omitted %q: %s", field, output.String())
			}
		}
	}
	if !calibreReported {
		t.Fatalf("dependency status omitted Calibre: %s", output.String())
	}
}

func TestDependencyInstallWithoutNameInstallsEveryMissingEngine(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	allAvailable := engine.Inventory{Engines: []engine.EngineInfo{
		{Name: engine.ImageMagick, Available: true, Version: "image"},
		{Name: engine.FFmpeg, Available: true, Version: "video"},
		{Name: engine.MuPDF, Available: true, Version: "pdf"},
		{Name: engine.LibreOffice, Available: true, Version: "office"},
	}}
	initial := engine.Inventory{Engines: append([]engine.EngineInfo(nil), allAvailable.Engines...)}
	initial.Engines[3] = engine.EngineInfo{Name: engine.LibreOffice, Error: "not found"}
	discoveries := 0
	app.discoverForInstall = func(context.Context) engine.Inventory {
		discoveries++
		if discoveries == 1 {
			return initial
		}
		return allAvailable
	}
	var requested []string
	app.installSystemDeps = func(_ context.Context, names []string) ([]deps.SystemInstall, error) {
		requested = append(requested, names...)
		return []deps.SystemInstall{{Engine: engine.LibreOffice, Manager: "scoop", Package: "extras/libreoffice"}}, nil
	}
	var invalidated []string
	app.invalidateAfterInstall = func(names ...string) { invalidated = append(invalidated, names...) }

	if err := app.Execute(context.Background(), []string{"deps", "install", "--json"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requested, []string{engine.LibreOffice}) || !slices.Equal(invalidated, requested) {
		t.Fatalf("requested = %#v, invalidated = %#v", requested, invalidated)
	}
	var response struct {
		Command string                  `json:"command"`
		Data    dependencyInstallReport `json:"data"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	if response.Command != "deps install" || len(response.Data.System) != 1 ||
		response.Data.System[0].Engine != engine.LibreOffice || len(response.Data.Verified) != 1 ||
		!slices.Equal(response.Data.AlreadyAvailable, []string{"ffmpeg", "imagemagick", "mupdf"}) {
		t.Fatalf("unexpected install report: %s", output.String())
	}
}

func TestDependencyInstallWithoutNameSkipsCompleteSetup(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	app.discoverForInstall = func(context.Context) engine.Inventory {
		return engine.Inventory{Engines: []engine.EngineInfo{
			{Name: engine.ImageMagick, Available: true}, {Name: engine.FFmpeg, Available: true},
			{Name: engine.MuPDF, Available: true}, {Name: engine.LibreOffice, Available: true},
		}}
	}
	app.installSystemDeps = func(context.Context, []string) ([]deps.SystemInstall, error) {
		t.Fatal("installer called for a complete setup")
		return nil, nil
	}
	if err := app.Execute(context.Background(), []string{"deps", "install"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "All requested dependencies are already available.") {
		t.Fatalf("unexpected output: %s", output.String())
	}
}

func TestDependencyInstallAcceptsEveryEngineName(t *testing.T) {
	for _, name := range []string{engine.ImageMagick, engine.FFmpeg, engine.MuPDF, engine.LibreOffice} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FILE2X_HOME", t.TempDir())
			app := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
			app.installSystemDeps = func(_ context.Context, names []string) ([]deps.SystemInstall, error) {
				return []deps.SystemInstall{{Engine: names[0], Manager: "test", Package: names[0]}}, nil
			}
			app.invalidateAfterInstall = func(...string) {}
			app.discoverForInstall = func(context.Context) engine.Inventory {
				return engine.Inventory{Engines: []engine.EngineInfo{{Name: name, Available: true}}}
			}
			if err := app.Execute(context.Background(), []string{"deps", "install", name}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestAutomaticJobsKeepsVideoSerialAndBoundsOtherMedia(t *testing.T) {
	plansOf := func(kinds ...media.Kind) []convertx.Plan {
		plans := make([]convertx.Plan, len(kinds))
		for index, kind := range kinds {
			plans[index].Kind = kind
		}
		return plans
	}
	parallel := min(2, runtime.GOMAXPROCS(0))
	tests := []struct {
		name  string
		plans []convertx.Plan
		want  int
	}{
		{name: "empty", plans: nil, want: 1},
		{name: "video only", plans: plansOf(media.KindVideo, media.KindVideo), want: 1},
		{name: "video first", plans: plansOf(media.KindVideo, media.KindAudio, media.KindAudio), want: 1},
		{name: "video last", plans: plansOf(media.KindAudio, media.KindAudio, media.KindVideo), want: 1},
		{name: "video in the middle", plans: plansOf(media.KindAudio, media.KindVideo, media.KindAudio), want: 1},
		{name: "audio only", plans: plansOf(media.KindAudio, media.KindAudio), want: parallel},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if jobs := automaticJobs(test.plans); jobs != test.want {
				t.Fatalf("jobs = %d, want %d", jobs, test.want)
			}
		})
	}
	images := make([]convertx.Plan, 10)
	for index := range images {
		images[index].Kind = media.KindImage
	}
	if jobs := automaticJobs(images); jobs < 1 || jobs > 4 {
		t.Fatalf("image jobs = %d, want 1..4", jobs)
	}
}

func TestExecutePlansRunsBoundedAndPreservesResultOrder(t *testing.T) {
	plans := make([]convertx.Plan, 4)
	for index := range plans {
		plans[index].Input = fmt.Sprintf("input-%d", index)
	}
	var active atomic.Int32
	var maximum atomic.Int32
	results, err := executePlans(context.Background(), plans, 2, func(_ context.Context, _ int, plan convertx.Plan) (convertx.Result, error) {
		current := active.Add(1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		return convertx.Result{Input: plan.Input}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if maximum.Load() != 2 {
		t.Fatalf("maximum concurrency = %d, want 2", maximum.Load())
	}
	for index, result := range results {
		if result.Input != fmt.Sprintf("input-%d", index) {
			t.Fatalf("result order changed: %#v", results)
		}
	}
}
