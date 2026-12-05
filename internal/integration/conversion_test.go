package integration

import (
	"archive/zip"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/deps"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func liveService(t *testing.T) (*convertx.Service, *engine.Registry) {
	t.Helper()
	root, err := deps.DefaultRoot()
	if err != nil {
		t.Fatalf("resolve File2X user directory: %v", err)
	}
	manager := deps.NewManager(root)
	registry := engine.NewRegistry(processx.DirectRunner{}, engine.Options{
		ExtraSearchDirsProvider: manager.BinDirs,
		Timeout:                 30 * time.Second,
		TrustProvider: func(name, path string) engine.TrustInfo {
			trust := manager.ManagedExecutableTrust(name, path)
			return engine.TrustInfo{
				Status:              string(trust.Status),
				Receipt:             trust.ReceiptPath,
				Source:              trust.Source,
				Signer:              trust.Signer,
				Verification:        trust.Verification,
				VerificationReceipt: trust.VerificationReceipt,
				ArtifactSHA256:      trust.ArtifactSHA256,
				Error:               trust.Error,
			}
		},
	})
	return convertx.NewService(registry), registry
}

func trustedLiveService(t *testing.T) (*convertx.Service, *engine.Registry) {
	t.Helper()
	root, err := deps.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	manager := deps.NewManager(root)
	registry := engine.NewRegistry(processx.DirectRunner{}, engine.Options{
		ExtraSearchDirsProvider: manager.BinDirs,
		Timeout:                 30 * time.Second,
		TrustProvider: func(name, path string) engine.TrustInfo {
			trust := manager.ManagedExecutableTrust(name, path)
			return engine.TrustInfo{
				Status: string(trust.Status), Receipt: trust.ReceiptPath, Source: trust.Source,
				Signer: trust.Signer, Verification: trust.Verification, VerificationReceipt: trust.VerificationReceipt,
				ArtifactSHA256: trust.ArtifactSHA256, Error: trust.Error,
			}
		},
	})
	return convertx.NewService(registry), registry
}

func TestLiveFFmpegAudioConversion(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.FFmpeg)
	requireLiveEngine(t, info)
	dir := t.TempDir()
	input := filepath.Join(dir, "tone with spaces ü.wav")
	fixtureCtx, fixtureCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer fixtureCancel()
	generate := exec.CommandContext(fixtureCtx, info.Path, "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.2", "-y", input)
	if data, err := generate.CombinedOutput(); err != nil {
		liveUnavailable(t, "FFmpeg audio fixture codec unavailable: %v: %s", err, data)
	}
	testFormatCycle(t, ctx, service, info, input, media.WAV, []media.Format{media.FLAC, media.MP3, media.AAC, media.OGG, media.M4A, media.AIFF, media.Opus, media.WAV})
}

func TestLiveFFmpegVideoConversion(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.FFmpeg)
	requireLiveEngine(t, info)
	dir := t.TempDir()
	input := filepath.Join(dir, "clip.mp4")
	fixtureCtx, fixtureCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer fixtureCancel()
	generate := exec.CommandContext(fixtureCtx, info.Path, "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=64x64:d=0.2", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", input)
	if data, err := generate.CombinedOutput(); err != nil {
		liveUnavailable(t, "FFmpeg video fixture codec unavailable: %v: %s", err, data)
	}
	remuxOutput := filepath.Join(dir, "auto-remux.mkv")
	plan, err := service.Plan(ctx, input, remuxOutput, media.MKV, convertx.Options{Mode: engine.ModeAuto, Speed: engine.SpeedFast})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Method != engine.MethodCopy {
		t.Fatalf("auto mode selected %s, want copy", plan.Method)
	}
	result, err := service.Execute(ctx, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Method != engine.MethodCopy || result.Bytes <= 0 || result.Timings.TotalMS <= 0 {
		t.Fatalf("unexpected remux result: %+v", result)
	}
	testFormatCycle(t, ctx, service, info, input, media.MP4, []media.Format{media.MOV, media.MKV, media.WebM, media.AVI, media.MPG, media.MP4})
}

func TestLiveImageMagickConversion(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.ImageMagick)
	requireLiveEngine(t, info)
	dir := t.TempDir()
	input := filepath.Join(dir, "pixel.png")
	file, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	if err := png.Encode(file, img); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if info.SupportsWrite(media.WebP) {
		fastOutput := filepath.Join(dir, "fast.webp")
		plan, err := service.Plan(ctx, input, fastOutput, media.WebP, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedFast})
		if err != nil {
			t.Fatal(err)
		}
		result, err := service.Execute(ctx, plan, false)
		if err != nil {
			t.Fatal(err)
		}
		if result.Speed != engine.SpeedFast || result.Bytes <= 0 {
			t.Fatalf("unexpected fast image result: %+v", result)
		}
	}
	testFormatCycle(t, ctx, service, info, input, media.PNG, []media.Format{media.JPG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.HEIC, media.HEIF, media.PNG})
}

func TestLiveImageMagickEstimateAccuracy(t *testing.T) {
	if os.Getenv("FILE2X_LIVE_ETA_TEST") != "1" {
		t.Skip("set FILE2X_LIVE_ETA_TEST=1 to run timing-sensitive ETA benchmarks")
	}
	if _, err := exec.LookPath("magick"); err != nil {
		t.Skip("ImageMagick unavailable")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "eta-source.png")
	file, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4096, 3072))
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: uint8(x + y), A: 255})
		}
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.ImageMagick)
	if !info.Available || !info.SupportsWrite(media.WebP) {
		t.Skip("ImageMagick WebP route unavailable")
	}
	plan, err := service.Plan(ctx, input, filepath.Join(dir, "eta-output.webp"), media.WebP, convertx.Options{Speed: engine.SpeedBalanced})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ImageMagick planning timings: %+v", plan.Timings)
	estimate := convertx.EstimateDuration(plan)
	started := time.Now()
	if _, err := service.Execute(ctx, plan, false); err != nil {
		t.Fatal(err)
	}
	actual := time.Since(started)
	assertRealisticEstimate(t, estimate, actual)
}

func TestLiveFFmpegEstimateAccuracy(t *testing.T) {
	if os.Getenv("FILE2X_LIVE_ETA_TEST") != "1" {
		t.Skip("set FILE2X_LIVE_ETA_TEST=1 to run timing-sensitive ETA benchmarks")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	dir := t.TempDir()
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.FFmpeg)
	if !info.Available {
		t.Skipf("FFmpeg probe unavailable: %s", info.Error)
	}

	t.Run("audio", func(t *testing.T) {
		input := filepath.Join(dir, "eta-audio.wav")
		generate := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=120", "-y", input)
		if data, err := generate.CombinedOutput(); err != nil {
			t.Skipf("audio fixture unavailable: %v: %s", err, data)
		}
		plan, err := service.Plan(ctx, input, filepath.Join(dir, "eta-audio.mp3"), media.MP3, convertx.Options{Speed: engine.SpeedBalanced})
		if err != nil {
			t.Fatal(err)
		}
		estimate := convertx.EstimateDuration(plan)
		started := time.Now()
		if _, err := service.Execute(ctx, plan, false); err != nil {
			t.Fatal(err)
		}
		assertRealisticEstimate(t, estimate, time.Since(started))
	})

	t.Run("video", func(t *testing.T) {
		input := filepath.Join(dir, "eta-video.mp4")
		generate := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30:duration=8", "-an", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-y", input)
		if data, err := generate.CombinedOutput(); err != nil {
			t.Skipf("video fixture unavailable: %v: %s", err, data)
		}
		plan, err := service.Plan(ctx, input, filepath.Join(dir, "eta-video.webm"), media.WebM, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced})
		if err != nil {
			t.Fatal(err)
		}
		estimate := convertx.EstimateDuration(plan)
		started := time.Now()
		if _, err := service.Execute(ctx, plan, false); err != nil {
			t.Fatal(err)
		}
		assertRealisticEstimate(t, estimate, time.Since(started))
	})
}

func TestLiveDocumentEstimateAccuracy(t *testing.T) {
	if os.Getenv("FILE2X_LIVE_ETA_TEST") != "1" {
		t.Skip("set FILE2X_LIVE_ETA_TEST=1 to run timing-sensitive ETA benchmarks")
	}
	dir := t.TempDir()
	service, registry := trustedLiveService(t)

	t.Run("docx", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if info := registry.DiscoverEngine(ctx, engine.LibreOffice); !info.Available {
			t.Skipf("LibreOffice unavailable: %s", info.Error)
		}
		input := filepath.Join(dir, "eta-document.docx")
		writeIntegrationDOCX(t, input)
		plan, err := service.Plan(ctx, input, filepath.Join(dir, "eta-document.pdf"), media.PDF, convertx.Options{Speed: engine.SpeedBalanced})
		if err != nil {
			t.Fatal(err)
		}
		estimate := convertx.EstimateDuration(plan)
		started := time.Now()
		result, err := service.Execute(ctx, plan, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("DOCX timings: plan=%+v result=%+v", plan.Timings, result.Timings)
		assertRealisticEstimate(t, estimate, time.Since(started))
	})

	t.Run("epub", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if info := registry.DiscoverEngine(ctx, engine.Calibre); !info.Available {
			t.Skipf("Calibre unavailable: %s", info.Error)
		}
		input := filepath.Join(dir, "eta-book.epub")
		writeIntegrationEPUB(t, input)
		plan, err := service.Plan(ctx, input, filepath.Join(dir, "eta-book.pdf"), media.PDF, convertx.Options{Speed: engine.SpeedBalanced})
		if err != nil {
			t.Fatal(err)
		}
		estimate := convertx.EstimateDuration(plan)
		started := time.Now()
		result, err := service.Execute(ctx, plan, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("EPUB timings: plan=%+v result=%+v", plan.Timings, result.Timings)
		assertRealisticEstimate(t, estimate, time.Since(started))
	})
}

func writeIntegrationDOCX(t *testing.T, path string) {
	t.Helper()
	writeIntegrationZIP(t, path, []integrationZIPEntry{
		{name: "[Content_Types].xml", content: `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{name: "_rels/.rels", content: `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{name: "word/document.xml", content: `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>File2X ETA benchmark</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`},
	})
}

func writeIntegrationEPUB(t *testing.T, path string) {
	t.Helper()
	writeIntegrationZIP(t, path, []integrationZIPEntry{
		{name: "mimetype", content: "application/epub+zip", method: zip.Store},
		{name: "META-INF/container.xml", content: `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{name: "OEBPS/content.opf", content: `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="book-id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="book-id">file2x-eta</dc:identifier><dc:title>File2X ETA benchmark</dc:title><dc:language>en</dc:language></metadata><manifest><item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="chapter"/></spine></package>`},
		{name: "OEBPS/chapter.xhtml", content: `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>ETA</title></head><body><h1>File2X ETA benchmark</h1><p>Generated fixture.</p></body></html>`},
	})
}

type integrationZIPEntry struct {
	name, content string
	method        uint16
}

func writeIntegrationZIP(t *testing.T, path string, entries []integrationZIPEntry) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, item := range entries {
		method := item.method
		if method == 0 && item.name != "mimetype" {
			method = zip.Deflate
		}
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: item.name, Method: method})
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

func assertRealisticEstimate(t *testing.T, estimate, actual time.Duration) {
	t.Helper()
	errorRatio := math.Abs(estimate.Seconds()-actual.Seconds()) / math.Max(actual.Seconds(), 0.001)
	lower, upper := convertx.EstimateWindow(estimate)
	t.Logf("ETA benchmark: window=%s..%s central=%s actual=%s relative_error=%.1f%%", lower, upper, estimate, actual.Round(time.Millisecond), errorRatio*100)
	if actual < lower || actual > upper {
		t.Fatalf("measured execution %s is outside ETA window %s..%s", actual, lower, upper)
	}
}

func TestLiveImageMagickSVGPSDAndAnimatedSelection(t *testing.T) {
	requireLiveTests(t)
	dir := t.TempDir()
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info := registry.DiscoverEngine(ctx, engine.ImageMagick)
	requireLiveEngine(t, info)
	magick := info.Path

	svgInput := filepath.Join(dir, "safe diagram.svg")
	if err := os.WriteFile(svgInput, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10"><rect width="10" height="10" fill="blue"/></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}
	svgOutput := filepath.Join(dir, "safe diagram.png")
	plan, err := service.Plan(ctx, svgInput, svgOutput, media.PNG, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced, Density: 144})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(ctx, plan, false); err != nil {
		t.Fatal(err)
	}

	svgPNG, err := os.Open(svgOutput)
	if err != nil {
		t.Fatal(err)
	}
	defer svgPNG.Close()
	rendered, err := png.Decode(svgPNG)
	if err != nil {
		t.Fatal(err)
	}
	bounds := rendered.Bounds()
	if _, _, _, alpha := rendered.At(bounds.Min.X+bounds.Dx()*3/4, bounds.Min.Y+bounds.Dy()/2).RGBA(); alpha != 0 {
		t.Fatalf("SVG background alpha = %d, want 0", alpha)
	}
	if r, g, b, alpha := rendered.At(bounds.Min.X+bounds.Dx()/4, bounds.Min.Y+bounds.Dy()/2).RGBA(); r != 0 || g != 0 || b != 0xffff || alpha != 0xffff {
		t.Fatalf("SVG foreground RGBA = (%d, %d, %d, %d), want opaque blue", r, g, b, alpha)
	}

	psdInput := filepath.Join(dir, "layered fixture.psd")
	generatePSD := exec.CommandContext(ctx, magick, "-size", "4x4", "xc:red", psdInput)
	if data, err := generatePSD.CombinedOutput(); err != nil {
		liveUnavailable(t, "ImageMagick PSD fixture unavailable: %v: %s", err, data)
	}
	psdOutput := filepath.Join(dir, "flattened.webp")
	plan, err = service.Plan(ctx, psdInput, psdOutput, media.WebP, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(ctx, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Limitations) == 0 {
		t.Fatal("PSD result did not report layer flattening")
	}

	gifInput := filepath.Join(dir, "animated.gif")
	generateGIF := exec.CommandContext(ctx, magick, "-size", "3x3", "xc:red", "-size", "3x3", "xc:blue", "-delay", "10", "-loop", "0", gifInput)
	if data, err := generateGIF.CombinedOutput(); err != nil {
		liveUnavailable(t, "ImageMagick animated GIF fixture unavailable: %v: %s", err, data)
	}
	gifOutput := filepath.Join(dir, "frame.png")
	if _, err := service.Plan(ctx, gifInput, gifOutput, media.PNG, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced}); apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("animated GIF should require explicit selection, got %v", err)
	}
	plan, err = service.Plan(ctx, gifInput, gifOutput, media.PNG, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced, Selection: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(ctx, plan, false); err != nil {
		t.Fatal(err)
	}
}

func testFormatCycle(t *testing.T, ctx context.Context, service *convertx.Service, info engine.EngineInfo, input string, source media.Format, targets []media.Format) {
	t.Helper()
	currentPath, currentFormat := input, source
	tested := map[media.Format]bool{source: true}
	step := 0
	for _, target := range targets {
		if currentFormat == target || !info.SupportsRead(currentFormat) || !info.SupportsWrite(target) {
			continue
		}
		step++
		output := filepath.Join(filepath.Dir(input), fmt.Sprintf("step-%02d.%s", step, target))
		plan, err := service.Plan(ctx, currentPath, output, target, convertx.Options{Mode: engine.ModeTranscode, Speed: engine.SpeedBalanced})
		if err != nil {
			t.Fatalf("plan %s to %s: %v", currentFormat, target, err)
		}
		var progress []convertx.Progress
		result, err := service.ExecuteWithProgress(ctx, plan, false, func(update convertx.Progress) {
			progress = append(progress, update)
		})
		if err != nil {
			t.Fatalf("convert %s to %s: %v", currentFormat, target, err)
		}
		if len(progress) == 0 || progress[0].Fraction != 0 || progress[len(progress)-1].Fraction != 1 {
			t.Fatalf("incomplete %s progress: %#v", target, progress)
		}
		for index := 1; index < len(progress); index++ {
			if progress[index].Fraction < progress[index-1].Fraction {
				t.Fatalf("%s progress moved backward: %#v", target, progress)
			}
		}
		if info.Name == engine.FFmpeg && plan.Probe.Duration > 0 {
			hasTimedUpdate := false
			for _, update := range progress {
				hasTimedUpdate = hasTimedUpdate || (update.Fraction > 0.05 && update.Fraction < 0.85)
			}
			if !hasTimedUpdate {
				t.Fatalf("%s conversion did not stream FFmpeg timestamp progress: %#v", target, progress)
			}
		}
		if result.Bytes <= 0 {
			t.Fatalf("empty %s output", target)
		}
		tested[currentFormat], tested[target] = true, true
		currentPath, currentFormat = output, target
	}
	for format, capability := range info.Capabilities {
		if format.Kind() == source.Kind() && capability.Read && capability.Write && declaredTarget(format, source.Kind()) && !tested[format] {
			t.Errorf("runtime advertises %s read/write support without a tested cycle path", format)
		}
	}
}

func declaredTarget(format media.Format, kind media.Kind) bool {
	for _, route := range engine.Routes() {
		if route.To == format && route.From.Kind() == kind {
			return true
		}
	}
	return false
}

func requireLiveTests(t *testing.T) {
	t.Helper()
	if os.Getenv("FILE2X_LIVE_TEST") != "1" {
		t.Skip("live engine tests are disabled; run go run ./tools/testsuite live")
	}
}

func requireLiveEngine(t *testing.T, info engine.EngineInfo) {
	t.Helper()
	if !info.Available {
		liveUnavailable(t, "%s unavailable: %s", info.Name, info.Error)
	}
}

func liveUnavailable(t *testing.T, format string, args ...any) {
	t.Helper()
	message := fmt.Sprintf(format, args...)
	if os.Getenv("FILE2X_LIVE_REQUIRED") == "1" {
		t.Fatal(message)
	}
	t.Skip(message)
}
