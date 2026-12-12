package imageorient

import (
	"context"
	"image"
	"image/color"
)

// Apply returns src unchanged for identity or unknown orientations. Otherwise
// it returns a zero-origin image, swapping dimensions for orientations 5–8.
// The caller must check decoded image dimensions before calling Apply.
func Apply(ctx context.Context, src image.Image, orientation int) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if orientation < 2 || orientation > 8 {
		return src, nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	bounds := image.Rect(0, 0, w, h)
	// Native accessors preserve straight alpha (even hidden RGB) and avoid
	// allocating an interface value for each pixel on common decoder paths.
	switch s := src.(type) {
	case *image.NRGBA:
		d := image.NewNRGBA(bounds)
		return transform(ctx, b, orientation, d, s.NRGBAAt, d.SetNRGBA)
	case *image.NRGBA64:
		d := image.NewNRGBA64(bounds)
		return transform(ctx, b, orientation, d, s.NRGBA64At, d.SetNRGBA64)
	case *image.RGBA:
		d := image.NewRGBA(bounds)
		return transform(ctx, b, orientation, d, s.RGBAAt, d.SetRGBA)
	case *image.Gray:
		d := image.NewGray(bounds)
		return transform(ctx, b, orientation, d, s.GrayAt, d.SetGray)
	case *image.Gray16:
		d := image.NewGray16(bounds)
		return transform(ctx, b, orientation, d, s.Gray16At, d.SetGray16)
	case *image.Paletted:
		d := image.NewPaletted(bounds, s.Palette)
		return transform(ctx, b, orientation, d, s.ColorIndexAt, d.SetColorIndex)
	case *image.YCbCr:
		d := image.NewRGBA(bounds)
		return transform(ctx, b, orientation, d, s.RGBA64At, d.SetRGBA64)
	}
	switch src.ColorModel() {
	case color.NRGBAModel:
		d := image.NewNRGBA(bounds)
		return transform(ctx, b, orientation, d, src.At, d.Set)
	case color.NRGBA64Model:
		d := image.NewNRGBA64(bounds)
		return transform(ctx, b, orientation, d, src.At, d.Set)
	}
	d := image.NewRGBA64(bounds)
	if s, ok := src.(image.RGBA64Image); ok {
		return transform(ctx, b, orientation, d, s.RGBA64At, d.SetRGBA64)
	}
	return transform(ctx, b, orientation, d, src.At, d.Set)
}

func transform[T any](ctx context.Context, b image.Rectangle, o int, dst image.Image, get func(int, int) T, set func(int, int, T)) (image.Image, error) {
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x%4096 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			u, v := x, y
			if o == 2 || o == 3 || o == 7 || o == 8 {
				u = w - 1 - x
			}
			if o == 3 || o == 4 || o == 6 || o == 7 {
				v = h - 1 - y
			}
			if o >= 5 {
				u, v = v, u
			}
			set(u, v, get(b.Min.X+x, b.Min.Y+y))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return dst, nil
}
