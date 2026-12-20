package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/nativeaac"
	"github.com/ignaciomontenegroc/file2x/internal/nativeaudio"
	"github.com/ignaciomontenegroc/file2x/internal/nativetranscode"
	"github.com/ignaciomontenegroc/file2x/internal/nativevideo"
)

const Builtin = "file2x"

// BuiltinRegistry is the CLI's only conversion registry. It has no runner,
// search path, capability cache, network client or dependency manager.
type BuiltinRegistry struct{}

func (BuiltinRegistry) Discover(context.Context) Inventory {
	return Inventory{Engines: []EngineInfo{builtinInfo()}}
}

func builtinInfo() EngineInfo {
	info := EngineInfo{Name: Builtin, Available: true, Version: "built-in", Trust: "built-in",
		Capabilities: map[media.Format]Capability{}, Muxers: map[media.Format]bool{}}
	for _, r := range builtinRoutes() {
		src, dst := info.Capabilities[r.From], info.Capabilities[r.To]
		src.Format, src.Read = r.From, true
		dst.Format, dst.Write = r.To, true
		info.Capabilities[r.From], info.Capabilities[r.To] = src, dst
		if isRemux(r.From, r.To) {
			info.Muxers[r.To] = true
		}
	}
	return info
}

func (BuiltinRegistry) DiscoverEngineForRoute(_ context.Context, name string, _ Route) EngineInfo {
	if name != Builtin {
		return EngineInfo{Name: name, Error: "external converters are disabled"}
	}
	return builtinInfo()
}
func (BuiltinRegistry) Adapter(EngineInfo) Adapter                           { return builtinAdapter{} }
func (BuiltinRegistry) AdapterForRoute(Route, map[string]EngineInfo) Adapter { return builtinAdapter{} }
func (BuiltinRegistry) FindRoute(from, to media.Format) (Route, bool) {
	for _, r := range builtinRoutes() {
		if r.From == from && r.To == to {
			return r, true
		}
	}
	return Route{}, false
}

// Inventory.Routes keeps the optional source-level reference tests separate
// from the product. No reference adapter can be selected as a fallback.
func (i Inventory) Routes() []Route {
	if _, ok := i.Engine(Builtin); ok {
		return builtinRoutes()
	}
	return Routes()
}

func builtinRoutes() []Route {
	var routes []Route
	add := func(from media.Format, targets []media.Format, policy SelectionPolicy, limitations ...string) {
		for _, to := range targets {
			if from == to {
				continue
			}
			r := Route{From: from, To: to, Steps: []RouteStep{{Engine: Builtin, From: from, To: to}}, Selection: policy, Limitations: append([]string(nil), limitations...)}
			if policy == "" {
				r.Selection = selectionPolicy(from, to)
			}
			if from == media.WebP {
				r.Limitations = append(r.Limitations, "Still lossy VP8 and lossless VP8L only")
			}
			if from == media.AVIF || to == media.AVIF {
				r.Limitations = append(r.Limitations, "Single-tile lossless 8-bit AV1 with 4x4 DC prediction and identity RGB only")
			}
			if from == media.HEIC {
				r.Limitations = append(r.Limitations, "Full-range 8-bit 4:2:0 HEVC intra PCM and selected intra-coded stills and grids only. Exports the primary SDR image without ICC profiles or HDR gain maps")
			}
			if to == media.HEIC {
				r.Limitations = append(r.Limitations, "HEIC output uses a single opaque 8-bit 4:2:0 HEVC intra PCM picture")
			}
			if to == media.JPG || to == media.HEIC {
				r.Limitations = append(r.Limitations, "Transparency is composited on white by default. Use --background for a different solid color")
			}
			if to == media.ICO {
				r.Limitations = append(r.Limitations, "Each icon fits within 256 by 256 pixels")
			}
			if to == media.GIF {
				r.Limitations = append(r.Limitations, "GIF uses at most 256 colors and binary transparency per frame")
			}
			routes = append(routes, r)
		}
	}
	raster := []media.Format{media.PNG, media.JPG, media.GIF, media.BMP, media.WebP, media.TIFF, media.ICO, media.HEIC, media.AVIF}
	for _, from := range raster {
		add(from, append(raster, media.PDF), "")
	}
	add(media.PSD, append(raster, media.PDF), SelectionComposite, "Uses the saved RGB or grayscale composite, without editable layers")
	add(media.SVG, append(raster, media.PDF), SelectionNone, "Rasterizes supported SVG shapes and paths")
	add(media.PDF, raster, SelectionIfMultiple, "Renders one selected page with supported images, paths and simple text. Font appearance may differ")
	for _, from := range []media.Format{media.DOCX, media.XLSX, media.PPTX, media.EPUB} {
		add(from, []media.Format{media.PDF}, SelectionNone, "Document layout is approximate. Unsupported features can be rejected")
	}
	pcm := []media.Format{media.WAV, media.AIFF, media.FLAC}
	for _, from := range pcm {
		add(from, pcm, SelectionNone, "Integer PCM only. Ancillary metadata is not copied")
	}
	add(media.MP3, pcm, SelectionNone, "Supported Layer III streams decode to integer PCM")
	for _, from := range pcm {
		add(from, []media.Format{media.MP3}, SelectionNone, "Lossy MPEG-1 Layer III encoding of mono or stereo PCM. Sample rate may be converted")
	}
	for _, pair := range [][2]media.Format{{media.GIF, media.AVI}, {media.GIF, media.MOV}, {media.GIF, media.MP4}, {media.AVI, media.MOV}, {media.AVI, media.MP4}} {
		for i, from := range pair {
			add(from, []media.Format{pair[1-i]}, SelectionNone, "Frame conversion for GIF, Motion JPEG and supported H.264 intra PCM clips. Audio must be compatible with the destination")
		}
	}
	add(media.MOV, []media.Format{media.MP4}, SelectionNone, "Copies compatible audio and video or transcodes supported Motion JPEG and intra PCM clips to H.264 intra PCM. QuickTime timed metadata is omitted")
	add(media.MP4, []media.Format{media.MOV}, SelectionNone, "Copies compatible tracks or transcodes supported Motion JPEG and intra PCM clips to Motion JPEG")
	for _, pair := range [][2]media.Format{{media.MKV, media.WebM}, {media.AAC, media.M4A}} {
		for i, from := range pair {
			add(from, []media.Format{pair[1-i]}, SelectionNone, "Lossless remux of compatible streams only. No codec changes")
		}
	}
	for _, from := range []media.Format{media.MP4, media.MOV} {
		add(from, []media.Format{media.M4A}, SelectionNone, "Extracts one AAC-LC track without re-encoding")
	}
	return routes
}

type builtinAdapter struct{}

func (builtinAdapter) Name() string { return Builtin }

func builtinError(ctx context.Context, err error, kind apperr.Kind) error {
	if ctx.Err() != nil {
		return apperr.Wrap(apperr.KindTimeout, "conversion canceled or timed out", ctx.Err())
	}
	var typed *apperr.Error
	if err == nil || errors.As(err, &typed) {
		return err
	}
	return apperr.Wrap(kind, "File2X", err)
}

// A malformed stream must fail its own batch item, even if a codec panics.
func guardCodec(err *error) {
	if recover() != nil {
		*err = apperr.New(apperr.KindInvalidInput, "codec rejected malformed or unsupported data")
	}
}

func (builtinAdapter) Probe(ctx context.Context, path string, format media.Format, opts ProbeOptions) (p ProbeInfo, err error) {
	defer guardCodec(&err)
	if ctx.Err() != nil {
		return p, builtinError(ctx, ctx.Err(), apperr.KindTimeout)
	}
	st, err := os.Stat(path)
	if err != nil {
		return p, builtinError(ctx, err, apperr.KindInvalidInput)
	}
	p = ProbeInfo{Size: st.Size(), Format: format, Kind: format.Kind()}
	switch {
	case format == media.AAC || format == media.M4A:
		var a nativeaac.Info
		a, err = nativeaac.Probe(ctx, path, format)
		if err == nil && a.Rate > 0 {
			p.Duration = float64(a.Samples) / float64(a.Rate)
			p.Streams = []Stream{{Type: "audio", Codec: "aac", SampleRate: strconv.Itoa(a.Rate), Channels: a.Channels}}
		}
	case format.Kind() == media.KindVideo:
		err = probeVideo(ctx, path, &p, opts)
	case format == media.MP3:
		err = probeMP3(ctx, path, &p, opts.OutputValidation)
	case format.Kind() == media.KindAudio:
		var a nativeaudio.Info
		a, err = nativeaudio.Probe(ctx, path, format)
		if err == nil && a.Rate > 0 {
			p.Duration = float64(a.Samples) / float64(a.Rate)
			p.Streams = []Stream{{Type: "audio", Codec: a.Codec, SampleRate: strconv.Itoa(a.Rate), Channels: a.Channels}}
			p.Metadata = map[string]string{"bits_per_sample": strconv.Itoa(a.Bits), "sample_frames": strconv.FormatInt(a.Samples, 10)}
		}
	default:
		err = probeImage(ctx, path, &p, opts)
		if err == nil && format == media.GIF && opts.ValidateFrames {
			err = probeFrameCodec(ctx, path, &p)
		} else if err == nil && format == media.GIF && !opts.OutputValidation && (opts.Target == "" || opts.Target.Kind() == media.KindVideo) {
			// A GIF can be valid for still conversion but exceed video limits.
			probeFrameCodec(ctx, path, &p)
		}
	}
	return p, builtinError(ctx, err, apperr.KindInvalidInput)
}

func (builtinAdapter) Convert(ctx context.Context, input, output string, from, to media.Format, opts ConversionOptions) (err error) {
	defer guardCodec(&err)
	if ctx.Err() != nil {
		return builtinError(ctx, ctx.Err(), apperr.KindTimeout)
	}
	if _, ok := (BuiltinRegistry{}).FindRoute(from, to); !ok {
		return apperr.New(apperr.KindUnsupported, fmt.Sprintf("no built-in conversion from %s to %s", from, to))
	}
	switch {
	case isFrameConversion(from, to) && opts.Method == MethodTranscode:
		err = nativetranscode.Convert(ctx, input, output, from, to, opts.Width, opts.Height)
	case from.Kind() == media.KindAudio:
		if from == media.MP3 || to == media.MP3 {
			err = convertMP3(ctx, input, output, from, to, opts.Progress)
		} else if from == media.AAC || from == media.M4A {
			err = nativeaac.Convert(ctx, input, output, from, to, opts.Progress)
		} else {
			err = nativeaudio.Convert(ctx, input, output, from, to, opts.Progress)
		}
	case from.Kind() == media.KindVideo:
		err = nativevideo.Convert(ctx, input, output, from, to, opts.Progress)
	default:
		err = convertImage(ctx, input, output, from, to, opts)
	}
	return builtinError(ctx, err, apperr.KindConverterFailure)
}
