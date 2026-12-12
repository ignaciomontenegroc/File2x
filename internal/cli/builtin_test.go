package cli

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func standalone(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FILE2X_HOME", filepath.Join(dir, "empty home"))
	t.Setenv("PATH", t.TempDir())
	return dir
}

func runStandalone(t *testing.T, args ...string) json.RawMessage {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := New(&stdout, &stderr, BuildInfo{}).Execute(t.Context(), append(args, "--json")); err != nil {
		t.Fatalf("file2x %v: %v; %s", args, err, stderr.String())
	}
	var envelope struct {
		OK   bool
		Data json.RawMessage
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil || !envelope.OK || len(envelope.Data) == 0 {
		t.Fatalf("bad response %s", stdout.String())
	}
	return envelope.Data
}

func writeNativeFixture(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func convertStandalone(t *testing.T, source, output string, to media.Format, flags ...string) string {
	t.Helper()
	data := runStandalone(t, append([]string{string(to), source, "--output", output}, flags...)...)
	var results []struct {
		Output, Engine, Method string
		Bytes                  int64
	}
	if err := json.Unmarshal(data, &results); err != nil || len(results) != 1 || results[0].Engine != engine.Builtin || results[0].Output != output || results[0].Bytes < 1 {
		t.Fatalf("bad conversion: %s", data)
	}
	if d, err := media.Detect(output); err != nil || d.Format != to || !d.SignatureMatch {
		t.Fatalf("%s: %+v, %v", output, d, err)
	}
	return results[0].Method
}

func TestStandaloneCatalog(t *testing.T) {
	standalone(t)
	for _, args := range [][]string{{"formats"}, {"doctor"}, {"deps", "status"}} {
		var data struct {
			Engines       []engine.EngineInfo
			Paths, Routes []engine.Path
		}
		if err := json.Unmarshal(runStandalone(t, args...), &data); err != nil {
			t.Fatal(err)
		}
		if len(data.Engines) != 1 || data.Engines[0].Name != engine.Builtin || data.Engines[0].Path != "" || !data.Engines[0].Available {
			t.Fatalf("unexpected dependency: %+v", data.Engines)
		}
		paths := append(data.Paths, data.Routes...)
		seen := map[[2]media.Format]bool{}
		for _, p := range paths {
			k := [2]media.Format{p.From, p.To}
			if seen[k] || p.From == p.To || p.Engine != engine.Builtin || !slices.Equal(p.Requires, []string{engine.Builtin}) {
				t.Fatalf("bad route: %+v", p)
			}
			seen[k] = true
		}
		for _, k := range [][2]media.Format{{media.PNG, media.JPG}, {media.SVG, media.PNG}, {media.GIF, media.PDF}, {media.FLAC, media.WAV}, {media.MP4, media.MOV}} {
			if !seen[k] {
				t.Errorf("missing %v in %v", k, args)
			}
		}
	}
	if _, err := os.Stat(os.Getenv("FILE2X_HOME")); !os.IsNotExist(err) {
		t.Fatal("unexpected setup or cache write")
	}
}

func TestStandaloneImageMatrix(t *testing.T) {
	dir := standalone(t)
	src := image.NewNRGBA(image.Rect(0, 0, 19, 13))
	for y := range 13 {
		for x := range 19 {
			src.SetNRGBA(x, y, color.NRGBA{uint8(13 * x), uint8(17 * y), uint8(x * y), uint8(255 - ((x+y)%4)*70)})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	input := writeNativeFixture(t, filepath.Join(dir, "[á] source.png"), buf.Bytes())
	files := map[media.Format]string{media.PNG: input}
	for _, f := range []media.Format{media.JPG, media.GIF, media.TIFF, media.BMP, media.WebP, media.ICO, media.PDF, media.AVIF, media.HEIC} {
		path := filepath.Join(dir, "example."+string(f))
		convertStandalone(t, input, path, f)
		files[f] = path
	}
	for _, route := range (engine.BuiltinRegistry{}).Discover(t.Context()).Paths() {
		source, ok := files[route.From]
		if !ok {
			continue
		}
		if route.From == media.PNG {
			continue
		}
		t.Run(string(route.From)+"-"+string(route.To), func(t *testing.T) {
			out := filepath.Join(dir, fmt.Sprintf("via-%s.%s", route.From, route.To))
			convertStandalone(t, source, out, route.To)
			if route.To != media.PNG {
				return
			}
			f, err := os.Open(out)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := png.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			if got.Bounds() != src.Bounds() {
				t.Fatalf("dimensions %v", got.Bounds())
			}
			if route.From == media.JPG || route.From == media.GIF || route.From == media.HEIC {
				return
			}
			for y := range 13 {
				for x := range 19 {
					want := src.NRGBAAt(x, y)
					if actual := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA); actual != want {
						t.Fatalf("pixel %d,%d: %v want %v", x, y, actual, want)
					}
				}
			}
		})
	}
	after, err := os.ReadFile(input)
	if err != nil || !bytes.Equal(buf.Bytes(), after) {
		t.Fatal("input changed")
	}
}

func TestStandaloneSelectionAndFailedOverwrite(t *testing.T) {
	dir := standalone(t)
	pal := color.Palette{color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	a := image.NewPaletted(image.Rect(0, 0, 3, 2), pal)
	b := image.NewPaletted(image.Rect(1, 0, 2, 1), pal)
	b.Pix[0] = 1
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{a, b}, Delay: []int{5, 10}}); err != nil {
		t.Fatal(err)
	}
	src := writeNativeFixture(t, filepath.Join(dir, "frames.gif"), buf.Bytes())
	out := writeNativeFixture(t, filepath.Join(dir, "result.png"), []byte("unmodified"))
	for _, args := range [][]string{{"png", src}, {"png", src, "--select", "3"}, {"png", src, "--select", "1", "--width", "900000"}} {
		err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), append(args, "--output", out, "--overwrite", "--json"))
		if err == nil {
			t.Fatalf("unexpected success %v", args)
		}
		if got, _ := os.ReadFile(out); string(got) != "unmodified" {
			t.Fatal("failed overwrite changed destination")
		}
	}
	convertStandalone(t, src, out, media.PNG, "--select", "2", "--overwrite")
	file, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r != 65535 {
		t.Fatal("previous frame missing")
	}
	if _, _, b, _ := img.At(1, 0).RGBA(); b != 65535 {
		t.Fatal("new frame missing")
	}
	pdf := filepath.Join(dir, "frames.pdf")
	convertStandalone(t, src, pdf, media.PDF)
	if !strings.Contains(string(runStandalone(t, "info", pdf)), `"pages":2`) {
		t.Fatal("lost GIF frames")
	}
	convertStandalone(t, pdf, filepath.Join(dir, "page2.png"), media.PNG, "--select", "2")
	avi := filepath.Join(dir, "animation.avi")
	if got := convertStandalone(t, src, avi, media.AVI, "--mode", "transcode", "--width", "30"); got != "transcode" {
		t.Fatalf("expected a frame conversion, got %s", got)
	}
	var info struct{ Metadata engine.ProbeInfo }
	if err := json.Unmarshal(runStandalone(t, "info", avi), &info); err != nil {
		t.Fatal(err)
	}
	clip := info.Metadata
	if clip.Width != 30 || clip.Height != 20 || clip.Frames != 3 || math.Abs(clip.Duration-0.15) > 0.001 {
		t.Fatalf("fixed-rate AVI did not preserve timing or dimensions: %+v", clip)
	}
	mov, mp4 := filepath.Join(dir, "frame.mov"), filepath.Join(dir, "frame.mp4")
	convertStandalone(t, avi, mov, media.MOV)
	if method := convertStandalone(t, mov, mp4, media.MP4); method != "transcode" {
		t.Fatalf("expected Motion JPEG transcode, got %s", method)
	}
	convertStandalone(t, mp4, filepath.Join(dir, "resized.mov"), media.MOV, "--width", "18", "--mode", "transcode")
}

func TestStandaloneLossyWebP(t *testing.T) {
	dir := standalone(t)
	img := image.NewNRGBA(image.Rect(0, 0, 39, 27))
	for y := range 27 {
		for x := range 39 {
			img.SetNRGBA(x, y, color.NRGBA{R: byte(6 * x), G: byte(8 * y), B: 100, A: byte(64 + 4*x)})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src := writeNativeFixture(t, filepath.Join(dir, "original.png"), buf.Bytes())
	for _, quality := range []string{"0", "-1", "101"} {
		if err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), []string{"webp", src, "--webp-quality", quality, "--json"}); apperr.KindOf(err) != apperr.KindInvalidInput {
			t.Fatalf("invalid quality %s: %v", quality, err)
		}
	}
	webp := filepath.Join(dir, "lossy.webp")
	convertStandalone(t, src, webp, media.WebP, "--webp-quality", "90")
	data, err := os.ReadFile(webp)
	if err != nil || !bytes.Contains(data, []byte("VP8 ")) || !bytes.Contains(data, []byte("ALPH")) {
		t.Fatalf("expected lossy WebP with alpha, got %v", err)
	}
	out := filepath.Join(dir, "decoded.png")
	convertStandalone(t, webp, out, media.PNG)
	data, err = os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	result, err := png.Decode(bytes.NewReader(data))
	if err != nil || result.Bounds() != img.Bounds() {
		t.Fatalf("invalid decoded dimensions: %v", err)
	}
	var difference float64
	for y := range 27 {
		for x := range 39 {
			want := img.NRGBAAt(x, y)
			got := color.NRGBAModel.Convert(result.At(x, y)).(color.NRGBA)
			if got.A != want.A {
				t.Fatalf("alpha changed at (%d,%d)", x, y)
			}
			difference += math.Abs(float64(got.R)-float64(want.R)) + math.Abs(float64(got.G)-float64(want.G)) + math.Abs(float64(got.B)-float64(want.B))
		}
	}
	if mean := difference / (39 * 27 * 3); mean > 10 {
		t.Fatalf("excessive average channel error: %.2f", mean)
	}
}

func TestStandaloneMP3(t *testing.T) {
	dir := standalone(t)
	in := standaloneWave()
	le := binary.LittleEndian
	for offset := 44; offset < len(in); offset += 2 {
		sample := int16(16000 * math.Sin(2*math.Pi*440*float64((offset-44)/2)/44100))
		le.PutUint16(in[offset:], uint16(sample))
	}
	src := writeNativeFixture(t, filepath.Join(dir, "tone.wav"), in)
	mp3 := filepath.Join(dir, "tone.mp3")
	convertStandalone(t, src, mp3, media.MP3)
	out := filepath.Join(dir, "decoded.wav")
	convertStandalone(t, mp3, out, media.WAV)
	got, err := os.ReadFile(out)
	if err != nil || len(got) != len(in) {
		t.Fatalf("decoded WAV length %d, want %d: %v", len(got), len(in), err)
	}
	var energy, noise float64
	for offset := 44; offset < len(in); offset += 2 {
		x := float64(int16(le.Uint16(in[offset:])))
		y := float64(int16(le.Uint16(got[offset:])))
		energy += x * x
		noise += (x - y) * (x - y)
	}
	if snr := 10 * math.Log10(energy/noise); snr < 25 {
		t.Fatalf("poor tone reconstruction or shifted signal: %.2f dB", snr)
	}
}

func TestStandaloneDocuments(t *testing.T) {
	dir := standalone(t)
	for _, format := range []media.Format{media.DOCX, media.XLSX, media.PPTX, media.EPUB} {
		t.Run(string(format), func(t *testing.T) {
			src := filepath.Join("..", "media", "testdata", "strict", "hyperlink."+string(format))
			flags := []string{"--office-allow-https-hyperlinks=true"}
			label := "Strict Office hyperlink"
			if format == media.EPUB {
				src = filepath.Join(dir, "book.epub")
				writeCLIValidEPUB(t, src)
				flags, label = nil, "Hello"
			}
			out := filepath.Join(dir, string(format)+".pdf")
			convertStandalone(t, src, out, media.PDF, flags...)
			data, err := os.ReadFile(out)
			if err != nil || !bytes.Contains(data, []byte("("+label+") Tj")) || bytes.Contains(data, []byte("example.test")) {
				t.Fatalf("missing searchable label or retained link: %v", err)
			}
			var info struct{ Targets []media.Format }
			if err := json.Unmarshal(runStandalone(t, "info", out), &info); err != nil || !slices.Contains(info.Targets, media.PNG) {
				t.Fatalf("missing text PDF rendering route: %v, %v", info.Targets, err)
			}
			preview := out + ".png"
			convertStandalone(t, out, preview, media.PNG, "--width", "420", "--density", "72")
			raw, err := os.ReadFile(preview)
			if err != nil {
				t.Fatal(err)
			}
			page, err := png.Decode(bytes.NewReader(raw))
			if err != nil || page.Bounds().Dx() != 420 {
				t.Fatalf("invalid preview: %v", err)
			}
			ink := 0
			for y := range page.Bounds().Dy() {
				for x := range page.Bounds().Dx() {
					r, g, b, a := page.At(x, y).RGBA()
					if a > 0 && min(r, g, b) < 0xc000 {
						ink++
					}
				}
			}
			if ink < 8 {
				t.Fatal("rendered document page is blank")
			}
		})
	}
}

func standaloneWave() []byte {
	wave := make([]byte, 44+8820)
	copy(wave, "RIFF")
	copy(wave[8:], "WAVEfmt ")
	copy(wave[36:], "data")
	le := binary.LittleEndian
	le.PutUint32(wave[4:], uint32(len(wave)-8))
	le.PutUint32(wave[16:], 16)
	le.PutUint16(wave[20:], 1)
	le.PutUint16(wave[22:], 1)
	le.PutUint32(wave[24:], 44100)
	le.PutUint32(wave[28:], 88200)
	le.PutUint16(wave[32:], 2)
	le.PutUint16(wave[34:], 16)
	le.PutUint32(wave[40:], uint32(len(wave)-44))
	for i := 44; i < len(wave); i++ {
		wave[i] = byte(i * 3)
	}
	return wave
}

func TestStandaloneMedia(t *testing.T) {
	dir := standalone(t)
	for _, pair := range [][2]media.Format{{media.MP4, media.MOV}, {media.MOV, media.MP4}, {media.MKV, media.WebM}, {media.WebM, media.MKV}, {media.MP4, media.M4A}, {media.MOV, media.M4A}} {
		src := filepath.Join("..", "nativevideo", "testdata", "clip."+string(pair[0]))
		data := runStandalone(t, "info", src)
		var info struct{ Targets []media.Format }
		if err := json.Unmarshal(data, &info); err != nil || !slices.Contains(info.Targets, pair[1]) {
			t.Fatalf("missing target: %s", data)
		}
		out := filepath.Join(dir, string(pair[0])+"."+string(pair[1]))
		if method := convertStandalone(t, src, out, pair[1]); method != "copy" {
			t.Fatalf("remux reported %s", method)
		}
		if pair[1] == media.M4A {
			adts := out + ".aac"
			convertStandalone(t, out, adts, media.AAC)
			convertStandalone(t, adts, adts+".m4a", media.M4A)
		}
	}
	wave := standaloneWave()
	src := writeNativeFixture(t, filepath.Join(dir, "audio.wav"), wave)
	for _, to := range []media.Format{media.FLAC, media.AIFF, media.WAV} {
		out := filepath.Join(dir, "audio-via."+string(to))
		convertStandalone(t, src, out, to)
		src = out
	}
	got, err := os.ReadFile(src)
	if err != nil || !bytes.HasSuffix(got, wave[44:]) {
		t.Fatal("PCM samples changed")
	}
}

func TestStandaloneUnsupportedAndTimeout(t *testing.T) {
	dir := standalone(t)
	video := filepath.Join("..", "nativevideo", "testdata", "clip.mp4")
	for _, args := range [][]string{{"--width", "50"}, {"--mode", "transcode"}} {
		out := filepath.Join(dir, "incompatible.mov")
		err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), append([]string{"mov", video, "-o", out, "--json"}, args...))
		if apperr.KindOf(err) != apperr.KindUnsupported {
			t.Fatalf("remux ignored %v: %v", args, err)
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Fatalf("unexpected output for %v", args)
		}
	}
	src := writeNativeFixture(t, filepath.Join(dir, "not-a-codec.mp3"), []byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
	err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(t.Context(), []string{"wav", src, "--json"})
	if apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("should reject a truncated MP3 before conversion: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(ctx, []string{"mov", filepath.Join("..", "nativevideo", "testdata", "clip.mp4"), "-o", filepath.Join(dir, "canceled.mov"), "--json"})
	if apperr.KindOf(err) != apperr.KindTimeout {
		t.Fatalf("expected timeout: %v", err)
	}
}
