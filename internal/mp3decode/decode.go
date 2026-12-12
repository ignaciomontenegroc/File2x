// Package mp3decode decodes MPEG-1 Layer III streams to signed 16-bit WAV.
// It handles mono, dual-channel, stereo and mid/side stereo, including VBR.
// Other MPEG versions, free format, emphasis and intensity stereo are rejected.
package mp3decode

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// Info describes the decoded stream. Samples counts frames per channel
// after trimming any encoder delay and padding indicated by the LAME tag.
type Info struct {
	Rate, Channels int
	Samples        int64
}

const (
	maxFrame      = 144000*320/32000 + 1
	wavHeaderSize = 44
)

type decoder struct {
	main      [511 + maxFrame]byte
	available int
	filter    [2]synthesis
	out       *bufio.Writer
	skip      int
}

// Probe checks all frames, including the reservoir and Huffman payload,
// without running the synthesis filters or allocating the decoded audio.
func Probe(ctx context.Context, path string) (Info, error) {
	return new(decoder).read(ctx, path)
}

// DecodeWAV creates output exclusively and removes incomplete files on failure.
func DecodeWAV(ctx context.Context, input, output string) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(output)
		}
	}()
	if _, err = file.Seek(wavHeaderSize, io.SeekStart); err != nil {
		return err
	}
	d := decoder{out: bufio.NewWriterSize(file, 32768)}
	info, err := d.read(ctx, input)
	if err != nil {
		return err
	}
	if err = d.out.Flush(); err != nil {
		return err
	}
	size := info.Samples * int64(info.Channels) * 2
	if err = file.Truncate(wavHeaderSize + size); err != nil {
		return err
	}
	var header [wavHeaderSize]byte
	copy(header[:], "RIFF")
	copy(header[8:], "WAVEfmt ")
	copy(header[36:], "data")
	le := binary.LittleEndian
	le.PutUint32(header[4:], uint32(36+size))
	le.PutUint32(header[16:], 16)
	le.PutUint16(header[20:], 1)
	le.PutUint16(header[22:], uint16(info.Channels))
	le.PutUint32(header[24:], uint32(info.Rate))
	le.PutUint32(header[28:], uint32(info.Rate*info.Channels*2))
	le.PutUint16(header[32:], uint16(info.Channels*2))
	le.PutUint16(header[34:], 16)
	le.PutUint32(header[40:], uint32(size))
	if _, err = file.WriteAt(header[:], 0); err != nil {
		return err
	}
	return ctx.Err()
}

func (d *decoder) writePCM(pcm *[2][576]float64, channels int) error {
	var buf [2 * 576 * 2]byte
	first := min(d.skip, 576)
	d.skip -= first
	n := 0
	for i := first; i < 576; i++ {
		for ch := range channels {
			v := max(-32768, min(32767, math.Round(pcm[ch][i])))
			binary.LittleEndian.PutUint16(buf[n:], uint16(int16(v)))
			n += 2
		}
	}
	_, err := d.out.Write(buf[:n])
	return err
}

func (d *decoder) read(ctx context.Context, path string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return Info{}, err
	}
	if !stat.Mode().IsRegular() {
		return Info{}, errors.New("MP3 input must be a regular file")
	}
	start, err := audioStart(file, stat.Size())
	if err != nil {
		return Info{}, err
	}
	remaining := stat.Size() - start
	reader := bufio.NewReaderSize(io.NewSectionReader(file, start, remaining), 32768)
	var info Info
	var tag gapless
	var frame [maxFrame]byte
	var frames int64
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return Info{}, err
		}
		if _, err := io.ReadFull(reader, frame[:4]); err != nil {
			return Info{}, err
		}
		if remaining == 128 && string(frame[:3]) == "TAG" {
			break
		}
		h, err := parseHeader(frame[:4])
		if err != nil {
			return Info{}, fmt.Errorf("MP3 byte %d: %w", stat.Size()-remaining, err)
		}
		if int64(h.size) > remaining {
			return Info{}, errors.New("truncated MP3 frame")
		}
		if _, err := io.ReadFull(reader, frame[4:h.size]); err != nil {
			return Info{}, err
		}
		first := info.Rate == 0
		if first {
			info.Rate, info.Channels = h.rate, h.channels
		} else if info.Rate != h.rate || info.Channels != h.channels {
			return Info{}, errors.New("MP3 format changes within stream")
		}
		remaining -= int64(h.size)
		side, payload, err := h.side(frame[:h.size])
		if err != nil {
			return Info{}, fmt.Errorf("MP3 frame %d: %w", frames+1, err)
		}
		if first {
			if string(frame[36:40]) == "VBRI" {
				return Info{}, errors.New("unsupported MP3 VBRI header")
			}
			if string(payload[:4]) == "Xing" || string(payload[:4]) == "Info" {
				if !side.empty() {
					return Info{}, errors.New("invalid MP3 metadata frame")
				}
				tag, err = parseXing(payload)
				if err != nil {
					return Info{}, err
				}
				d.skip = tag.front
				continue
			}
		}
		frames++
		info.Samples += 1152
		if info.Samples*int64(2*h.channels)+36 > math.MaxUint32 {
			return Info{}, errors.New("MP3 exceeds WAV size limit")
		}
		if err := d.frame(h, &side, payload); err != nil {
			return Info{}, fmt.Errorf("MP3 frame %d: %w", frames, err)
		}
	}
	if tag.frames != 0 && tag.frames != frames {
		return Info{}, errors.New("MP3 Xing frame count mismatch")
	}
	info.Samples -= int64(tag.front + tag.back)
	if info.Samples <= 0 {
		return Info{}, errors.New("no MP3 audio samples")
	}
	return info, ctx.Err()
}
