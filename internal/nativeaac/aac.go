// Package nativeaac repackages AAC-LC access units between ADTS and M4A.
// It validates framing and sample references without decoding the audio.
package nativeaac

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// Samples counts coded samples per channel, including priming and padding.
// ADTS has no equivalent of MP4 edit lists or gapless playback metadata.
type Info struct {
	Rate, Channels int
	Samples        int64
}

const (
	maxPacket    = 8191 - 7  // ADTS frame_length includes the header.
	maxFrames    = 4_000_000 // Fits version 0 durations and a 16 MiB sample table.
	frameSamples = 1024
)

var be = binary.BigEndian
var rates = [...]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

type config struct {
	index, layout byte
}

func (c config) valid() bool {
	return int(c.index) < len(rates) && c.layout >= 1 && c.layout <= 7
}

func (c config) info(frames int) Info {
	channels := int(c.layout)
	if channels == 7 {
		channels = 8
	}
	return Info{rates[c.index], channels, int64(frames) * frameSamples}
}

type source struct {
	ctx      context.Context
	in, out  *os.File
	size     int64
	progress func(float64)
}

func (s source) report(pos int64) {
	if s.progress != nil {
		s.progress(.99 * float64(pos) / float64(s.size))
	}
}

// Probe checks all frame headers or the complete M4A sample index.
func Probe(ctx context.Context, path string, f media.Format) (Info, error) {
	return process(ctx, path, nil, f, nil)
}

// Convert creates a new file and removes incomplete output on failure.
func Convert(ctx context.Context, input, output string, from, to media.Format, progress func(float64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !(from == media.AAC && to == media.M4A || from == media.M4A && to == media.AAC) {
		return fmt.Errorf("unsupported AAC conversion %s to %s", from, to)
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = process(ctx, input, out, from, progress)
	if closeErr := out.Close(); err == nil {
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

func process(ctx context.Context, path string, out *os.File, f media.Format, progress func(float64)) (Info, error) {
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
	if !stat.Mode().IsRegular() || stat.Size() == 0 {
		return Info{}, errors.New("expected a nonempty regular audio file")
	}
	s := source{ctx, in, out, stat.Size(), progress}
	var info Info
	switch f {
	case media.AAC:
		info, err = s.adts()
	case media.M4A:
		info, err = s.m4a()
	default:
		return Info{}, fmt.Errorf("unsupported AAC input %q", f)
	}
	if err != nil {
		return Info{}, fmt.Errorf("read %s: %w", f, err)
	}
	return info, ctx.Err()
}

// Match the leading ID3v2 tag limit used by media.Detect.
func skipID3(r *bufio.Reader) (int, error) {
	h, _ := r.Peek(10)
	if len(h) < 3 || string(h[:3]) != "ID3" {
		return 0, nil
	}
	if len(h) < 10 || h[3] < 2 || h[3] > 4 {
		return 0, errors.New("invalid ID3 header")
	}
	n := 0
	for _, b := range h[6:10] {
		if b >= 128 {
			return 0, errors.New("invalid ID3 size")
		}
		n = n*128 + int(b)
	}
	n += 10
	if h[3] == 4 && h[5]&16 != 0 {
		n += 10
	}
	if n > 1<<20 {
		return 0, errors.New("ID3 tag exceeds 1 MiB")
	}
	return r.Discard(n)
}

func (s source) adts() (Info, error) {
	r := bufio.NewReaderSize(io.LimitReader(s.in, s.size), 64<<10)
	start, err := skipID3(r)
	if err != nil {
		return Info{}, err
	}
	var mux movieWriter
	if s.out != nil {
		if err := mux.start(s.out); err != nil {
			return Info{}, err
		}
	}
	var first config
	var id byte
	var frames int
	var h [7]byte
	var packet [maxPacket]byte
	for pos := int64(start); pos < s.size; {
		if err := s.ctx.Err(); err != nil {
			return Info{}, err
		}
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return Info{}, err
		}
		c := config{h[2] >> 2 & 15, (h[2]&1)<<2 | h[3]>>6}
		if h[0] != 0xff || h[1]&0xf6 != 0xf0 || h[2]>>6 != 1 || h[6]&3 != 0 || !c.valid() {
			return Info{}, errors.New("expected single-block AAC-LC ADTS frames")
		}
		if frames == 0 {
			first, id = c, h[1]&8
		} else if c != first || id != h[1]&8 {
			return Info{}, errors.New("ADTS configuration changed")
		}
		length := int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5]>>5)
		header := 7
		if h[1]&1 == 0 {
			header += 2
		} // Discard the transport CRC along with the header.
		if length <= header || int64(length) > s.size-pos || frames >= maxFrames {
			return Info{}, errors.New("invalid ADTS frame length or frame count")
		}
		if _, err := r.Discard(header - 7); err != nil {
			return Info{}, err
		}
		data := packet[:length-header]
		if _, err := io.ReadFull(r, data); err != nil {
			return Info{}, err
		}
		if s.out != nil {
			if err := mux.add(data); err != nil {
				return Info{}, err
			}
		}
		frames++
		pos += int64(length)
		if frames%128 == 0 || pos == s.size {
			s.report(pos)
		}
	}
	if frames == 0 {
		return Info{}, errors.New("missing ADTS frames")
	}
	if err := s.ctx.Err(); err != nil {
		return Info{}, err
	}
	if s.out != nil {
		if err := mux.finish(s.out, first); err != nil {
			return Info{}, err
		}
	}
	return first.info(frames), nil
}

func (c config) header(size int) [7]byte {
	n := size + 7
	return [7]byte{0xff, 0xf1, 0x40 | c.index<<2 | c.layout>>2,
		c.layout<<6 | byte(n>>11), byte(n >> 3), byte(n<<5) | 31, 0xfc}
}
