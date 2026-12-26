package engine

import (
	"context"
	"fmt"
	"strconv"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/nativetranscode"
	"github.com/ignaciomontenegroc/file2x/internal/nativevideo"
)

func isFrameConversion(from, to media.Format) bool {
	return from.Kind() == media.KindVideo && (to == media.AVI || to == media.GIF) ||
		to.Kind() == media.KindVideo && (from == media.AVI || from == media.GIF) ||
		from == media.MP4 && to == media.MOV || from == media.MOV && to == media.MP4
}

func isRemux(from, to media.Format) bool {
	switch from {
	case media.MP4, media.MOV:
		return to == media.M4A || (to != from && (to == media.MP4 || to == media.MOV))
	case media.MKV, media.WebM:
		return to != from && (to == media.MKV || to == media.WebM)
	case media.M4A:
		return to == media.AAC
	case media.AAC:
		return to == media.M4A
	}
	return false
}

// BuiltinMethod is shared by info and conversion planning. Call it only for
// declared routes. A successful file probe need not enable every destination.
func BuiltinMethod(p ProbeInfo, target media.Format, mode Mode, resize bool) (Method, error) {
	unsupported := func(message string) (Method, error) {
		return "", apperr.New(apperr.KindUnsupported, message)
	}
	if reason := p.Metadata["conversion_unavailable"]; reason != "" {
		return unsupported(reason)
	}
	// Prefer packet copy for ISO containers unless resizing, --mode transcode,
	// or a stream layout that can only be handled by the frame decoder.
	frames := isFrameConversion(p.Format, target)
	if isRemux(p.Format, target) && !(frames && mode != ModeCopy && (mode == ModeTranscode || resize || !p.canRemux)) {
		if resize || mode == ModeTranscode {
			return unsupported("this route copies compatible streams without resizing or re-encoding")
		}
		if p.Kind == media.KindVideo && !p.canRemux {
			return unsupported("input streams cannot be copied to " + string(target))
		}
		if target == media.M4A && p.Kind == media.KindVideo {
			count := 0
			for _, s := range p.Streams {
				if s.Type == "audio" && s.Codec == "aac" {
					count++
				}
			}
			if count != 1 {
				return unsupported("M4A extraction requires exactly one AAC-LC track")
			}
		}
		return MethodCopy, nil
	}
	if mode == ModeCopy {
		return unsupported("this conversion requires decoding and encoding. Use --mode auto or transcode")
	}
	if frames {
		if !p.canTranscode {
			return unsupported("frame conversion requires a supported GIF, Motion JPEG or H.264 intra PCM clip")
		}
		for _, s := range p.Streams {
			if s.Type == "audio" && target == media.GIF {
				return unsupported(fmt.Sprintf("cannot preserve the %s audio track in %s", s.Codec, target))
			}
		}
	}
	if p.Kind == media.KindAudio && resize {
		return unsupported("audio cannot be resized with --width or --height")
	}
	if target == media.MP3 {
		if len(p.Streams) != 1 || p.Streams[0].Channels < 1 || p.Streams[0].Channels > 2 {
			return unsupported("MP3 encoding requires mono or stereo PCM")
		}
		switch p.Streams[0].SampleRate {
		case "8000", "11025", "12000", "16000", "22050", "24000", "32000", "44100", "48000", "64000", "88200", "96000", "176400", "192000":
		default:
			return unsupported("sample rate is unsupported for MP3 encoding")
		}
	}
	return MethodTranscode, nil
}

// LimitationsForProbe keeps general codec requirements in the format catalog
// and reports only applicable losses for a specific MOV input.
func (r Route) LimitationsForProbe(p ProbeInfo) []string {
	if r.From != media.MOV || r.To != media.MP4 || r.EngineName() != Builtin {
		return append([]string(nil), r.Limitations...)
	}
	switch p.timedMetadataTracks {
	case 0:
		return nil
	case 1:
		return []string{"The MP4 excludes 1 QuickTime timed metadata track."}
	default:
		return []string{fmt.Sprintf("The MP4 excludes %d QuickTime timed metadata tracks.", p.timedMetadataTracks)}
	}
}

func probeVideo(ctx context.Context, path string, p *ProbeInfo, opts ProbeOptions) error {
	if p.Format == media.AVI || opts.ValidateFrames {
		return probeFrameCodec(ctx, path, p)
	}
	v, err := nativevideo.Probe(ctx, path, p.Format)
	if err == nil {
		p.canRemux = true
		p.timedMetadataTracks = v.TimedMetadataTracks
		p.Duration = v.Duration
		for _, s := range v.Streams {
			stream := Stream{Type: s.Type, Codec: s.Codec, Width: s.Width, Height: s.Height, Channels: s.Channels}
			if s.Rate > 0 {
				stream.SampleRate = strconv.Itoa(s.Rate)
			}
			if s.Type == "video" && p.Width == 0 {
				p.Width, p.Height = s.Width, s.Height
			}
			p.Streams = append(p.Streams, stream)
		}
	}
	if p.Format != media.MOV && p.Format != media.MP4 || ctx.Err() != nil {
		return err
	}
	// For a copy, never force a full frame decode. For inspection, advertise
	// only the modes that actually accept the tracks in this file.
	if err != nil || (!opts.OutputValidation && (opts.Target == "" || opts.RequireFrames || !isRemux(p.Format, opts.Target))) {
		if frameErr := probeFrameCodec(ctx, path, p); frameErr == nil {
			return nil
		} else if err != nil {
			return fmt.Errorf("%w. Frame decoder: %v", err, frameErr)
		}
	}
	return err
}

func probeFrameCodec(ctx context.Context, path string, p *ProbeInfo) error {
	v, err := nativetranscode.Probe(ctx, path, p.Format)
	if err != nil {
		return err
	}
	p.canTranscode = true
	p.Frames, p.Duration = v.Frames, v.Duration
	p.Width, p.Height = v.Width, v.Height
	if p.Format != media.GIF && !p.canRemux {
		p.Streams = []Stream{{Type: "video", Codec: v.Codec, Width: v.Width, Height: v.Height}}
		if v.Rate > 0 {
			p.Streams = append(p.Streams, Stream{Type: "audio", Codec: "pcm_s16le", SampleRate: strconv.Itoa(v.Rate), Channels: v.Channels})
		}
	}
	return nil
}
