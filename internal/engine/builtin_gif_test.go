package engine

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestGIFFrameBackground(t *testing.T) {
	red := color.NRGBA{R: 255, A: 255}
	green := color.NRGBA{G: 255, A: 255}
	blue := color.NRGBA{B: 255, A: 255}
	clear := color.NRGBA{}
	global := color.Palette{red, green}
	local := color.Palette{blue, red}
	for _, tc := range []struct {
		name                  string
		global, first, second color.Palette
		index                 byte
		initial, afterSecond  color.NRGBA
	}{
		{"opaque", global, global, local, 1, green, green},
		{"transparent", global, color.Palette{red, clear}, local, 1, clear, green},
		{"local transparency", global, global, color.Palette{blue, red, clear}, 1, green, clear},
		{"no global table", nil, global, local, 0, clear, clear},
		{"invalid index", global, global, local, 2, clear, clear},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each frame paints one pixel. Pixel zero never gets painted.
			g := &gif.GIF{
				Config:          image.Config{ColorModel: tc.global, Width: 4, Height: 1},
				BackgroundIndex: tc.index,
				Image: []*image.Paletted{
					image.NewPaletted(image.Rect(1, 0, 2, 1), tc.first),
					image.NewPaletted(image.Rect(2, 0, 3, 1), tc.second),
					image.NewPaletted(image.Rect(3, 0, 4, 1), global),
				},
				Delay:    []int{1, 1, 1},
				Disposal: []byte{gif.DisposalBackground, gif.DisposalBackground, gif.DisposalNone},
			}
			path := filepath.Join(t.TempDir(), "partial.gif")
			var buf bytes.Buffer
			if err := gif.EncodeAll(&buf, g); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			bg := tc.initial
			all := [][]color.NRGBA{
				{bg, red, bg, bg},
				{bg, bg, blue, bg},
				{bg, bg, tc.afterSecond, red},
			}
			for _, selection := range []int{1, 2, 0} {
				want := all
				if selection != 0 {
					want = all[selection-1 : selection]
				}
				got, err := readRaster(t.Context(), path, media.GIF, selection)
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != len(want) {
					t.Fatalf("selection %d: got %d frames, want %d", selection, len(got), len(want))
				}
				for i, row := range want {
					for x, pixel := range row {
						if c := color.NRGBAModel.Convert(got[i].At(x, 0)); c != pixel {
							t.Errorf("selection %d, frame %d, x=%d: got %v, want %v", selection, i+1, x, c, pixel)
						}
					}
				}
			}
		})
	}
}
