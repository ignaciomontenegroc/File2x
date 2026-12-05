package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type imageMagickAdapter struct {
	runner processx.Runner
	info   EngineInfo
}

func (a *imageMagickAdapter) Name() string { return ImageMagick }

func validateImageMagickInputPath(path string) error {
	if strings.ContainsAny(path, "[]") {
		return apperr.New(apperr.KindInvalidInput, "input filename must not contain [ or ] characters")
	}
	return nil
}

func (a *imageMagickAdapter) Probe(ctx context.Context, path string, detected media.Format, options ProbeOptions) (ProbeInfo, error) {
	if err := validateImageMagickInputPath(path); err != nil {
		return ProbeInfo{}, err
	}
	if options.OutputValidation {
		if info, handled, err := nativeOutputImageProbe(path, detected); handled {
			return info, err
		}
	}
	stat, err := os.Stat(path)
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidInput, "cannot read input", err)
	}
	env, cleanup, err := imageMagickPolicyEnv("")
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInternal, "cannot create ImageMagick policy", err)
	}
	defer cleanup()
	result, err := a.runner.Run(ctx, env, a.info.Path,
		"identify",
		"-limit", "memory", "512MiB", "-limit", "map", "1GiB", "-limit", "disk", "2GiB",
		"-ping", "-format", "%n|%w|%h\n", path)
	if err != nil {
		return ProbeInfo{}, classifyEngineError(ImageMagick, "input probe failed", err)
	}
	firstLine := strings.Split(strings.TrimSpace(result.Stdout), "\n")[0]
	parts := strings.Split(firstLine, "|")
	if len(parts) != 3 {
		return ProbeInfo{}, apperr.New(apperr.KindInvalidInput, "ImageMagick returned invalid metadata")
	}
	items, itemsErr := strconv.Atoi(strings.TrimSpace(parts[0]))
	width, widthErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	height, heightErr := strconv.Atoi(strings.TrimSpace(parts[2]))
	if itemsErr != nil || widthErr != nil || heightErr != nil || items <= 0 || width <= 0 || height <= 0 {
		return ProbeInfo{}, apperr.New(apperr.KindInvalidInput, "image dimensions are invalid")
	}
	info := ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Width: width, Height: height, Items: items}
	switch detected {
	case media.GIF:
		info.Frames, info.Animated = items, items > 1
	case media.TIFF:
		info.Pages = items
	case media.PSD:
		info.Layers = max(0, items-1)
	}
	return info, nil
}

func nativeOutputImageProbe(path string, detected media.Format) (ProbeInfo, bool, error) {
	expected := ""
	switch detected {
	case media.PNG:
		expected = "png"
	case media.JPG:
		expected = "jpeg"
	default:
		return ProbeInfo{}, false, nil
	}
	stat, err := os.Stat(path)
	if err != nil {
		return ProbeInfo{}, true, apperr.Wrap(apperr.KindOutputValidation, "cannot read converted image", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return ProbeInfo{}, true, apperr.Wrap(apperr.KindOutputValidation, "cannot open converted image", err)
	}
	defer file.Close()
	config, format, err := image.DecodeConfig(io.LimitReader(file, 16<<20))
	if err != nil || format != expected || config.Width <= 0 || config.Height <= 0 {
		return ProbeInfo{}, true, apperr.Wrap(apperr.KindOutputValidation, "converted image is invalid", err)
	}
	return ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Width: config.Width, Height: config.Height, Items: 1}, true, nil
}

func (a *imageMagickAdapter) Convert(ctx context.Context, input, output string, source, target media.Format, options ConversionOptions) error {
	if err := validateImageMagickInputPath(input); err != nil {
		return err
	}
	env, cleanup, err := imageMagickPolicyEnv(filepath.Dir(output))
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, "cannot create ImageMagick policy", err)
	}
	defer cleanup()
	reportProgress(options.Progress, 0)
	args := []string{
		"-limit", "memory", "512MiB", "-limit", "map", "1GiB", "-limit", "disk", "2GiB",
	}
	if source == media.SVG {
		if target == media.PNG {
			args = append(args, "-background", "none")
		}
		if options.Density > 0 {
			args = append(args, "-density", strconv.Itoa(options.Density))
		}
	}
	args = append(args, selectedImage(input, source, options))
	if options.Width > 0 || options.Height > 0 {
		geometry := ""
		if options.Width > 0 {
			geometry = strconv.Itoa(options.Width)
		}
		geometry += "x"
		if options.Height > 0 {
			geometry += strconv.Itoa(options.Height)
		}
		args = append(args, "-resize", geometry)
	}
	if target == media.JPG {
		args = append(args, "-background", "white", "-alpha", "remove", "-alpha", "off")
	}
	args = append(args, imageMagickSpeedArgs(target, options.Speed)...)
	args = append(args, output)
	_, err = a.runner.Run(ctx, env, a.info.Path, args...)
	if err != nil {
		return classifyEngineError(ImageMagick, "conversion failed", err)
	}
	reportProgress(options.Progress, 1)
	return nil
}

func imageMagickSpeedArgs(target media.Format, speed Speed) []string {
	switch speed {
	case SpeedFast:
		switch target {
		case media.PNG:
			return []string{"-define", "png:compression-level=3"}
		case media.WebP:
			return []string{"-define", "webp:method=2"}
		case media.HEIC, media.HEIF, media.AVIF:
			return []string{"-define", "heic:speed=8"}
		}
	case SpeedQuality:
		switch target {
		case media.PNG:
			return []string{"-define", "png:compression-level=9"}
		case media.WebP:
			return []string{"-define", "webp:method=6"}
		case media.HEIC, media.HEIF, media.AVIF:
			return []string{"-define", "heic:speed=2"}
		}
	}
	return nil
}

func firstImage(path string) string { return path + "[0]" }

func selectedImage(path string, source media.Format, options ConversionOptions) string {
	if source == media.PSD {
		return firstImage(path)
	}
	if options.Selection > 0 {
		return fmt.Sprintf("%s[%d]", path, options.Selection-1)
	}
	return path
}

const imageMagickPolicy = `<?xml version="1.0" encoding="UTF-8"?>
<policymap>
  <policy domain="resource" name="memory" value="512MiB"/>
  <policy domain="resource" name="map" value="1GiB"/>
  <policy domain="resource" name="disk" value="2GiB"/>
  <policy domain="resource" name="width" value="64KP"/>
  <policy domain="resource" name="height" value="64KP"/>
  <policy domain="resource" name="area" value="256MP"/>
  <policy domain="resource" name="time" value="300"/>
  <policy domain="path" rights="none" pattern="@*"/>
  <policy domain="coder" rights="none" pattern="URL"/>
  <policy domain="coder" rights="none" pattern="HTTP"/>
  <policy domain="coder" rights="none" pattern="HTTPS"/>
  <policy domain="coder" rights="none" pattern="FTP"/>
  <policy domain="coder" rights="none" pattern="MVG"/>
  <policy domain="coder" rights="none" pattern="MSL"/>
  <policy domain="coder" rights="none" pattern="EPHEMERAL"/>
  <policy domain="coder" rights="none" pattern="SHOW"/>
  <policy domain="coder" rights="none" pattern="WIN"/>
  <policy domain="coder" rights="none" pattern="PLT"/>
</policymap>`

func imageMagickPolicyEnv(tempParent string) ([]string, func(), error) {
	dir, err := fsguard.MkdirTemp(tempParent, ".file2x-policy-")
	if err != nil {
		return nil, func() {}, err
	}
	policyPath := filepath.Join(dir, "policy.xml")
	if err := os.WriteFile(policyPath, []byte(imageMagickPolicy), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, func() {}, err
	}
	configurePath := dir
	if existing := os.Getenv("MAGICK_CONFIGURE_PATH"); existing != "" {
		configurePath += string(os.PathListSeparator) + existing
	}
	return []string{"MAGICK_CONFIGURE_PATH=" + configurePath, "MAGICK_TEMPORARY_PATH=" + dir}, func() { _ = os.RemoveAll(dir) }, nil
}

type ffmpegAdapter struct {
	runner processx.Runner
	info   EngineInfo
}

func (a *ffmpegAdapter) Name() string { return FFmpeg }

type ffprobeDocument struct {
	Streams []struct {
		CodecType  string `json:"codec_type"`
		CodecName  string `json:"codec_name"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		SampleRate string `json:"sample_rate"`
		Channels   int    `json:"channels"`
	} `json:"streams"`
	Format struct {
		Duration string            `json:"duration"`
		Tags     map[string]string `json:"tags"`
	} `json:"format"`
}

const maxFFmpegOutputBytes int64 = 4 << 30

var maxFFmpegDiskBytes int64 = 4 << 30

func (a *ffmpegAdapter) Probe(ctx context.Context, path string, detected media.Format, _ ProbeOptions) (ProbeInfo, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidInput, "cannot read input", err)
	}
	before, inputURL, err := ffmpegGuardedInput(detected, path)
	if err != nil {
		return ProbeInfo{}, err
	}
	args := append([]string{"-v", "error"}, before...)
	args = append(args, "-show_format", "-show_streams", "-of", "json", "-i", inputURL)
	result, err := a.runner.Run(ctx, nil, a.info.ProbePath, args...)
	if err != nil {
		return ProbeInfo{}, classifyEngineError(FFmpeg, "input probe failed", err)
	}
	var document ffprobeDocument
	if err := json.Unmarshal([]byte(result.Stdout), &document); err != nil {
		return ProbeInfo{}, apperr.Wrap(apperr.KindInvalidInput, "ffprobe returned invalid metadata", err)
	}
	if len(document.Streams) == 0 {
		return ProbeInfo{}, apperr.New(apperr.KindInvalidInput, "input has no media streams")
	}
	info := ProbeInfo{Format: detected, Kind: detected.Kind(), Size: stat.Size(), Metadata: document.Format.Tags}
	info.Duration, _ = strconv.ParseFloat(document.Format.Duration, 64)
	hasAudio, hasVideo := false, false
	for _, stream := range document.Streams {
		item := Stream{Type: stream.CodecType, Codec: stream.CodecName, Width: stream.Width, Height: stream.Height, SampleRate: stream.SampleRate, Channels: stream.Channels}
		info.Streams = append(info.Streams, item)
		hasAudio = hasAudio || stream.CodecType == "audio"
		hasVideo = hasVideo || stream.CodecType == "video"
		if stream.Width > info.Width {
			info.Width = stream.Width
		}
		if stream.Height > info.Height {
			info.Height = stream.Height
		}
	}
	if detected.Kind() == media.KindAudio && !hasAudio {
		return ProbeInfo{}, apperr.New(apperr.KindInvalidInput, "audio container has no audio stream")
	}
	if detected.Kind() == media.KindVideo && !hasVideo {
		return ProbeInfo{}, apperr.New(apperr.KindInvalidInput, "video container has no video stream")
	}
	return info, nil
}

func (a *ffmpegAdapter) Convert(ctx context.Context, input, output string, source media.Format, target media.Format, options ConversionOptions) error {
	codec := a.info.Codecs[target]
	before, inputURL, err := ffmpegGuardedInput(source, input)
	if err != nil {
		return err
	}
	args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-progress", "pipe:1", "-nostats"}, before...)
	args = append(args, "-i", inputURL, "-map_metadata", "-1")
	if target.Kind() == media.KindAudio {
		args = append(args, "-map", "0:a:0", "-vn", "-c:a", codec)
		args = append(args, ffmpegAudioSpeedArgs(target, options.Speed)...)
	} else {
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
		if options.Method == MethodCopy {
			args = append(args, "-c", "copy")
		} else {
			args = append(args, "-c:v", codec)
			args = append(args, ffmpegVideoSpeedArgs(codec, options.Speed)...)
			if target == media.MP4 || target == media.MOV || target == media.MKV {
				args = append(args, "-pix_fmt", "yuv420p")
			}
			if target == media.WebM {
				if audioCodec := ffmpegWebMAudioCodec(a.info.Codecs); audioCodec != "" {
					args = append(args, "-c:a", audioCodec)
				}
			} else if target == media.AVI {
				if audioCodec := a.info.Codecs[media.MP3]; audioCodec != "" {
					args = append(args, "-c:a", audioCodec)
				}
			} else if target == media.MPG {
				if audioCodec := a.info.Codecs[media.Format("_mpg_audio")]; audioCodec != "" {
					args = append(args, "-c:a", audioCodec)
				}
			} else if audioCodec := a.info.Codecs[media.AAC]; audioCodec != "" {
				args = append(args, "-c:a", audioCodec)
			}
		}
	}
	args = append(args, "-y", ffmpegFileURL(output))
	reportProgress(options.Progress, 0)
	watchDir := ""
	diskCap := int64(0)
	if filepath.IsAbs(output) {
		watchDir = filepath.Dir(output)
		diskCap = maxFFmpegDiskBytes
	}
	if watched, ok := a.runner.(processx.WatchedStreamingRunner); ok {
		_, err = watched.RunStreamingWatched(ctx, nil, a.info.Path, func(line string) {
			reportFFmpegProgress(line, options.Duration, options.Progress)
		}, watchDir, diskCap, args...)
	} else if streaming, ok := a.runner.(processx.StreamingRunner); ok {
		_, err = streaming.RunStreaming(ctx, nil, a.info.Path, func(line string) {
			reportFFmpegProgress(line, options.Duration, options.Progress)
		}, args...)
	} else {
		_, err = a.runner.Run(ctx, nil, a.info.Path, args...)
	}
	if err != nil {
		var limitErr *processx.LimitError
		if errors.As(err, &limitErr) {
			return apperr.Wrap(apperr.KindLimitExceeded, "FFmpeg output exceeded the disk cap", err)
		}
		return classifyEngineError(FFmpeg, "conversion failed", err)
	}
	if info, statErr := os.Stat(output); statErr == nil && info.Size() > maxFFmpegOutputBytes {
		return apperr.New(apperr.KindLimitExceeded, "FFmpeg output exceeds the 4 GiB disk cap")
	}
	reportProgress(options.Progress, 1)
	return nil
}

// ffmpegFormatWhitelist is the autodetect set used when a leading ID3v2 tag
// cannot be classified inside the scan cap. It is the demuxer set already
// selected by signature and excludes playlist and pipe demuxers.
const ffmpegFormatWhitelist = "aac,aiff,avi,flac,matroska,mov,mp3,mpeg,ogg,wav"

func ffmpegGuardedInput(format media.Format, path string) ([]string, string, error) {
	demuxer, explicit, err := ffmpegResolveDemuxer(format, path)
	if err != nil {
		return nil, "", err
	}
	args := []string{"-protocol_whitelist", "file"}
	if explicit {
		args = append(args, "-f", demuxer)
	} else {
		args = append(args, "-format_whitelist", ffmpegFormatWhitelist)
	}
	return args, ffmpegFileURL(path), nil
}

func ffmpegResolveDemuxer(format media.Format, path string) (string, bool, error) {
	if format == media.MP3 {
		inspected, err := media.InspectID3Audio(path)
		if err != nil {
			return "", false, apperr.Wrap(apperr.KindInvalidInput, "cannot read input", err)
		}
		if inspected.Tagged && !inspected.Classified {
			return "", false, nil
		}
		if inspected.Classified {
			format = inspected.Format
		}
	}
	demuxer, err := ffmpegDemuxer(format)
	if err != nil {
		return "", false, err
	}
	return demuxer, true, nil
}

func ffmpegFileURL(path string) string {
	return "file:" + filepath.ToSlash(path)
}

func ffmpegDemuxer(format media.Format) (string, error) {
	demuxer, ok := map[media.Format]string{
		media.MP3:  "mp3",
		media.WAV:  "wav",
		media.FLAC: "flac",
		media.AAC:  "aac",
		media.OGG:  "ogg",
		media.Opus: "ogg",
		media.M4A:  "mov",
		media.AIFF: "aiff",
		media.MP4:  "mov",
		media.MOV:  "mov",
		media.MKV:  "matroska",
		media.WebM: "matroska",
		media.AVI:  "avi",
		media.MPG:  "mpeg",
	}[format]
	if !ok || demuxer == "" || demuxer == "hls" || demuxer == "concat" || strings.HasSuffix(demuxer, "_pipe") || strings.Contains(demuxer, ",") {
		return "", apperr.New(apperr.KindUnsupported, fmt.Sprintf("no explicit local FFmpeg demuxer for %s", format))
	}
	return demuxer, nil
}

func ffmpegVideoSpeedArgs(codec string, speed Speed) []string {
	switch codec {
	case "libx264":
		switch speed {
		case SpeedFast:
			return []string{"-preset", "veryfast"}
		case SpeedQuality:
			return []string{"-preset", "slow"}
		}
	case "libvpx", "libvpx-vp9":
		switch speed {
		case SpeedFast:
			return []string{"-deadline", "good", "-cpu-used", "5", "-row-mt", "1"}
		case SpeedQuality:
			return []string{"-deadline", "good", "-cpu-used", "1"}
		}
	}
	return nil
}

func ffmpegAudioSpeedArgs(target media.Format, speed Speed) []string {
	if target != media.FLAC {
		return nil
	}
	switch speed {
	case SpeedFast:
		return []string{"-compression_level", "3"}
	case SpeedQuality:
		return []string{"-compression_level", "8"}
	default:
		return nil
	}
}

func reportFFmpegProgress(line string, duration float64, progress func(float64)) {
	if duration <= 0 || !strings.HasPrefix(line, "out_time_us=") {
		return
	}
	microseconds, err := strconv.ParseInt(strings.TrimPrefix(line, "out_time_us="), 10, 64)
	if err != nil || microseconds < 0 {
		return
	}
	fraction := (float64(microseconds) / 1_000_000) / duration
	if fraction > 0.99 {
		fraction = 0.99
	}
	reportProgress(progress, fraction)
}

func reportProgress(progress func(float64), fraction float64) {
	if progress != nil {
		progress(fraction)
	}
}

func classifyEngineError(engine, message string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return apperr.Wrap(apperr.KindTimeout, message, err)
	}
	return apperr.Engine(engine, message, err)
}

func BuildArguments(info EngineInfo, input, output string, source, target media.Format) ([]string, error) {
	switch info.Name {
	case ImageMagick:
		if err := validateImageMagickInputPath(input); err != nil {
			return nil, err
		}
		return []string{"-limit", "memory", "512MiB", "-limit", "map", "1GiB", "-limit", "disk", "2GiB", firstImage(input), output}, nil
	case FFmpeg:
		codec := info.Codecs[target]
		if codec == "" {
			return nil, fmt.Errorf("no encoder for %s", target)
		}
		before, inputURL, err := ffmpegGuardedInput(source, input)
		if err != nil {
			return nil, err
		}
		args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error"}, before...)
		args = append(args, "-i", inputURL, "-map_metadata", "-1")
		if target.Kind() == media.KindAudio {
			return append(args, "-map", "0:a:0", "-vn", "-c:a", codec, "-y", ffmpegFileURL(output)), nil
		}
		return append(args, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", codec, "-y", ffmpegFileURL(output)), nil
	default:
		return nil, fmt.Errorf("unknown engine %q", info.Name)
	}
}
