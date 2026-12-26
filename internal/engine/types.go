package engine

import (
	"context"
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type Mode string
type Method string
type Speed string

const (
	ModeAuto      Mode = "auto"
	ModeTranscode Mode = "transcode"
	ModeCopy      Mode = "copy"

	MethodTranscode Method = "transcode"
	MethodCopy      Method = "copy"

	SpeedFast     Speed = "fast"
	SpeedBalanced Speed = "balanced"
	SpeedQuality  Speed = "quality"
)

func ParseMode(value string) (Mode, error) {
	mode := Mode(strings.ToLower(strings.TrimSpace(value)))
	switch mode {
	case ModeAuto, ModeTranscode, ModeCopy:
		return mode, nil
	default:
		return "", fmt.Errorf("unknown conversion mode %q (expected auto, transcode, or copy)", value)
	}
}

func ParseSpeed(value string) (Speed, error) {
	speed := Speed(strings.ToLower(strings.TrimSpace(value)))
	switch speed {
	case SpeedFast, SpeedBalanced, SpeedQuality:
		return speed, nil
	default:
		return "", fmt.Errorf("unknown speed profile %q (expected fast, balanced, or quality)", value)
	}
}

type ConversionOptions struct {
	IconSizes               []int
	Background              *color.NRGBA
	WebPQuality             int
	Method                  Method
	Speed                   Speed
	Duration                float64
	Selection               int
	Density                 int
	Width                   int
	Height                  int
	Preserve                bool
	Progress                func(float64)
	HighAssurance           bool
	AllowExternalHyperlinks bool
	EPUBHyperlinks          *media.OfficeLinkPolicy
}

type ProbeOptions struct {
	Target                  media.Format
	Width                   int
	Height                  int
	Density                 int
	IconSizes               []int
	RequireFrames           bool
	ValidateFrames          bool
	AllowExternalHyperlinks bool
	EPUBHyperlinks          *media.OfficeLinkPolicy
	OutputValidation        bool
}

const (
	ImageMagick    = "imagemagick"
	FFmpeg         = "ffmpeg"
	MuPDF          = "mupdf"
	LibreOffice    = "libreoffice"
	Calibre        = "calibre"
	FailureMissing = "missing"
	FailureProbe   = "probe_failure"
	FailureTimeout = "timeout"
	FailureOld     = "old_version"
	FailureTrust   = "untrusted"
)

type TrustInfo struct {
	Status              string
	Receipt             string
	Source              string
	Signer              string
	Verification        string
	VerificationReceipt string
	ArtifactSHA256      string
	Error               string
}

type Capability struct {
	Format media.Format `json:"format"`
	Read   bool         `json:"read"`
	Write  bool         `json:"write"`
}

type EngineInfo struct {
	Name                string                      `json:"name"`
	Available           bool                        `json:"available"`
	Path                string                      `json:"path"`
	ProbePath           string                      `json:"probe_path,omitempty"`
	Version             string                      `json:"version"`
	Managed             bool                        `json:"managed"`
	Capabilities        map[media.Format]Capability `json:"capabilities,omitempty"`
	Muxers              map[media.Format]bool       `json:"copy_targets,omitempty"`
	Codecs              map[media.Format]string     `json:"-"`
	Error               string                      `json:"error,omitempty"`
	ErrorKind           string                      `json:"error_kind,omitempty"`
	Trust               string                      `json:"trust"`
	Receipt             string                      `json:"receipt"`
	Source              string                      `json:"source,omitempty"`
	Signer              string                      `json:"signer,omitempty"`
	Verification        string                      `json:"verification,omitempty"`
	VerificationReceipt string                      `json:"verification_receipt,omitempty"`
	ArtifactSHA256      string                      `json:"artifact_sha256,omitempty"`
	Recommendation      string                      `json:"recommendation,omitempty"`

	imageMagickCandidates []EngineInfo
	retryDiscovery        bool
}

func (e EngineInfo) SupportsRead(format media.Format) bool {
	capability, ok := e.Capabilities[format]
	return ok && capability.Read
}

func (e EngineInfo) SupportsWrite(format media.Format) bool {
	capability, ok := e.Capabilities[format]
	return ok && capability.Write
}

func (e EngineInfo) SupportsMux(format media.Format) bool { return e.Muxers[format] }

func (e EngineInfo) WebMTranscodeLimitation(probe ProbeInfo) string {
	if e.Codecs[media.WebM] == "" {
		return "ffmpeg cannot transcode webm without a non-experimental WebM video encoder"
	}
	if !e.SupportsWrite(media.WebM) {
		for _, stream := range probe.Streams {
			if stream.Type == "audio" {
				return "ffmpeg cannot transcode webm audio without a non-experimental Vorbis or Opus audio encoder"
			}
		}
	}
	return ""
}

type Path struct {
	From        media.Format `json:"from"`
	To          media.Format `json:"to"`
	Kind        media.Kind   `json:"kind"`
	TargetKind  media.Kind   `json:"target_kind,omitempty"`
	Engine      string       `json:"engine"`
	Requires    []string     `json:"requires"`
	Selection   string       `json:"selection,omitempty"`
	Limitations []string     `json:"limitations,omitempty"`
}

type Inventory struct {
	Engines []EngineInfo `json:"engines"`
}

func (i Inventory) Engine(name string) (EngineInfo, bool) {
	for _, item := range i.Engines {
		if item.Name == name {
			return item, true
		}
	}
	return EngineInfo{}, false
}

func (i Inventory) Paths() []Path {
	paths := []Path{}
	for _, route := range i.Routes() {
		if ok, _ := route.Available(i); !ok {
			continue
		}
		paths = append(paths, Path{
			From: route.From, To: route.To, Kind: route.From.Kind(), TargetKind: route.To.Kind(),
			Engine: route.EngineName(), Requires: route.RequiredEngines(), Selection: string(route.Selection),
			Limitations: append([]string(nil), route.Limitations...),
		})
	}
	sort.Slice(paths, func(a, b int) bool {
		if paths[a].Kind != paths[b].Kind {
			return paths[a].Kind < paths[b].Kind
		}
		if paths[a].From != paths[b].From {
			return paths[a].From < paths[b].From
		}
		return paths[a].To < paths[b].To
	})
	return paths
}

type Stream struct {
	Type       string `json:"type"`
	Codec      string `json:"codec,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	SampleRate string `json:"sample_rate,omitempty"`
	Channels   int    `json:"channels,omitempty"`
}

type ProbeInfo struct {
	timedMetadataTracks int

	// Keep lossless copy and frame decoder capabilities independent. A
	// container can be readable for remuxing without a supported decoder.
	canRemux     bool
	canTranscode bool
	Format       media.Format      `json:"format"`
	Kind         media.Kind        `json:"kind"`
	Size         int64             `json:"size"`
	Duration     float64           `json:"duration_seconds,omitempty"`
	Width        int               `json:"width,omitempty"`
	Height       int               `json:"height,omitempty"`
	Orientation  int               `json:"exif_orientation,omitempty"`
	IconSizes    [][2]int          `json:"icon_sizes,omitempty"`
	Items        int               `json:"items,omitempty"`
	Pages        int               `json:"pages,omitempty"`
	Frames       int               `json:"frames,omitempty"`
	Layers       int               `json:"layers,omitempty"`
	Animated     bool              `json:"animated,omitempty"`
	Streams      []Stream          `json:"streams,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

type Adapter interface {
	Name() string
	Probe(ctx context.Context, path string, detected media.Format, options ProbeOptions) (ProbeInfo, error)
	Convert(ctx context.Context, input, output string, source, target media.Format, options ConversionOptions) error
}

type Discovery interface {
	Discover(ctx context.Context) Inventory
	Adapter(info EngineInfo) Adapter
}

type Options struct {
	ExtraSearchDirs           []string
	ExtraSearchDirsProvider   func() []string
	ManagedSearchDirsProvider func(engine string) []string
	Timeout                   time.Duration
	CachePath                 string
	CacheTTL                  time.Duration
	TrustProvider             func(name, path string) TrustInfo
}

func CanStreamCopy(probe ProbeInfo, target media.Format) bool {
	if target.Kind() != media.KindVideo {
		return false
	}
	videoCodec, audioCodec := "", ""
	for _, stream := range probe.Streams {
		switch stream.Type {
		case "video":
			if videoCodec == "" {
				videoCodec = strings.ToLower(stream.Codec)
			}
		case "audio":
			if audioCodec == "" {
				audioCodec = strings.ToLower(stream.Codec)
			}
		}
	}
	if videoCodec == "" || !containerSupportsCodec(target, "video", videoCodec) {
		return false
	}
	return audioCodec == "" || containerSupportsCodec(target, "audio", audioCodec)
}

func containerSupportsCodec(target media.Format, streamType, codec string) bool {
	compatible := map[media.Format]map[string]map[string]bool{
		media.MP4: {
			"video": {"h264": true, "hevc": true, "av1": true},
			"audio": {"aac": true, "mp3": true, "alac": true},
		},
		media.MOV: {
			"video": {"h264": true, "hevc": true, "prores": true, "mjpeg": true},
			"audio": {"aac": true, "alac": true, "pcm_s16le": true, "pcm_s24le": true},
		},
		media.MKV: {
			"video": {"h264": true, "hevc": true, "av1": true, "vp8": true, "vp9": true, "mpeg4": true, "mjpeg": true, "prores": true},
			"audio": {"aac": true, "mp3": true, "flac": true, "opus": true, "vorbis": true, "ac3": true, "alac": true, "pcm_s16le": true, "pcm_s24le": true},
		},
		media.WebM: {
			"video": {"vp8": true, "vp9": true, "av1": true},
			"audio": {"opus": true, "vorbis": true},
		},
	}
	streams, ok := compatible[target]
	if !ok {
		return false
	}
	return streams[streamType][codec]
}
