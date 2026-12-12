// Package nativeaudio converts integer PCM between WAV, AIFF and native FLAC.
package nativeaudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// Info describes one audio stream. Samples counts sample frames per channel.
type Info struct {
	Rate, Channels, Bits int
	Samples              int64
	Codec                string
}

func (i Info) width() int { return (i.Bits + 7) / 8 }

type source struct {
	Info
	data *io.SectionReader
	pcm  pcmLayout
	flac *streamInfo
}

func open(ctx context.Context, path string, f media.Format) (*os.File, source, error) {
	if err := ctx.Err(); err != nil {
		return nil, source{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, source{}, err
	}
	var s source
	stat, err := file.Stat()
	if err == nil {
		switch {
		case !stat.Mode().IsRegular():
			err = errors.New("audio input must be a regular file")
		case f == media.WAV || f == media.AIFF:
			s, err = readPCM(ctx, file, stat.Size(), f)
		case f == media.FLAC:
			s, err = readFLAC(ctx, file, stat.Size())
		default:
			err = fmt.Errorf("unsupported audio input %q", f)
		}
	}
	if err != nil {
		file.Close()
		return nil, source{}, fmt.Errorf("read %s: %w", f, err)
	}
	return file, s, nil
}

// Probe validates the container and, for FLAC, the encoded frames and checksum.
func Probe(ctx context.Context, path string, f media.Format) (Info, error) {
	file, s, err := open(ctx, path, f)
	if err != nil {
		return Info{}, err
	}
	defer file.Close()
	if s.flac != nil {
		s.Samples, err = s.decodeFLAC(ctx, nil)
		if err != nil {
			return Info{}, err
		}
	}
	return s.Info, ctx.Err()
}

const blockSize = 4096
const maxOutput = 1 << 32

// Convert writes a new file and removes incomplete output on error. The caller
// owns publication. Audio samples are signed and interleaved between codecs.
func Convert(ctx context.Context, input, output string, from, to media.Format, progress func(float64)) (err error) {
	in, s, err := open(ctx, input, from)
	if err != nil {
		return err
	}
	defer in.Close()
	if to != media.FLAC && to != media.WAV && to != media.AIFF {
		return fmt.Errorf("unsupported audio output %q", to)
	}
	if progress != nil {
		progress(0)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(output)
		} else if progress != nil {
			progress(1)
		}
	}()
	var write func([]int32) error
	var finish func(int64) error
	if to == media.FLAC {
		enc := newFLACEncoder(out, s.Info)
		write, finish = enc.write, enc.finish
	} else {
		enc := pcmEncoder{out: out, Info: s.Info, wav: to == media.WAV}
		write, finish = enc.write, enc.finish
	}
	var count int64
	emit := func(p []int32) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := write(p); err != nil {
			return err
		}
		count += int64(len(p) / s.Channels)
		if progress != nil && count < s.Samples {
			progress(float64(count) / float64(s.Samples))
		}
		return ctx.Err()
	}
	if s.flac != nil {
		_, err = s.decodeFLAC(ctx, emit)
	} else {
		err = s.decodePCM(emit)
	}
	if err != nil {
		return err
	}
	if err = finish(count); err != nil {
		return err
	}
	return ctx.Err()
}
