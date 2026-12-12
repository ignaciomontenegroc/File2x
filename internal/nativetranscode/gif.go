package nativetranscode

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
)

// Bound the decoded frame count and pixel storage before DecodeAll allocates
// anything. Work from the same immutable bytes for both passes.
func (c *clip) readGIF() error {
	if c.size > maxFrameBytes {
		return errLimit
	}
	data, err := c.read(0, int(c.size))
	if err != nil {
		return err
	}
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return err
	}
	c.Width, c.Height = cfg.Width, cfg.Height
	if !validDimensions(c.Width, c.Height, 1) {
		return errLimit
	}
	tableSize := func(packed byte) int {
		if packed&128 == 0 {
			return 0
		}
		return 6 << int(packed&7)
	}
	count := 0
	p := 13 + tableSize(data[10])
	for p < len(data) && data[p] != 0x3b {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		switch data[p] {
		case 0x21: // Extension label followed by sub-blocks.
			// A plain text extension would require rendering another frame.
			if p+2 > len(data) || data[p+1] == 1 {
				return errInvalid
			}
			p += 2
		case 0x2c:
			if p+11 > len(data) {
				return errInvalid
			}
			count++
			if count > 4096 || count > maxGIFPixels/(c.Width*c.Height) {
				return errLimit
			}
			p += 11 + tableSize(data[p+9]) // descriptor, palette and LZW code size
		default:
			return errInvalid
		}
		for {
			if p >= len(data) {
				return errInvalid
			}
			n := int(data[p])
			p += n + 1
			if n == 0 {
				break
			}
		}
	}
	if p != len(data)-1 || count == 0 {
		return errInvalid
	}
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if len(g.Image) != count {
		return errInvalid
	}
	c.animation, c.scale, c.Codec = g, 100, "gif"
	for i, d := range g.Delay {
		if g.Disposal[i] > gif.DisposalPrevious {
			return errInvalid
		}
		if d == 0 {
			d = 10 // No specified delay. Use 100 ms per frame.
		}
		c.video = append(c.video, sample{ticks: uint32(d)})
	}
	return nil
}

func (c *clip) background() *image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, c.Width, c.Height))
	draw.Draw(canvas, canvas.Rect, c.backgroundColor(), image.Point{}, draw.Src)
	return canvas
}

func (c *clip) backgroundColor() *image.Uniform {
	g := c.animation
	idx := int(g.BackgroundIndex)
	if p, ok := g.Config.ColorModel.(color.Palette); ok && idx < len(p) {
		if idx < len(g.Image[0].Palette) {
			if _, _, _, a := g.Image[0].Palette[idx].RGBA(); a == 0 {
				return image.White
			}
		}
		return image.NewUniform(p[idx])
	}
	return image.White
}

// Return the displayed image and the canvas to use for the next frame.
func (c *clip) gifFrame(canvas *image.RGBA, i int) (*image.RGBA, *image.RGBA) {
	g := c.animation
	frame := g.Image[i]
	next := canvas
	if g.Disposal[i] == gif.DisposalPrevious {
		canvas = image.NewRGBA(canvas.Rect)
		copy(canvas.Pix, next.Pix)
	}
	draw.Draw(canvas, frame.Rect, frame, frame.Rect.Min, draw.Over)
	if g.Disposal[i] == gif.DisposalBackground {
		next = image.NewRGBA(canvas.Rect)
		copy(next.Pix, canvas.Pix)
		draw.Draw(next, frame.Rect, c.backgroundColor(), image.Point{}, draw.Src)
	}
	return canvas, next
}

func (c *clip) writeGIF(out *outputFile, w, h int) error {
	if c.Frames > 4096 || c.Frames > maxGIFPixels/(w*h) {
		return errLimit
	}
	// Rounding absolute end times avoids accumulated drift at 24/30 fps.
	var ticks, previous uint64
	g := &gif.GIF{}
	err := c.frames(w, h, func(img *image.RGBA, d uint32) error {
		ticks += uint64(d)
		end := (ticks*100 + uint64(c.scale)/2) / uint64(c.scale)
		if end <= previous || end-previous > 65535 {
			return errors.New("frame duration cannot be represented by GIF")
		}
		g.Delay = append(g.Delay, int(end-previous))
		previous = end
		frame := image.NewPaletted(img.Rect, palette.Plan9)
		draw.FloydSteinberg.Draw(frame, img.Rect, img, image.Point{})
		g.Image = append(g.Image, frame)
		return nil
	})
	if err != nil {
		return err
	}
	return gif.EncodeAll(out, g)
}
