// Package nativevideo remuxes a conservative subset of self-contained video
// files. It checks container structure and sample references, not decodability.
package nativevideo

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type Info struct {
	Duration            float64
	Streams             []Stream
	TimedMetadataTracks int
}

type Stream struct {
	Type, Codec                   string
	Width, Height, Rate, Channels int
}

var be = binary.BigEndian
var errInvalid = errors.New("invalid or unsupported video container")

const (
	maxTracks   = 16
	maxMetadata = 16 << 20
	maxDuration = 365 * 24 * 3600
)

func Probe(ctx context.Context, path string, f media.Format) (Info, error) {
	return process(ctx, path, nil, f, "", nil)
}

// Convert creates a new output, deleting it on failure. The caller owns
// publication and any replacement of an existing file.
func Convert(ctx context.Context, input, output string, from, to media.Format, progress func(float64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch from {
	case media.MOV, media.MP4:
		if to == from || (to != media.MOV && to != media.MP4 && to != media.M4A) {
			return errInvalid
		}
	case media.MKV, media.WebM:
		if to == from || (to != media.MKV && to != media.WebM) {
			return errInvalid
		}
	default:
		return errInvalid
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = process(ctx, input, out, from, to, progress)
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		os.Remove(output)
		return err
	}
	if progress != nil {
		progress(1)
	}
	return nil
}

type source struct {
	ctx      context.Context
	in, out  *os.File
	size     int64
	progress func(float64)
}

func process(ctx context.Context, path string, out *os.File, from, to media.Format, progress func(float64)) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	in, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return Info{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < 16 {
		return Info{}, errInvalid
	}
	s := source{ctx, in, out, stat.Size(), progress}
	var info Info
	switch from {
	case media.MP4, media.MOV, media.M4A:
		info, err = s.iso(from, to)
	case media.MKV, media.WebM:
		info, err = s.matroska(from, to)
	default:
		err = errInvalid
	}
	if err != nil {
		return Info{}, fmt.Errorf("native %s: %w", from, err)
	}
	return info, ctx.Err()
}

func (s *source) report(n int64) {
	if s.progress != nil {
		s.progress(.99 * float64(n) / float64(s.size))
	}
}

func (s *source) read(pos, size, limit int64) ([]byte, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	if pos < 0 || size < 0 || size > limit || size > s.size-pos {
		return nil, errInvalid
	}
	b := make([]byte, size)
	_, err := s.in.ReadAt(b, pos)
	return b, err
}

func write(w io.Writer, parts ...[]byte) error {
	for _, b := range parts {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}
