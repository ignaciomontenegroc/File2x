package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type fakeRegistry struct{ adapter *fakeAdapter }

func (f fakeRegistry) Discover(context.Context) engine.Inventory {
	return engine.Inventory{Engines: []engine.EngineInfo{{Name: engine.ImageMagick, Available: true, Capabilities: map[media.Format]engine.Capability{media.PNG: {Format: media.PNG, Read: true, Write: true}, media.JPG: {Format: media.JPG, Read: true, Write: true}}}}}
}
func (f fakeRegistry) DiscoverEngineForRoute(_ context.Context, name string, _ engine.Route) engine.EngineInfo {
	info, _ := f.Discover(context.Background()).Engine(name)
	return info
}
func (f fakeRegistry) Adapter(engine.EngineInfo) engine.Adapter { return f.adapter }
func (f fakeRegistry) AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter {
	return f.adapter
}

type videoTestRegistry struct {
	fakeRegistry
	info engine.EngineInfo
}

func (r videoTestRegistry) DiscoverEngineForRoute(context.Context, string, engine.Route) engine.EngineInfo {
	return r.info
}

type timeoutRegistry struct{}

func (timeoutRegistry) Discover(context.Context) engine.Inventory {
	return engine.Inventory{Engines: []engine.EngineInfo{{Name: engine.ImageMagick, Error: "probe deadline", ErrorKind: engine.FailureTimeout}}}
}

type epubFailureRegistry struct {
	calls     int
	errorKind string
}

func (r *epubFailureRegistry) DiscoverEngineForRoute(_ context.Context, name string, _ engine.Route) engine.EngineInfo {
	r.calls++
	if name == engine.Calibre {
		return engine.EngineInfo{Name: name, Error: "test Calibre failure", ErrorKind: r.errorKind}
	}
	return engine.EngineInfo{Name: engine.MuPDF, Available: true, Capabilities: map[media.Format]engine.Capability{media.PDF: {Format: media.PDF, Read: true}}}
}
func (r *epubFailureRegistry) Adapter(engine.EngineInfo) engine.Adapter { return nil }
func (r *epubFailureRegistry) AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter {
	return nil
}
func (timeoutRegistry) DiscoverEngineForRoute(context.Context, string, engine.Route) engine.EngineInfo {
	return engine.EngineInfo{Name: engine.ImageMagick, Error: "probe deadline", ErrorKind: engine.FailureTimeout}
}
func (timeoutRegistry) Adapter(engine.EngineInfo) engine.Adapter { return nil }
func (timeoutRegistry) AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter {
	return nil
}

type fakeAdapter struct {
	invalid        bool
	calls          int
	streams        []engine.Stream
	probeOptions   []engine.ProbeOptions
	convertOptions []engine.ConversionOptions
}

func (f *fakeAdapter) Name() string { return engine.ImageMagick }
func (f *fakeAdapter) Probe(_ context.Context, path string, detected media.Format, options engine.ProbeOptions) (engine.ProbeInfo, error) {
	f.probeOptions = append(f.probeOptions, options)
	stat, err := os.Stat(path)
	if err != nil {
		return engine.ProbeInfo{}, err
	}
	return engine.ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Width: 1, Height: 1, Streams: f.streams}, nil
}
func (f *fakeAdapter) Convert(_ context.Context, _, output string, _, target media.Format, options engine.ConversionOptions) error {
	f.calls++
	f.convertOptions = append(f.convertOptions, options)
	if options.Progress != nil {
		options.Progress(0)
	}
	if f.invalid {
		return os.WriteFile(output, []byte("not media"), 0o600)
	}
	if options.Progress != nil {
		options.Progress(1)
	}
	if target == media.JPG {
		return os.WriteFile(output, append([]byte{0xff, 0xd8, 0xff}, make([]byte, 16)...), 0o600)
	}
	if target == media.PDF {
		return os.WriteFile(output, []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"), 0o600)
	}
	return os.WriteFile(output, append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 16)...), 0o600)
}

type epubPolicyRegistry struct {
	adapter *fakeAdapter
	calls   int
}

func (r *epubPolicyRegistry) Discover(context.Context) engine.Inventory {
	return engine.Inventory{Engines: []engine.EngineInfo{r.engine(engine.Calibre), r.engine(engine.MuPDF)}}
}

func (r *epubPolicyRegistry) DiscoverEngineForRoute(_ context.Context, name string, _ engine.Route) engine.EngineInfo {
	r.calls++
	return r.engine(name)
}

func (r *epubPolicyRegistry) engine(name string) engine.EngineInfo {
	capabilities := map[media.Format]engine.Capability{}
	if name == engine.Calibre {
		capabilities[media.EPUB] = engine.Capability{Format: media.EPUB, Read: true}
		capabilities[media.PDF] = engine.Capability{Format: media.PDF, Write: true}
	} else if name == engine.MuPDF {
		capabilities[media.PDF] = engine.Capability{Format: media.PDF, Read: true}
	}
	return engine.EngineInfo{Name: name, Available: true, Managed: name == engine.Calibre, Trust: "verified", Capabilities: capabilities}
}

func (r *epubPolicyRegistry) Adapter(engine.EngineInfo) engine.Adapter { return r.adapter }
func (r *epubPolicyRegistry) AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter {
	return r.adapter
}

func TestCancellationPreservesDestination(t *testing.T) {
	for _, stage := range []string{"Validating", "Publishing"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "input.png")
			output := filepath.Join(dir, "output.jpg")
			writePNG(t, input)
			if err := os.WriteFile(output, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			service := NewService(fakeRegistry{&fakeAdapter{}})
			plan, err := service.Plan(t.Context(), input, output, media.JPG, Options{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err = service.ExecuteWithProgress(ctx, plan, true, func(update Progress) {
				if update.Stage == stage {
					cancel()
				}
			})
			if apperr.KindOf(err) != apperr.KindTimeout {
				t.Fatalf("expected cancellation, got %v", err)
			}
			if got, err := os.ReadFile(output); err != nil || string(got) != "original" {
				t.Fatalf("destination changed: %q, %v", got, err)
			}
		})
	}
}

func TestExecuteReportsMonotonicProgress(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "output.jpg")
	writePNG(t, input)
	service := NewService(fakeRegistry{&fakeAdapter{}})
	plan, err := service.Plan(context.Background(), input, output, media.JPG, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var updates []Progress
	if _, err := service.ExecuteWithProgress(context.Background(), plan, false, func(update Progress) {
		updates = append(updates, update)
	}); err != nil {
		t.Fatal(err)
	}
	if len(updates) < 5 || updates[0].Fraction != 0 || updates[len(updates)-1].Fraction != 1 {
		t.Fatalf("unexpected progress updates: %#v", updates)
	}
	for index := 1; index < len(updates); index++ {
		if updates[index].Fraction < updates[index-1].Fraction {
			t.Fatalf("progress moved backward: %#v", updates)
		}
	}
}

func writePNG(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 16)...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteRefusesCollisionBeforeEngine(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "output.jpg")
	writePNG(t, input)
	if err := os.WriteFile(output, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := &fakeAdapter{}
	service := NewService(fakeRegistry{adapter})
	plan, err := service.Plan(context.Background(), input, output, media.JPG, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Execute(context.Background(), plan, false)
	if apperr.KindOf(err) != apperr.KindOutputConflict {
		t.Fatalf("got %v", err)
	}
	if adapter.calls != 0 {
		t.Fatal("engine ran despite collision")
	}
	data, _ := os.ReadFile(output)
	if string(data) != "original" {
		t.Fatal("existing output changed")
	}
}

func TestExecuteCreatesConvertedCopyAndPreservesInput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "photo.png")
	writePNG(t, input)
	original, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	output := DefaultOutput(input, media.JPG, "")
	if output == input {
		t.Fatal("default output resolved to the input path")
	}
	service := NewService(fakeRegistry{&fakeAdapter{}})
	plan, err := service.Plan(context.Background(), input, output, media.JPG, Options{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), plan, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != output {
		t.Fatalf("output = %q, want %q", result.Output, output)
	}
	after, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Fatal("conversion changed the input file")
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("converted copy was not created: %v", err)
	}
}

func TestPlanRejectsInputAsOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writePNG(t, input)
	service := NewService(fakeRegistry{&fakeAdapter{}})
	_, err := service.Plan(context.Background(), input, input, media.JPG, Options{})
	if apperr.KindOf(err) != apperr.KindOutputConflict {
		t.Fatalf("expected output conflict, got %v", err)
	}
}

func TestInvalidEngineOutputLeavesNoFinalFile(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "output.jpg")
	writePNG(t, input)
	service := NewService(fakeRegistry{&fakeAdapter{invalid: true}})
	plan, err := service.Plan(context.Background(), input, output, media.JPG, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Execute(context.Background(), plan, false)
	if apperr.KindOf(err) != apperr.KindOutputValidation {
		t.Fatalf("got %v", err)
	}
	if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
		t.Fatal("failed conversion left final output")
	}
}

func TestOverwriteCommitsAndRemovesBackup(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "output.jpg")
	writePNG(t, input)
	_ = os.WriteFile(output, []byte("original"), 0o600)
	service := NewService(fakeRegistry{&fakeAdapter{}})
	plan, err := service.Plan(context.Background(), input, output, media.JPG, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), plan, true); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if len(entry.Name()) >= 15 && entry.Name()[:15] == ".file2x-backup" {
			t.Fatalf("backup leaked: %s", entry.Name())
		}
	}
}

func TestValidateDestinationRejectsLinkedOutput(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "output.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := validateDestination(link, true); apperr.KindOf(err) != apperr.KindOutputConflict {
		t.Fatalf("expected output conflict, got %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "preserve" {
		t.Fatalf("link target was modified: %q, %v", data, err)
	}
}

func TestPublishNoReplaceIsAtomicAndRejectsLateCollision(t *testing.T) {
	dir := t.TempDir()
	tempPath := filepath.Join(dir, "temporary")
	finalPath := filepath.Join(dir, "final")
	if err := os.WriteFile(tempPath, []byte("converted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishNoReplace(tempPath, finalPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(finalPath)
	if err != nil || string(data) != "converted" {
		t.Fatalf("unexpected published output %q: %v", data, err)
	}
	secondTemp := filepath.Join(dir, "second")
	if err := os.WriteFile(secondTemp, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishNoReplace(secondTemp, finalPath); apperr.KindOf(err) != apperr.KindOutputConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
	data, _ = os.ReadFile(finalPath)
	if string(data) != "converted" {
		t.Fatal("late collision replaced the final output")
	}
}

func TestPlanWebMWithLimitedEncoders(t *testing.T) {
	dir := t.TempDir()
	input, output := filepath.Join(dir, "input.mkv"), filepath.Join(dir, "output.webm")
	if err := os.WriteFile(input, []byte("\x1a\x45\xdf\xa3matroska"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, video, audio, encoder string
		mode                        engine.Mode
		want                        engine.Method
		wantError                   string
	}{
		{name: "compatible auto copy needs no encoders", video: "vp9", audio: "opus", mode: engine.ModeAuto, want: engine.MethodCopy},
		{name: "compatible explicit copy needs no encoders", video: "vp9", audio: "opus", mode: engine.ModeCopy, want: engine.MethodCopy},
		{name: "silent transcode needs no audio encoder", video: "h264", encoder: "libvpx-vp9", mode: engine.ModeTranscode, want: engine.MethodTranscode},
		{name: "audio transcode needs an audio encoder", video: "h264", audio: "aac", encoder: "libvpx-vp9", mode: engine.ModeAuto, wantError: "audio encoder"},
		{name: "silent transcode needs a video encoder", video: "h264", mode: engine.ModeAuto, wantError: "video encoder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			streams := []engine.Stream{{Type: "video", Codec: tc.video}}
			if tc.audio != "" {
				streams = append(streams, engine.Stream{Type: "audio", Codec: tc.audio})
			}
			registry := videoTestRegistry{
				fakeRegistry: fakeRegistry{&fakeAdapter{streams: streams}},
				info: engine.EngineInfo{
					Name: engine.FFmpeg, Available: true,
					Capabilities: map[media.Format]engine.Capability{media.MKV: {Read: true}},
					Muxers:       map[media.Format]bool{media.WebM: true},
					Codecs:       map[media.Format]string{media.WebM: tc.encoder},
				},
			}
			plan, err := NewService(registry).Plan(context.Background(), input, output, media.WebM, Options{Mode: tc.mode})
			if tc.wantError != "" {
				if apperr.KindOf(err) != apperr.KindUnsupported || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("got %v, want unsupported error mentioning %q", err, tc.wantError)
				}
			} else if err != nil || plan.Method != tc.want {
				t.Fatalf("method = %s, err = %v; want %s", plan.Method, err, tc.want)
			}
		})
	}
}

func TestPlanDistinguishesCapabilityProbeTimeout(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writePNG(t, input)
	service := NewService(timeoutRegistry{})
	_, err := service.Plan(context.Background(), input, filepath.Join(dir, "output.jpg"), media.JPG, Options{})
	if apperr.KindOf(err) != apperr.KindTimeout {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestPlanRejectsCrossKindConversion(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writePNG(t, input)
	service := NewService(fakeRegistry{&fakeAdapter{}})
	_, err := service.Plan(context.Background(), input, filepath.Join(dir, "output.flac"), media.FLAC, Options{})
	if apperr.KindOf(err) != apperr.KindUnsupported {
		t.Fatalf("expected unsupported conversion, got %v", err)
	}
}

func TestExternalHyperlinkFlagIsRejectedOutsideEPUBToPDF(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writePNG(t, input)
	service := NewService(fakeRegistry{&fakeAdapter{}})
	_, err := service.Plan(context.Background(), input, filepath.Join(dir, "output.jpg"), media.JPG, Options{AllowExternalHyperlinks: true, ExternalHyperlinksExplicit: true})
	if apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("non-EPUB hyperlink flag was not rejected: %v", err)
	}
}

func TestExternalHyperlinkDefaultIsIgnoredOutsideEPUBToPDF(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writePNG(t, input)
	adapter := &fakeAdapter{}
	service := NewService(fakeRegistry{adapter})
	plan, err := service.Plan(context.Background(), input, filepath.Join(dir, "output.jpg"), media.JPG, Options{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.AllowExternalHyperlinks || len(adapter.probeOptions) != 1 || adapter.probeOptions[0].AllowExternalHyperlinks {
		t.Fatalf("EPUB default leaked into another route: plan=%+v probes=%+v", plan, adapter.probeOptions)
	}
}

func TestEPUBPreflightFailureNeverDiscoversOrLaunchesEngine(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "invalid.epub")
	if err := os.WriteFile(input, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &epubFailureRegistry{}
	_, err := NewService(registry).Plan(context.Background(), input, filepath.Join(dir, "output.pdf"), media.PDF, Options{})
	if apperr.KindOf(err) != apperr.KindUnsupportedEPUB || registry.calls != 0 {
		t.Fatalf("preflight did not fail before discovery: err=%v calls=%d", err, registry.calls)
	}
}

func TestEPUBExternalHyperlinkPolicyPropagatesThroughPlanAndConversion(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "linked.epub")
	output := filepath.Join(dir, "linked.pdf")
	chapter := `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`
	writeConvertEPUBWithChapter(t, input, chapter)
	original, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}

	defaultRegistry := &epubPolicyRegistry{adapter: &fakeAdapter{}}
	if _, err := NewService(defaultRegistry).Plan(context.Background(), input, output, media.PDF, Options{}); apperr.KindOf(err) != apperr.KindUnsafeEPUB || defaultRegistry.calls != 0 {
		t.Fatalf("default policy did not reject before discovery: err=%v calls=%d", err, defaultRegistry.calls)
	}

	adapter := &fakeAdapter{}
	registry := &epubPolicyRegistry{adapter: adapter}
	service := NewService(registry)
	plan, err := service.Plan(context.Background(), input, output, media.PDF, Options{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.AllowExternalHyperlinks || len(adapter.probeOptions) != 1 || !adapter.probeOptions[0].AllowExternalHyperlinks {
		t.Fatalf("plan did not preserve typed hyperlink policy: plan=%+v probes=%+v", plan, adapter.probeOptions)
	}
	if _, err := service.Execute(context.Background(), plan, false); err != nil {
		t.Fatal(err)
	}
	if len(adapter.probeOptions) != 2 || !adapter.probeOptions[1].OutputValidation {
		t.Fatalf("output probe was not marked for optimized validation: %+v", adapter.probeOptions)
	}
	if len(adapter.convertOptions) != 1 || !adapter.convertOptions[0].AllowExternalHyperlinks {
		t.Fatalf("conversion did not preserve typed hyperlink policy: %+v", adapter.convertOptions)
	}
	after, err := os.ReadFile(input)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatalf("conversion changed the source EPUB: err=%v", err)
	}
	stat, err := os.Stat(output)
	if err != nil || stat.Size() == 0 {
		t.Fatalf("conversion did not atomically publish output: err=%v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".file2x-") {
			t.Fatalf("conversion leaked transaction data: %s", entry.Name())
		}
	}
}

func TestEPUBExternalHyperlinkOptInDoesNotPermitRemoteImageOrLaunch(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "remote-image.epub")
	writeConvertEPUBWithChapter(t, input, `<html><body><img src="https://attacker.invalid/pixel"/></body></html>`)
	registry := &epubPolicyRegistry{adapter: &fakeAdapter{}}
	_, err := NewService(registry).Plan(context.Background(), input, filepath.Join(dir, "output.pdf"), media.PDF, Options{AllowExternalHyperlinks: true})
	if apperr.KindOf(err) != apperr.KindUnsafeEPUB || registry.calls != 0 || registry.adapter.calls != 0 {
		t.Fatalf("remote image reached engine discovery or launch: err=%v discovery=%d conversion=%d", err, registry.calls, registry.adapter.calls)
	}
}

func TestEPUBHighAssuranceFailsBeforeEngineDiscovery(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "book.epub")
	writeConvertEPUBWithChapter(t, input, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test/passive">link</a></body></html>`)
	registry := &epubFailureRegistry{}
	_, err := NewService(registry).Plan(context.Background(), input, filepath.Join(dir, "output.pdf"), media.PDF, Options{HighAssurance: true, AllowExternalHyperlinks: true})
	if apperr.KindOf(err) != apperr.KindContainment || registry.calls != 0 {
		t.Fatalf("high assurance did not fail before discovery: err=%v calls=%d", err, registry.calls)
	}
}

func TestEPUBPlanUsesStableCalibreFailureKinds(t *testing.T) {
	for failure, want := range map[string]apperr.Kind{
		engine.FailureMissing: apperr.KindCalibreMissing,
		engine.FailureOld:     apperr.KindCalibreOld,
		engine.FailureTrust:   apperr.KindCalibreUntrusted,
	} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "book.epub")
			writeConvertEPUB(t, input)
			registry := &epubFailureRegistry{errorKind: failure}
			_, err := NewService(registry).Plan(context.Background(), input, filepath.Join(dir, "output.pdf"), media.PDF, Options{})
			if apperr.KindOf(err) != want {
				t.Fatalf("kind = %s, want %s: %v", apperr.KindOf(err), want, err)
			}
		})
	}
}

func writeConvertEPUB(t *testing.T, path string) {
	writeConvertEPUBWithChapter(t, path, `<html><body>safe</body></html>`)
}

func writeConvertEPUBWithChapter(t *testing.T, path, chapter string) {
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
		{"META-INF/container.xml", `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, zip.Deflate},
		{"OEBPS/content.opf", `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata/><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`, zip.Deflate},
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

func TestConversionMethodHonorsAutoAndExplicitModes(t *testing.T) {
	compatible := engine.ProbeInfo{Streams: []engine.Stream{{Type: "video", Codec: "h264"}, {Type: "audio", Codec: "aac"}}}
	method, err := conversionMethod(engine.ModeAuto, compatible, media.MKV)
	if err != nil || method != engine.MethodCopy {
		t.Fatalf("auto mode did not select copy: method=%s err=%v", method, err)
	}
	method, err = conversionMethod(engine.ModeTranscode, compatible, media.MKV)
	if err != nil || method != engine.MethodTranscode {
		t.Fatalf("explicit transcode was not honored: method=%s err=%v", method, err)
	}
	incompatible := engine.ProbeInfo{Streams: []engine.Stream{{Type: "video", Codec: "vp9"}, {Type: "audio", Codec: "opus"}}}
	method, err = conversionMethod(engine.ModeAuto, incompatible, media.MP4)
	if err != nil || method != engine.MethodTranscode {
		t.Fatalf("auto mode did not fall back to transcode: method=%s err=%v", method, err)
	}
	if _, err := conversionMethod(engine.ModeCopy, incompatible, media.MP4); apperr.KindOf(err) != apperr.KindUnsupported {
		t.Fatalf("explicit incompatible copy should fail as unsupported, got %v", err)
	}
}

func TestVideoAudioExtractionRequiresAudioAndTranscoding(t *testing.T) {
	for _, target := range []media.Format{media.MP3, media.WAV} {
		for _, mode := range []engine.Mode{engine.ModeAuto, engine.ModeTranscode, engine.ModeCopy} {
			t.Run(string(target)+"/"+string(mode), func(t *testing.T) {
				probe := engine.ProbeInfo{Kind: media.KindVideo, Streams: []engine.Stream{{Type: "video", Codec: "h264"}, {Type: "audio", Codec: "aac"}}}
				method, err := conversionMethod(mode, probe, target)
				if mode == engine.ModeCopy {
					if apperr.KindOf(err) != apperr.KindUnsupported {
						t.Fatalf("audio extraction in copy mode should be unsupported, got %v", err)
					}
					return
				}
				if err != nil || method != engine.MethodTranscode {
					t.Fatalf("audio extraction should transcode: method=%s err=%v", method, err)
				}
				probe.Streams = probe.Streams[:1]
				if _, err := conversionMethod(mode, probe, target); apperr.KindOf(err) != apperr.KindInvalidInput || !strings.Contains(err.Error(), "no audio stream") {
					t.Fatalf("silent video should be rejected clearly, got %v", err)
				}
			})
		}
	}
}

func TestSelectItemsRequiresExplicitPageOrFrame(t *testing.T) {
	route := engine.Route{From: media.PDF, To: media.PNG, Selection: engine.SelectionIfMultiple}
	probe := engine.ProbeInfo{Items: 3, Pages: 3}
	if _, _, err := selectItems(route, probe, 0); apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("expected explicit-selection error, got %v", err)
	}
	selection, preserve, err := selectItems(route, probe, 2)
	if err != nil || selection != 2 || preserve {
		t.Fatalf("unexpected explicit selection: %d %v %v", selection, preserve, err)
	}
}

func TestSelectItemsPreservesMultiItemTargets(t *testing.T) {
	route := engine.Route{From: media.GIF, To: media.PDF, Selection: engine.SelectionPreserve}
	selection, preserve, err := selectItems(route, engine.ProbeInfo{Items: 4, Frames: 4, Animated: true}, 0)
	if err != nil || selection != 0 || !preserve {
		t.Fatalf("unexpected preservation decision: %d %v %v", selection, preserve, err)
	}
}
