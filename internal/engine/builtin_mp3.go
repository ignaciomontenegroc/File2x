package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/ignaciomontenegroc/file2x/internal/mp3decode"
	"github.com/ignaciomontenegroc/file2x/internal/mp3encode"
	"github.com/ignaciomontenegroc/file2x/internal/nativeaudio"
)

func probeMP3(ctx context.Context, path string, p *ProbeInfo, validate bool) error {
	info, err := mp3decode.Probe(ctx, path)
	if err != nil {
		return err
	}
	if validate {
		encoded, err := mp3encode.Probe(ctx, path)
		if err != nil {
			return err
		}
		if encoded.Rate != info.Rate || encoded.Channels != info.Channels || encoded.Samples != info.Samples {
			return errors.New("MP3 encoder and decoder disagree on stream length or layout")
		}
	}
	p.Duration = float64(info.Samples) / float64(info.Rate)
	p.Streams = []Stream{{Type: "audio", Codec: "mp3", SampleRate: strconv.Itoa(info.Rate), Channels: info.Channels}}
	p.Metadata = map[string]string{"sample_frames": strconv.FormatInt(info.Samples, 10)}
	return nil
}

// The Layer III codec streams WAV directly. For FLAC and AIFF, keep the PCM
// intermediate inside the private output transaction, even on cancellation.
func convertMP3(ctx context.Context, input, output string, from, to media.Format, progress func(float64)) error {
	if from == media.WAV {
		return mp3encode.EncodeWAV(ctx, input, output)
	}
	if to == media.WAV {
		return mp3decode.DecodeWAV(ctx, input, output)
	}
	dir, err := fsguard.MkdirTemp(filepath.Dir(output), ".pcm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	wav := filepath.Join(dir, "intermediate.wav")
	if from == media.MP3 {
		err = mp3decode.DecodeWAV(ctx, input, wav)
	} else {
		err = nativeaudio.Convert(ctx, input, wav, from, media.WAV, nil)
	}
	if err != nil {
		return err
	}
	if progress != nil {
		progress(0.5)
	}
	if to == media.MP3 {
		return mp3encode.EncodeWAV(ctx, wav, output)
	}
	return nativeaudio.Convert(ctx, wav, output, media.WAV, to, nil)
}
