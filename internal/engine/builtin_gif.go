package engine

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"io"
	"os"
	"sort"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
)

// Check the full sequence before DecodeAll allocates the frames. Even a tiny
// subrectangle can represent a full canvas when disposal is applied.
func gifDimensions(r io.Reader) (int, int, int, error) {
	in := bufio.NewReader(r)
	var header [13]byte
	if _, err := io.ReadFull(in, header[:]); err != nil {
		return 0, 0, 0, err
	}
	if string(header[:6]) != "GIF89a" && string(header[:6]) != "GIF87a" {
		return 0, 0, 0, errors.New("invalid GIF signature")
	}
	le := binary.LittleEndian
	w, h := int(le.Uint16(header[6:])), int(le.Uint16(header[8:]))
	if err := checkPixels(w, h); err != nil {
		return 0, 0, 0, err
	}
	skipPalette := func(flags byte) error {
		if flags&128 == 0 {
			return nil
		}
		_, err := in.Discard(6 << uint(flags&7))
		return err
	}
	if err := skipPalette(header[10]); err != nil {
		return 0, 0, 0, err
	}
	count := 0
	for {
		tag, err := in.ReadByte()
		if err != nil {
			return 0, 0, 0, err
		}
		switch tag {
		case 0x3b:
			if count == 0 {
				return 0, 0, 0, errors.New("empty GIF")
			}
			return w, h, count, nil
		case 0x21:
			if _, err = in.ReadByte(); err != nil {
				return 0, 0, 0, err
			}
		case 0x2c:
			var d [9]byte
			if _, err = io.ReadFull(in, d[:]); err != nil {
				return 0, 0, 0, err
			}
			dx, dy := int(le.Uint16(d[4:])), int(le.Uint16(d[6:]))
			if dx == 0 || dy == 0 || dx+int(le.Uint16(d[:])) > w || dy+int(le.Uint16(d[2:])) > h {
				return 0, 0, 0, errors.New("invalid GIF frame rectangle")
			}
			count++
			if count > 4096 || count > maxPixels/(w*h) {
				return 0, 0, 0, apperr.New(apperr.KindLimitExceeded, "GIF exceeds frame or pixel limit")
			}
			if err = skipPalette(d[8]); err != nil {
				return 0, 0, 0, err
			}
			if _, err = in.ReadByte(); err != nil {
				return 0, 0, 0, err
			}
		default:
			return 0, 0, 0, errors.New("unknown GIF block")
		}
		for {
			length, err := in.ReadByte()
			if err != nil {
				return 0, 0, 0, err
			}
			if length == 0 {
				break
			}
			if _, err = in.Discard(int(length)); err != nil {
				return 0, 0, 0, err
			}
		}
	}
}

func gifBackground(g *gif.GIF, frame *image.Paletted) *image.Uniform {
	global, _ := g.Config.ColorModel.(color.Palette)
	if int(g.BackgroundIndex) >= len(global) {
		return image.Transparent
	}
	// DecodeAll applies transparency only to the frame palette. A local
	// palette's transparent index need not match the global background index.
	for _, c := range frame.Palette {
		if _, _, _, a := c.RGBA(); a == 0 {
			return image.Transparent
		}
	}
	return image.NewUniform(global[g.BackgroundIndex])
}

func gifFrames(ctx context.Context, file *os.File, selection int) ([]image.Image, error) {
	r := contextReader{ctx, file}
	w, h, count, err := gifDimensions(r)
	if err != nil {
		return nil, err
	}
	if selection < 0 || selection > count {
		return nil, errors.New("GIF selection is out of range")
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	g, err := gif.DecodeAll(r)
	if err != nil {
		return nil, err
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	if bg := gifBackground(g, g.Image[0]); bg != image.Transparent {
		draw.Draw(canvas, canvas.Bounds(), bg, image.Point{}, draw.Src)
	}
	clone := func() *image.NRGBA { dst := image.NewNRGBA(canvas.Bounds()); copy(dst.Pix, canvas.Pix); return dst }
	var frames []image.Image
	for i, frame := range g.Image {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var previous *image.NRGBA
		if g.Disposal[i] == gif.DisposalPrevious {
			previous = clone()
		}
		draw.Draw(canvas, frame.Bounds(), frame, frame.Bounds().Min, draw.Over)
		if selection == i+1 {
			return []image.Image{canvas}, nil
		}
		if selection == 0 {
			frames = append(frames, clone())
		}
		switch g.Disposal[i] {
		case gif.DisposalBackground:
			draw.Draw(canvas, frame.Bounds(), gifBackground(g, frame), image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			canvas = previous
		}
	}
	return frames, nil
}

func writeGIF(ctx context.Context, out io.Writer, images []image.Image) error {
	g := &gif.GIF{LoopCount: -1}
	for _, img := range images {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := img.Bounds()
		g.Config.Width = max(g.Config.Width, b.Dx())
		g.Config.Height = max(g.Config.Height, b.Dy())
		if g.Config.Width*g.Config.Height > maxPixels/len(images) {
			return apperr.New(apperr.KindLimitExceeded, "GIF canvas exceeds frame pixel limit")
		}
		p, err := palettize(ctx, img)
		if err != nil {
			return err
		}
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, 10)
		g.Disposal = append(g.Disposal, gif.DisposalBackground)
	}
	return gif.EncodeAll(out, g)
}

// Preserve small palettes exactly. For photographic images median-cut a
// bounded histogram, then dither against that image's own palette.
func palettize(ctx context.Context, img image.Image) (*image.Paletted, error) {
	b := img.Bounds()
	p := image.NewPaletted(image.Rect(0, 0, b.Dx(), b.Dy()), nil)
	exact := map[color.NRGBA]uint8{}
	hist := make([]uint32, 1<<15)
	transparent := false
	for y := range b.Dy() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range b.Dx() {
			c := color.NRGBAModel.Convert(img.At(x+b.Min.X, y+b.Min.Y)).(color.NRGBA)
			if c.A < 128 {
				c = color.NRGBA{}
				transparent = true
			} else {
				c.A = 255
				hist[int(c.R>>3)<<10|int(c.G>>3)<<5|int(c.B>>3)]++
			}
			if len(exact) <= 256 {
				idx, ok := exact[c]
				if !ok {
					idx = uint8(len(exact))
					exact[c] = idx
					p.Palette = append(p.Palette, c)
				}
				p.SetColorIndex(x, y, idx)
			}
		}
	}
	if len(exact) <= 256 {
		return p, nil
	}
	type bin struct {
		rgb [3]int
		n   int
	}
	var bins []bin
	for i, n := range hist {
		if n > 0 {
			bins = append(bins, bin{[3]int{(i>>10)*8 + 4, (i>>5&31)*8 + 4, (i&31)*8 + 4}, int(n)})
		}
	}
	p.Palette = nil
	if transparent {
		p.Palette = append(p.Palette, color.Transparent)
	}
	var split func([]bin, int)
	split = func(a []bin, k int) {
		var low, hi = [3]int{255, 255, 255}, [3]int{}
		sum := [3]int{}
		total := 0
		for _, v := range a {
			total += v.n
			for i, c := range v.rgb {
				low[i] = min(low[i], c)
				hi[i] = max(hi[i], c)
				sum[i] += c * v.n
			}
		}
		if k == 1 || len(a) == 1 {
			p.Palette = append(p.Palette, color.RGBA{uint8(sum[0] / total), uint8(sum[1] / total), uint8(sum[2] / total), 255})
			return
		}
		axis := 0
		for i := 1; i < 3; i++ {
			if hi[i]-low[i] > hi[axis]-low[axis] {
				axis = i
			}
		}
		sort.Slice(a, func(i, j int) bool { return a[i].rgb[axis] < a[j].rgb[axis] })
		mid, n := 0, 0
		for mid < len(a)-1 && n*2 < total {
			n += a[mid].n
			mid++
		}
		split(a[:mid], k/2)
		split(a[mid:], k-k/2)
	}
	split(bins, 256-len(p.Palette))
	draw.FloydSteinberg.Draw(p, p.Bounds(), img, b.Min)
	return p, ctx.Err()
}
