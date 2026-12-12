package cli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// TestExecutableCatalog is run after building the standalone CLI on each CI host.
// Use the binary's advertised paths so a new route must also supply a usable fixture.
func TestExecutableCatalog(t *testing.T) {
	if os.Getenv("FILE2X_TEST_EXECUTABLE") != "1" {
		t.Skip("requires the CI standalone build")
	}
	name := "file2x"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin, err := filepath.Abs(filepath.Join("..", "..", ".verification", "standalone", name))
	if err != nil {
		t.Fatal(err)
	}
	dir := standalone(t)
	t.Setenv("PATH", "")
	run := func(t *testing.T, dst any, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), bin, append(args, "--json")...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("file2x %v: %v\n%s\n%s", args, err, stderr.Bytes(), b)
		}
		var reply struct {
			OK   bool
			Data json.RawMessage
		}
		if err := json.Unmarshal(b, &reply); err != nil || !reply.OK {
			t.Fatalf("bad result: %s", b)
		}
		if err := json.Unmarshal(reply.Data, dst); err != nil {
			t.Fatal(err)
		}
	}
	var catalog struct{ Paths []engine.Path }
	run(t, &catalog, "formats")
	if len(catalog.Paths) == 0 {
		t.Fatal("empty catalog")
	}
	sources := executableSources(t, dir)
	for _, pair := range [][2]media.Format{
		{media.SVG, media.PNG}, {media.PNG, media.JPG}, {media.PNG, media.WebP},
		{media.PNG, media.TIFF}, {media.PNG, media.ICO}, {media.PNG, media.PDF},
		{media.PNG, media.BMP}, {media.PNG, media.GIF}, {media.WAV, media.AIFF},
		{media.WAV, media.FLAC}, {media.MOV, media.M4A}, {media.M4A, media.AAC},
		{media.PNG, media.HEIC}, {media.PNG, media.AVIF}, {media.WAV, media.MP3}, {media.GIF, media.AVI},
	} {
		from, to := pair[0], pair[1]
		sources[to] = filepath.Join(dir, "seed."+string(to))
		var result []json.RawMessage
		run(t, &result, string(to), sources[from], "-o", sources[to])
	}
	// Our remux fixtures have AAC audio and transform-coded H.264. For
	// frame-based routes use silent streams from the actual frame encoder.
	frameSources := map[media.Format]string{}
	for _, format := range []media.Format{media.MP4, media.MOV} {
		frameSources[format] = filepath.Join(dir, "decoded."+string(format))
		var result []json.RawMessage
		run(t, &result, string(format), sources[media.GIF], "-o", frameSources[format])
	}
	seen := map[string]bool{}
	for _, p := range catalog.Paths {
		key := string(p.From) + "-to-" + string(p.To)
		if seen[key] || p.Engine != engine.Builtin || sources[p.From] == "" {
			t.Fatalf("duplicate, external or untested route %s", key)
		}
		seen[key] = true
		t.Run(key, func(t *testing.T) {
			output := filepath.Join(dir, key+"."+string(p.To))
			source := sources[p.From]
			if frames := frameSources[p.From]; frames != "" && (p.To == media.GIF || p.To == media.AVI) {
				source = frames
			}
			args := []string{string(p.To), source, "-o", output}
			if slices.Contains([]media.Format{media.DOCX, media.XLSX, media.PPTX}, p.From) {
				args = append(args, "--office-allow-https-hyperlinks=true")
			}
			var rows []struct {
				Source, Target media.Format
				Engine         string
				Bytes          int64
			}
			run(t, &rows, args...)
			stat, err := os.Stat(output)
			if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
				t.Fatalf("missing output: %v", err)
			}
			if len(rows) != 1 || rows[0].Source != p.From || rows[0].Target != p.To || rows[0].Engine != engine.Builtin || rows[0].Bytes != stat.Size() {
				t.Fatalf("unexpected result %+v", rows)
			}
			d, err := media.Detect(output)
			if err != nil || !d.SignatureMatch || d.Format != p.To {
				t.Fatalf("invalid output: %+v, %v", d, err)
			}
		})
	}
	if _, err := os.Stat(os.Getenv("FILE2X_HOME")); !os.IsNotExist(err) {
		t.Fatal("the CLI created a dependency or settings directory")
	}
	t.Logf("exercised %d routes on %s/%s with PATH empty", len(seen), runtime.GOOS, runtime.GOARCH)
}

func executableSources(t *testing.T, dir string) map[media.Format]string {
	t.Helper()
	src := map[media.Format]string{}
	for _, format := range []media.Format{media.DOCX, media.XLSX, media.PPTX} {
		src[format] = filepath.Join("..", "media", "testdata", "strict", "hyperlink."+string(format))
	}
	for _, format := range []media.Format{media.MP4, media.MOV, media.MKV, media.WebM} {
		src[format] = filepath.Join("..", "nativevideo", "testdata", "clip."+string(format))
	}
	src[media.EPUB] = filepath.Join(dir, "book.epub")
	writeCLIValidEPUB(t, src[media.EPUB])
	src[media.SVG] = writeNativeFixture(t, filepath.Join(dir, "[círculo].svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 48"><rect width="80" height="48" fill="white"/><circle cx="46" cy="25" r="20" fill="#2455ff"/></svg>`))
	var psd bytes.Buffer
	psd.WriteString("8BPS")
	for _, v := range []any{uint16(1), [6]byte{}, uint16(3), uint32(1), uint32(2), uint16(8), uint16(3), [3]uint32{}, uint16(0)} {
		if err := binary.Write(&psd, binary.BigEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	psd.Write([]byte{255, 7, 0, 15, 0, 33})
	src[media.PSD] = writeNativeFixture(t, filepath.Join(dir, "layers.psd"), psd.Bytes())
	src[media.WAV] = writeNativeFixture(t, filepath.Join(dir, "tone.wav"), standaloneWave())
	return src
}
