package engine

import (
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func TestImageMagickProbePlacesIdentifyBeforeGlobalOptions(t *testing.T) {
	input := filepath.Join(t.TempDir(), "pixel.png")
	if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{result: processx.Result{Stdout: "1|2|3\n"}}
	adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}

	info, err := adapter.Probe(context.Background(), input, media.PNG, ProbeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 2 || info.Height != 3 {
		t.Fatalf("unexpected dimensions: %+v", info)
	}
	if len(runner.args) == 0 || runner.args[0] != "identify" {
		t.Fatalf("ImageMagick subcommand must precede global options: %#v", runner.args)
	}
	if runner.args[len(runner.args)-1] != input {
		t.Fatalf("probe must inspect every image item: %#v", runner.args)
	}
}

func TestImageMagickValidatesPNGAndJPEGOutputsWithoutAnotherProcess(t *testing.T) {
	for _, test := range []struct {
		name   string
		format media.Format
		write  func(*os.File) error
	}{
		{name: "png", format: media.PNG, write: func(file *os.File) error { return png.Encode(file, image.NewRGBA(image.Rect(0, 0, 3, 2))) }},
		{name: "jpg", format: media.JPG, write: func(file *os.File) error { return jpeg.Encode(file, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output."+test.name)
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := test.write(file); err != nil {
				_ = file.Close()
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			runner := &recordingRunner{}
			adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}
			info, err := adapter.Probe(context.Background(), path, test.format, ProbeOptions{OutputValidation: true})
			if err != nil {
				t.Fatal(err)
			}
			if info.Width <= 0 || info.Height <= 0 || runner.calls != 0 {
				t.Fatalf("native output validation did not take the fast path: info=%+v calls=%d", info, runner.calls)
			}
		})
	}
}

func TestImageMagickNativeOutputValidationFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "truncated.png")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}
	if _, err := adapter.Probe(context.Background(), path, media.PNG, ProbeOptions{OutputValidation: true}); err == nil {
		t.Fatal("truncated native output was accepted")
	}
	if runner.calls != 0 {
		t.Fatalf("invalid native output fell back to an engine process: %d calls", runner.calls)
	}
}

func TestImageMagickRejectsBracketCharactersInInputPath(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "frame[0].png")
	output := filepath.Join(dir, "output.png")
	adapter := &imageMagickAdapter{runner: &recordingRunner{}, info: EngineInfo{Path: "magick"}}

	err := adapter.Convert(context.Background(), input, output, media.PNG, media.JPG, ConversionOptions{Method: MethodTranscode, Speed: SpeedBalanced})
	if apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("expected invalid_input, got %v", err)
	}
	if _, err := adapter.Probe(context.Background(), input, media.PNG, ProbeOptions{}); apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("probe expected invalid_input, got %v", err)
	}
	if _, err := BuildArguments(EngineInfo{Name: ImageMagick}, input, output, media.PNG, media.JPG); apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("BuildArguments expected invalid_input, got %v", err)
	}
}

func TestImageMagickConvertUsesExplicitSelection(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "multi-image.heic")
	output := filepath.Join(dir, "output.png")
	runner := &recordingRunner{}
	adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}

	if err := adapter.Convert(context.Background(), input, output, media.HEIC, media.PNG, ConversionOptions{Method: MethodTranscode, Speed: SpeedBalanced, Selection: 2}); err != nil {
		t.Fatal(err)
	}
	if len(runner.args) < 2 || runner.args[len(runner.args)-2] != input+"[1]" {
		t.Fatalf("conversion must use the requested 1-based image selection: %#v", runner.args)
	}
}

func TestImageMagickReadsSVGWithTransparentBackgroundForPNG(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "diagram.svg")
	output := filepath.Join(dir, "diagram.png")
	runner := &recordingRunner{}
	adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}

	if err := adapter.Convert(context.Background(), input, output, media.SVG, media.PNG, ConversionOptions{Density: 144}); err != nil {
		t.Fatal(err)
	}
	inputIndex := slices.Index(runner.args, input)
	if inputIndex < 0 || !containsAdjacent(runner.args[:inputIndex], "-background", "none") {
		t.Fatalf("transparent background must be set before reading SVG: %#v", runner.args)
	}
}

func TestFFmpegVideoConversionSelectsVideoAndOptionalAudio(t *testing.T) {
	runner := &recordingRunner{}
	adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{
		Path: "ffmpeg",
		Codecs: map[media.Format]string{
			media.MP4: "libx264",
			media.AAC: "aac",
		},
	}}

	if err := adapter.Convert(context.Background(), "input.webm", "output.mp4", media.WebM, media.MP4, ConversionOptions{Method: MethodTranscode, Speed: SpeedBalanced, Duration: 10}); err != nil {
		t.Fatal(err)
	}
	wantPairs := [][2]string{
		{"-map", "0:v:0"},
		{"-map", "0:a:0?"},
		{"-c:v", "libx264"},
		{"-c:a", "aac"},
		{"-pix_fmt", "yuv420p"},
	}
	for _, pair := range wantPairs {
		if !containsAdjacent(runner.args, pair[0], pair[1]) {
			t.Errorf("missing %q %q in %#v", pair[0], pair[1], runner.args)
		}
	}
	if !slices.Contains(runner.args, "-nostdin") || runner.args[len(runner.args)-2] != "-y" || runner.args[len(runner.args)-1] != "file:output.mp4" {
		t.Fatalf("unsafe or incomplete FFmpeg arguments: %#v", runner.args)
	}
	assertFFmpegLocalInput(t, runner.args, "input.webm", "matroska")
}

func TestFFmpegWebMConversionUsesWebMCodecs(t *testing.T) {
	runner := &recordingRunner{}
	adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{
		Path: "ffmpeg",
		Codecs: map[media.Format]string{
			media.WebM: "libvpx-vp9",
			media.Opus: "libopus",
		},
	}}

	if err := adapter.Convert(context.Background(), "input.mp4", "output.webm", media.MP4, media.WebM, ConversionOptions{Method: MethodTranscode, Speed: SpeedBalanced, Duration: 10}); err != nil {
		t.Fatal(err)
	}
	if !containsAdjacent(runner.args, "-c:v", "libvpx-vp9") || !containsAdjacent(runner.args, "-c:a", "libopus") {
		t.Fatalf("WebM codecs missing from %#v", runner.args)
	}
}

func TestFFmpegCopyModeUsesStreamCopy(t *testing.T) {
	runner := &recordingRunner{}
	adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{Path: "ffmpeg", Codecs: map[media.Format]string{media.MKV: "libx264", media.AAC: "aac"}}}
	if err := adapter.Convert(context.Background(), "input.mp4", "output.mkv", media.MP4, media.MKV, ConversionOptions{Method: MethodCopy, Speed: SpeedFast}); err != nil {
		t.Fatal(err)
	}
	if !containsAdjacent(runner.args, "-c", "copy") {
		t.Fatalf("stream-copy arguments missing from %#v", runner.args)
	}
	if slices.Contains(runner.args, "-c:v") || slices.Contains(runner.args, "-preset") {
		t.Fatalf("copy mode unexpectedly configured an encoder: %#v", runner.args)
	}
}

func TestFastProfilesAddBoundedEncoderOptions(t *testing.T) {
	tests := []struct {
		name   string
		codec  string
		target media.Format
		want   [2]string
	}{
		{name: "h264", codec: "libx264", target: media.MP4, want: [2]string{"-preset", "veryfast"}},
		{name: "vp9", codec: "libvpx-vp9", target: media.WebM, want: [2]string{"-cpu-used", "5"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &recordingRunner{}
			adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{Path: "ffmpeg", Codecs: map[media.Format]string{test.target: test.codec, media.AAC: "aac", media.Opus: "libopus"}}}
			if err := adapter.Convert(context.Background(), "input.mkv", "output."+string(test.target), media.MKV, test.target, ConversionOptions{Method: MethodTranscode, Speed: SpeedFast}); err != nil {
				t.Fatal(err)
			}
			if !containsAdjacent(runner.args, test.want[0], test.want[1]) {
				t.Fatalf("fast profile missing %q %q from %#v", test.want[0], test.want[1], runner.args)
			}
		})
	}
}

func TestImageMagickFastProfileUsesTargetSpecificOption(t *testing.T) {
	dir := t.TempDir()
	runner := &recordingRunner{}
	adapter := &imageMagickAdapter{runner: runner, info: EngineInfo{Path: "magick"}}
	if err := adapter.Convert(context.Background(), filepath.Join(dir, "input.png"), filepath.Join(dir, "output.webp"), media.PNG, media.WebP, ConversionOptions{Method: MethodTranscode, Speed: SpeedFast}); err != nil {
		t.Fatal(err)
	}
	if !containsAdjacent(runner.args, "-define", "webp:method=2") {
		t.Fatalf("WebP fast option missing from %#v", runner.args)
	}
}

func TestCanStreamCopyUsesConservativeContainerRules(t *testing.T) {
	h264AAC := ProbeInfo{Streams: []Stream{{Type: "video", Codec: "h264"}, {Type: "audio", Codec: "aac"}}}
	if !CanStreamCopy(h264AAC, media.MP4) || !CanStreamCopy(h264AAC, media.MKV) {
		t.Fatal("expected H.264/AAC to be copy-compatible with MP4 and MKV")
	}
	vp9Opus := ProbeInfo{Streams: []Stream{{Type: "video", Codec: "vp9"}, {Type: "audio", Codec: "opus"}}}
	if !CanStreamCopy(vp9Opus, media.WebM) || CanStreamCopy(vp9Opus, media.MP4) {
		t.Fatal("unexpected VP9/Opus compatibility result")
	}
	if CanStreamCopy(h264AAC, media.FLAC) {
		t.Fatal("audio targets must never use video stream-copy mode")
	}
}

func TestFFmpegProgressUsesMediaDuration(t *testing.T) {
	var progress []float64
	reportFFmpegProgress("out_time_us=2500000", 10, func(fraction float64) {
		progress = append(progress, fraction)
	})
	reportFFmpegProgress("out_time_us=12000000", 10, func(fraction float64) {
		progress = append(progress, fraction)
	})
	reportFFmpegProgress("out_time_us=invalid", 10, func(fraction float64) {
		progress = append(progress, fraction)
	})
	if len(progress) != 2 || progress[0] != 0.25 || progress[1] != 0.99 {
		t.Fatalf("unexpected progress: %#v", progress)
	}
}

func TestFFmpegAndFFprobePassFileProtocolWhitelist(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "clip.mp4")
	output := filepath.Join(dir, "clip.mkv")
	if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := &recordingRunner{result: processx.Result{Stdout: `{"streams":[{"codec_type":"video","codec_name":"h264","width":2,"height":2}],"format":{"duration":"1"}}`}}
	adapter := &ffmpegAdapter{runner: probe, info: EngineInfo{ProbePath: "ffprobe", Path: "ffmpeg", Codecs: map[media.Format]string{media.MKV: "libx264", media.AAC: "aac"}}}
	if _, err := adapter.Probe(context.Background(), input, media.MP4, ProbeOptions{}); err != nil {
		t.Fatal(err)
	}
	assertFFmpegLocalInput(t, probe.args, input, "mov")
	convert := &recordingRunner{}
	adapter.runner = convert
	if err := adapter.Convert(context.Background(), input, output, media.MP4, media.MKV, ConversionOptions{}); err != nil {
		t.Fatal(err)
	}
	assertFFmpegLocalInput(t, convert.args, input, "mov")
	if convert.args[0] != "-nostdin" || !containsAdjacent(convert.args, "-protocol_whitelist", "file") {
		t.Fatalf("ffmpeg conversion dropped the file protocol whitelist: %#v", convert.args)
	}
}

func TestFFmpegProbeAndConvertStayOnLocalDemuxers(t *testing.T) {
	for _, format := range media.AllFormats() {
		demuxer, err := ffmpegDemuxer(format)
		if format.Kind() != media.KindAudio && format.Kind() != media.KindVideo {
			if err == nil {
				t.Fatalf("non-media format %s selected demuxer %s", format, demuxer)
			}
			continue
		}
		if err != nil {
			t.Fatalf("media format %s has no demuxer: %v", format, err)
		}
		if demuxer == "hls" || demuxer == "concat" || strings.HasSuffix(demuxer, "_pipe") {
			t.Fatalf("format %s selected forbidden demuxer %s", format, demuxer)
		}
	}

	dir := t.TempDir()
	input := filepath.Join(dir, "input.mp4")
	output := filepath.Join(dir, "output.mkv")
	if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := &recordingRunner{result: processx.Result{Stdout: `{"streams":[{"codec_type":"video","codec_name":"h264","width":2,"height":2}],"format":{"duration":"1.5"}}`}}
	adapter := &ffmpegAdapter{runner: probe, info: EngineInfo{ProbePath: "ffprobe", Path: "ffmpeg", Codecs: map[media.Format]string{media.MKV: "libx264", media.AAC: "aac"}}}
	info, err := adapter.Probe(context.Background(), input, media.MP4, ProbeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 2 || info.Duration != 1.5 {
		t.Fatalf("unexpected probe: %+v", info)
	}
	assertFFmpegLocalInput(t, probe.args, input, "mov")
	if probe.args[len(probe.args)-2] != "-i" {
		t.Fatalf("ffprobe input was not last: %#v", probe.args)
	}

	convert := &recordingRunner{}
	adapter.runner = convert
	if err := adapter.Convert(context.Background(), input, output, media.MP4, media.MKV, ConversionOptions{Method: MethodTranscode}); err != nil {
		t.Fatal(err)
	}
	assertFFmpegLocalInput(t, convert.args, input, "mov")
	if convert.args[len(convert.args)-1] != ffmpegFileURL(output) {
		t.Fatalf("output was not a file URL: %#v", convert.args)
	}
	watched := &watchedFFmpegRunner{}
	adapter.runner = watched
	if err := adapter.Convert(context.Background(), input, output, media.MP4, media.MKV, ConversionOptions{}); err != nil {
		t.Fatal(err)
	}
	if watched.watchDir != dir || watched.maxDisk != maxFFmpegDiskBytes {
		t.Fatalf("disk cap was not applied: dir=%q max=%d", watched.watchDir, watched.maxDisk)
	}
}

func TestFFmpegVideoAudioExtractionStaysOnLocalDemuxer(t *testing.T) {
	for _, source := range []media.Format{media.MOV, media.MP4} {
		t.Run(string(source), func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "clip."+string(source))
			output := filepath.Join(dir, "clip.mp3")
			if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := &recordingRunner{}
			adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{Path: "ffmpeg", Codecs: map[media.Format]string{media.MP3: "libmp3lame"}}}
			if err := adapter.Convert(context.Background(), input, output, source, media.MP3, ConversionOptions{Method: MethodTranscode}); err != nil {
				t.Fatal(err)
			}
			assertFFmpegLocalInput(t, runner.args, input, "mov")
			if !containsAdjacent(runner.args, "-map", "0:a:0") || !slices.Contains(runner.args, "-vn") || !containsAdjacent(runner.args, "-c:a", "libmp3lame") {
				t.Fatalf("audio extraction arguments missing: %#v", runner.args)
			}
			if runner.args[len(runner.args)-1] != ffmpegFileURL(output) {
				t.Fatalf("output was not a file URL: %#v", runner.args)
			}
		})
	}
}

func TestFFmpegID3TaggedAudioUsesPayloadDemuxer(t *testing.T) {
	dir := t.TempDir()
	aac := filepath.Join(dir, "tagged.aac")
	mp3 := filepath.Join(dir, "tagged.mp3")
	raw := filepath.Join(dir, "raw.mp3")
	oversize := filepath.Join(dir, "oversize.mp3")
	writeID3AudioFixture(t, aac, 8, []byte{0xff, 0xf1, 0x50, 0x80, 0x00, 0x1f, 0xfc})
	writeID3AudioFixture(t, mp3, 8, []byte{0xff, 0xfb, 0x90, 0x64, 0x00, 0x00, 0x00})
	if err := os.WriteFile(raw, []byte{0xff, 0xfb, 0x90, 0x64}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oversize, id3v2TestHeader(1<<20), 0o600); err != nil {
		t.Fatal(err)
	}

	probeJSON := `{"streams":[{"codec_type":"audio","codec_name":"aac","sample_rate":"44100","channels":2}],"format":{"duration":"1.0"}}`
	for _, test := range []struct {
		name    string
		input   string
		demuxer string
	}{
		{name: "id3 aac", input: aac, demuxer: "aac"},
		{name: "id3 mp3", input: mp3, demuxer: "mp3"},
		{name: "raw mp3", input: raw, demuxer: "mp3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &recordingRunner{result: processx.Result{Stdout: probeJSON}}
			adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{ProbePath: "ffprobe", Path: "ffmpeg", Codecs: map[media.Format]string{media.AAC: "aac", media.MP3: "libmp3lame"}}}
			if _, err := adapter.Probe(context.Background(), test.input, media.MP3, ProbeOptions{}); err != nil {
				t.Fatal(err)
			}
			assertFFmpegLocalInput(t, runner.args, test.input, test.demuxer)
			runner.args = nil
			output := filepath.Join(dir, test.name+".out")
			if err := adapter.Convert(context.Background(), test.input, output, media.MP3, media.AAC, ConversionOptions{}); err != nil {
				t.Fatal(err)
			}
			assertFFmpegLocalInput(t, runner.args, test.input, test.demuxer)
		})
	}

	runner := &recordingRunner{result: processx.Result{Stdout: probeJSON}}
	adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{ProbePath: "ffprobe", Path: "ffmpeg", Codecs: map[media.Format]string{media.AAC: "aac"}}}
	if _, err := adapter.Probe(context.Background(), oversize, media.MP3, ProbeOptions{}); err != nil {
		t.Fatal(err)
	}
	assertFFmpegAllowlistedInput(t, runner.args, oversize)
	runner.args = nil
	if err := adapter.Convert(context.Background(), oversize, filepath.Join(dir, "oversize.aac"), media.MP3, media.AAC, ConversionOptions{}); err != nil {
		t.Fatal(err)
	}
	assertFFmpegAllowlistedInput(t, runner.args, oversize)
}

func TestFFmpegFormatWhitelistMatchesExplicitDemuxers(t *testing.T) {
	allowed := strings.Split(ffmpegFormatWhitelist, ",")
	for _, format := range media.AllFormats() {
		demuxer, err := ffmpegDemuxer(format)
		if err != nil {
			continue
		}
		if !slices.Contains(allowed, demuxer) {
			t.Fatalf("demuxer %s for %s is missing from the autodetect allowlist", demuxer, format)
		}
	}
	for _, name := range allowed {
		if name == "hls" || name == "concat" || strings.HasSuffix(name, "_pipe") || strings.Contains(name, ",") {
			t.Fatalf("forbidden or malformed allowlist entry %q", name)
		}
	}
}

func writeID3AudioFixture(t *testing.T, path string, bodySize int, payload []byte) {
	t.Helper()
	data := append(id3v2TestHeader(bodySize), make([]byte, bodySize)...)
	if err := os.WriteFile(path, append(data, payload...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func id3v2TestHeader(bodySize int) []byte {
	header := []byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0}
	header[6] = byte((bodySize >> 21) & 0x7f)
	header[7] = byte((bodySize >> 14) & 0x7f)
	header[8] = byte((bodySize >> 7) & 0x7f)
	header[9] = byte(bodySize & 0x7f)
	return header
}

func assertFFmpegAllowlistedInput(t *testing.T, args []string, input string) {
	t.Helper()
	protocol := indexOf(args, "-protocol_whitelist")
	whitelist := indexOf(args, "-format_whitelist")
	inputFlag := indexOf(args, "-i")
	if protocol < 0 || whitelist < 0 || inputFlag < 0 || !(protocol < inputFlag && whitelist < inputFlag) {
		t.Fatalf("protocol and format allowlists must precede -i: %#v", args)
	}
	if args[protocol+1] != "file" || args[whitelist+1] != ffmpegFormatWhitelist || args[inputFlag+1] != ffmpegFileURL(input) {
		t.Fatalf("allowlisted input contract mismatch: %#v", args)
	}
	if slices.Contains(args, "-f") || slices.Contains(args, "hls") || slices.Contains(args, "concat") {
		t.Fatalf("explicit or forbidden demuxer in %#v", args)
	}
	for _, arg := range args {
		if strings.HasSuffix(arg, "_pipe") {
			t.Fatalf("pipe demuxer %s in %#v", arg, args)
		}
	}
}

func assertFFmpegLocalInput(t *testing.T, args []string, input, demuxer string) {
	t.Helper()
	protocol := indexOf(args, "-protocol_whitelist")
	format := indexOf(args, "-f")
	inputFlag := indexOf(args, "-i")
	if protocol < 0 || format < 0 || inputFlag < 0 || !(protocol < inputFlag && format < inputFlag) {
		t.Fatalf("protocol whitelist and demuxer must precede -i: %#v", args)
	}
	if args[protocol+1] != "file" || args[format+1] != demuxer || args[inputFlag+1] != ffmpegFileURL(input) {
		t.Fatalf("local input contract mismatch: %#v", args)
	}
	for _, forbidden := range []string{"hls", "concat"} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("forbidden demuxer %s in %#v", forbidden, args)
		}
	}
	for _, arg := range args {
		if strings.HasSuffix(arg, "_pipe") {
			t.Fatalf("pipe demuxer %s in %#v", arg, args)
		}
	}
}

func indexOf(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

type watchedFFmpegRunner struct {
	args     []string
	watchDir string
	maxDisk  int64
}

func (r *watchedFFmpegRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	return processx.Result{}, nil
}

func (r *watchedFFmpegRunner) RunStreaming(context.Context, []string, string, func(string), ...string) (processx.Result, error) {
	return processx.Result{}, nil
}

func (r *watchedFFmpegRunner) RunStreamingWatched(_ context.Context, _ []string, _ string, _ func(string), watchDir string, maxDiskBytes int64, args ...string) (processx.Result, error) {
	r.args = append([]string(nil), args...)
	r.watchDir = watchDir
	r.maxDisk = maxDiskBytes
	return processx.Result{}, nil
}

func containsAdjacent(values []string, first, second string) bool {
	for index := 0; index+1 < len(values); index++ {
		if values[index] == first && values[index+1] == second {
			return true
		}
	}
	return false
}

type recordingRunner struct {
	args      []string
	result    processx.Result
	calls     int
	spec      processx.Spec
	specCalls int
}

func (r *recordingRunner) Run(_ context.Context, _ []string, _ string, args ...string) (processx.Result, error) {
	r.calls++
	r.args = append([]string(nil), args...)
	return r.result, nil
}

func (r *recordingRunner) RunSpec(ctx context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	r.spec = spec
	r.specCalls++
	return r.Run(ctx, spec.Env, executable, args...)
}

type runOnlyRunner struct{}

func (runOnlyRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	return processx.Result{}, nil
}
