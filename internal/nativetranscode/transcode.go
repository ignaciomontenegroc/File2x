// Package nativetranscode decodes and encodes short, self-contained clips.
// Each conversion processes one play of a GIF or one independent video track.
// The only supported audio is unshifted 16-bit little-endian PCM.
package nativetranscode

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"math"
	"os"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

// Info describes all supported streams. Rate and Channels are zero for silent video.
type Info struct {
	Width, Height, Frames int
	Duration              float64
	Codec                 string
	Rate, Channels        int
}

var (
	le         = binary.LittleEndian
	be         = binary.BigEndian
	errInvalid = errors.New("malformed or unsupported video")
	errLimit   = errors.New("clip exceeds native transcode limits")
	errAudio   = errors.New("only one unshifted 16-bit little-endian mono or stereo PCM track is supported")
)

const (
	maxFile        = 1 << 30
	maxFrameBytes  = 32 << 20
	maxMetadata    = 8 << 20
	maxSide        = 4096
	maxPixels      = 4096 * 2160
	maxFrames      = 60_000
	maxTotalPixels = 600_000_000
	maxGIFPixels   = 64_000_000
	maxSeconds     = 24 * 60 * 60
)

type sample struct {
	offset int64
	size   int
	ticks  uint32
}

type clip struct {
	Info
	ctx          context.Context
	file         *os.File
	size         int64
	scale        uint32
	duration     uint32
	video, audio []sample
	audioBytes   int64
	animation    *gif.GIF
}

// Probe validates the sample references and decodes the complete video.
func Probe(ctx context.Context, path string, format media.Format) (Info, error) {
	c, err := open(ctx, path, format)
	if err != nil {
		return Info{}, err
	}
	defer c.file.Close()
	if c.animation == nil {
		for _, s := range c.video {
			if _, err := c.decode(s); err != nil {
				return Info{}, err
			}
		}
	}
	return c.Info, ctx.Err()
}

// Convert writes a new file, preserving the aspect ratio within the requested
// bounding box. A zero dimension is unconstrained. It never replaces a file.
func Convert(ctx context.Context, input, output string, from, to media.Format, width, height int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if from == to || (to != media.AVI && to != media.MOV && to != media.MP4 && to != media.GIF) {
		return fmt.Errorf("unsupported frame conversion from %s to %s", from, to)
	}
	c, err := open(ctx, input, from)
	if err != nil {
		return err
	}
	defer c.file.Close()
	if c.Rate != 0 && to == media.GIF {
		return errors.New("GIF cannot preserve the audio track")
	}
	if width < 0 || height < 0 || width > maxSide || height > maxSide {
		return errLimit
	}
	ratio := 1.0
	if width > 0 {
		ratio = float64(width) / float64(c.Width)
	}
	if height > 0 && (width == 0 || float64(height)/float64(c.Height) < ratio) {
		ratio = float64(height) / float64(c.Height)
	}
	w, h := max(1, int(math.Round(float64(c.Width)*ratio))), max(1, int(math.Round(float64(c.Height)*ratio)))
	if !validDimensions(w, h, len(c.video)) {
		return errLimit
	}
	f, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			f.Close()
			os.Remove(output)
		}
	}()
	dst := &outputFile{File: f, ctx: ctx, limit: maxFile}
	switch to {
	case media.AVI:
		err = c.writeAVI(dst, w, h)
	case media.GIF:
		// Every successful output must also fit the GIF input budget.
		dst.limit = maxFrameBytes
		err = c.writeGIF(dst, w, h)
	default:
		err = c.writeISO(dst, w, h, to)
	}
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	success = true
	return nil
}

func validDimensions(w, h, n int) bool {
	return w > 0 && h > 0 && w <= maxSide && h <= maxSide && w*h <= maxPixels &&
		n > 0 && n <= maxFrames && n <= maxTotalPixels/(w*h)
}

func open(ctx context.Context, path string, format media.Format) (*clip, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	c := &clip{ctx: ctx, file: f}
	if err = c.parse(format); err != nil {
		f.Close()
		return nil, fmt.Errorf("native %s: %w", format, err)
	}
	return c, nil
}

func (c *clip) parse(format media.Format) error {
	st, err := c.file.Stat()
	if err != nil {
		return err
	}
	c.size = st.Size()
	if !st.Mode().IsRegular() || c.size < 13 || c.size > maxFile {
		return errLimit
	}
	switch format {
	case media.AVI:
		err = c.readAVI()
	case media.MP4, media.MOV:
		err = c.readISO(format)
	case media.GIF:
		err = c.readGIF()
	default:
		return errInvalid
	}
	if err != nil {
		return err
	}
	c.Frames = len(c.video)
	if !validDimensions(c.Width, c.Height, c.Frames) || c.scale == 0 {
		return errLimit
	}
	var ticks uint64
	for _, s := range c.video {
		if s.ticks == 0 || s.size > maxFrameBytes || (s.size <= 0 && c.animation == nil) {
			return errInvalid
		}
		ticks += uint64(s.ticks)
	}
	if ticks > math.MaxUint32 || ticks > uint64(c.scale)*maxSeconds {
		return errLimit
	}
	c.duration = uint32(ticks)
	c.Duration = float64(ticks) / float64(c.scale)
	if c.Rate != 0 {
		if c.Channels < 1 || c.Channels > 2 || c.Rate < 1 || c.Rate > 65535 ||
			c.audioBytes <= 0 || c.audioBytes%int64(2*c.Channels) != 0 {
			return errAudio
		}
		c.Duration = max(c.Duration, float64(c.audioBytes)/float64(2*c.Channels*c.Rate))
		if c.Duration > maxSeconds {
			return errLimit
		}
	}
	return c.ctx.Err()
}

func (c *clip) read(off int64, n int) ([]byte, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	if off < 0 || n < 0 || n > maxFrameBytes || int64(n) > c.size-off {
		return nil, errInvalid
	}
	b := make([]byte, n)
	_, err := c.file.ReadAt(b, off)
	return b, err
}

func (c *clip) decode(s sample) (image.Image, error) {
	b, err := c.read(s.offset, s.size)
	if err != nil {
		return nil, err
	}
	if c.Codec == "h264" {
		return decodeAVC(b, c.Width, c.Height)
	}
	// Check the dimensions before allowing the JPEG decoder to allocate.
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width != c.Width || cfg.Height != c.Height ||
		!bytes.HasSuffix(b, []byte{0xff, 0xd9}) {
		return nil, errors.New("invalid or mismatched Motion JPEG sample")
	}
	return jpeg.Decode(bytes.NewReader(b))
}

func (c *clip) frames(w, h int, emit func(*image.RGBA, uint32) error) error {
	var canvas *image.RGBA
	if c.animation != nil {
		canvas = c.background()
	}
	for i, s := range c.video {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		var src image.Image
		if canvas != nil {
			src, canvas = c.gifFrame(canvas, i)
		} else {
			img, err := c.decode(s)
			if err != nil {
				return fmt.Errorf("frame %d: %w", i+1, err)
			}
			src = img
		}
		frame := rgba(src)
		if w != c.Width || h != c.Height {
			frame = resize(frame, w, h)
		}
		if err := emit(frame, s.ticks); err != nil {
			return err
		}
	}
	return c.ctx.Err()
}

func rgba(src image.Image) *image.RGBA {
	if p, ok := src.(*image.RGBA); ok {
		return p
	}
	p := image.NewRGBA(src.Bounds())
	draw.Draw(p, p.Rect, src, image.Point{}, draw.Src)
	return p
}

// Bilinear sampling at pixel centers, extending edge pixels at the boundary.
func resize(src *image.RGBA, w, h int) *image.RGBA {
	pos := func(i, n, source int) (int, int, int) {
		x := max(0, min((2*i+1)*source*128/n-128, (source-1)*256))
		return x / 256, min(x/256+1, source-1), x % 256
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1, v := pos(y, h, src.Rect.Dy())
		for x := range w {
			x0, x1, u := pos(x, w, src.Rect.Dx())
			a, b := src.PixOffset(x0, y0), src.PixOffset(x1, y0)
			d, e := src.PixOffset(x0, y1), src.PixOffset(x1, y1)
			p := dst.PixOffset(x, y)
			for k := range 3 {
				top := int(src.Pix[a+k])*(256-u) + int(src.Pix[b+k])*u
				bot := int(src.Pix[d+k])*(256-u) + int(src.Pix[e+k])*u
				dst.Pix[p+k] = byte((top*(256-v) + bot*v + 32768) >> 16)
			}
			dst.Pix[p+3] = 255
		}
	}
	return dst
}

func motionJPEG(img *image.RGBA) ([]byte, error) {
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 94})
	return buf.Bytes(), err
}

type outputFile struct {
	*os.File
	ctx        context.Context
	pos, limit int64
}

func (out *outputFile) Write(p []byte) (int, error) {
	if err := out.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > out.limit-out.pos {
		return 0, errLimit
	}
	n, err := out.File.Write(p)
	out.pos += int64(n)
	return n, err
}

func (c *clip) writePCM(out *outputFile) error {
	buf := make([]byte, 128<<10)
	for _, s := range c.audio {
		for n := 0; n < s.size; {
			b := buf[:min(len(buf), s.size-n)]
			if _, err := c.file.ReadAt(b, s.offset+int64(n)); err != nil {
				return err
			}
			if _, err := out.Write(b); err != nil {
				return err
			}
			n += len(b)
		}
	}
	return nil
}
