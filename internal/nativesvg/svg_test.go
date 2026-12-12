package nativesvg

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, svg string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "icon.svg")
	if err := os.WriteFile(path, []byte(svg), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

const root = `<svg xmlns="http://www.w3.org/2000/svg" `

func icon(t *testing.T, body string) image.Image {
	t.Helper()
	path := fixture(t, root+`viewBox="0 0 32 32">`+body+`</svg>`)
	img, err := Render(t.Context(), path, 96, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return img
}
func pixel(t *testing.T, img image.Image, x, y int, want color.RGBA) {
	t.Helper()
	got := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
	if got != want {
		t.Errorf("pixel (%d,%d) = %v, want %v", x, y, got, want)
	}
}

var (
	red        = color.RGBA{255, 0, 0, 255}
	blue       = color.RGBA{0, 0, 255, 255}
	clearPixel = color.RGBA{}
)

func TestProbeAndRenderSize(t *testing.T) {
	path := fixture(t, root+`width="1in" height="36pt" viewBox="10 10 10 10">
    <title>Centered square</title><rect x="10" y="10" width="10" height="10" fill="red"/></svg>`)
	w, h, err := Probe(t.Context(), path)
	if err != nil || w != 96 || h != 48 {
		t.Fatalf("probe: %dx%d, %v", w, h, err)
	}
	for _, tc := range []struct{ dpi, w, h, width, height int }{
		{0, 0, 0, 144, 72}, {192, 0, 0, 192, 96}, {0, 0, 20, 40, 20}, {96, 100, 10, 20, 10}, {96, 80, 0, 80, 40},
	} {
		w, h, err := ProbeRaster(t.Context(), path, tc.dpi, tc.w, tc.h)
		if err != nil || w != tc.width || h != tc.height {
			t.Errorf("%v: raster probe returned %dx%d, %v", tc, w, h, err)
		}
		img, err := Render(t.Context(), path, tc.dpi, tc.w, tc.h)
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != image.Rect(0, 0, tc.width, tc.height) {
			t.Errorf("%v: got %v", tc, img.Bounds())
		}
		pixel(t, img, tc.width/4-1, 1, clearPixel)
		pixel(t, img, tc.width/4, 1, red)
		pixel(t, img, tc.width*3/4, 1, clearPixel)
	}
}
func TestIconFillRulesAndStyles(t *testing.T) {
	img := icon(t, `<defs><linearGradient id="unused"/></defs>
    <g transform="translate(4 4) scale(2)" color="#f00" fill="currentColor" fill-rule="evenodd">
      <path d="m0 0h12v12h-12z M3,3 9,3 9,9 3,9Z"/>
      <rect x="4" y="4" width="4" height="4" fill="red" style="fill:rgb(0 0 100% / 50%)"/>
      <circle cx="6" cy="6" r="5" visibility="hidden"/>
    </g>`)
	pixel(t, img, 2, 2, clearPixel)
	pixel(t, img, 5, 5, red)
	pixel(t, img, 10, 10, clearPixel)
	pixel(t, img, 16, 16, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 26, 26, red)
	img = icon(t, `<path fill="red" d="M0 0H32V32H0ZM4 4H28V28H4ZM8 8V24H24V8Z"/>`)
	pixel(t, img, 12, 12, red)
}
func TestShapesAndAntialias(t *testing.T) {
	img := icon(t, `<rect x="0" y="0" width="50%" height="50%" rx="6" fill="#f00"/>
    <circle cx="24" cy="8" r="7" fill="#0000ff"/>
    <ellipse cx="8" cy="24" rx="7" ry="4" fill="rgba(255,0,0,0.5)"/>
    <polygon points="16,16 32,16 16,32" fill="blue"/>`)
	pixel(t, img, 0, 0, clearPixel)
	pixel(t, img, 8, 8, red)
	pixel(t, img, 24, 8, blue)
	pixel(t, img, 8, 24, color.RGBA{128, 0, 0, 128})
	pixel(t, img, 18, 18, blue)
	pixel(t, img, 23, 24, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 31, 31, clearPixel)
}
func TestCurvesAndArcs(t *testing.T) {
	img := icon(t, `<path fill="red" d="M4 16 A12 12 0 0116 4 a12 12 0 0 1 12 12Z"/>
    <path fill="blue" d="M4 16c0 6 6 12 12 12s12-6 12-12Z"/>`)
	pixel(t, img, 16, 6, red)
	pixel(t, img, 16, 25, blue)
	pixel(t, img, 5, 5, clearPixel)
	pixel(t, img, 27, 27, clearPixel)
	img = icon(t, `<path fill="none" d="M0 16 Q8 0 16 16 T32 16" stroke="#f00" stroke-width="3"/>`)
	pixel(t, img, 8, 8, red)
	pixel(t, img, 24, 24, red)
	pixel(t, img, 24, 8, clearPixel)
}
func TestStrokeTransformsCapsAndJoins(t *testing.T) {
	img := icon(t, `<g fill="none" stroke="red" stroke-width="4">
    <line x1="4" y1="4" x2="12" y2="4" transform="scale(2 1)" stroke-linecap="round"/>
    <polyline points="6,24 6,14 16,14" stroke-linejoin="miter"/>
    <path d="M20 20h6" stroke="blue" stroke-linecap="square" transform="rotate(90 20 20)"/>
    </g>`)
	pixel(t, img, 5, 4, red)
	pixel(t, img, 3, 4, clearPixel)
	pixel(t, img, 4, 12, red)
	pixel(t, img, 6, 24, clearPixel)
	pixel(t, img, 20, 27, blue)
	pixel(t, img, 24, 20, clearPixel)
}
func TestOpacityCompositesOnce(t *testing.T) {
	img := icon(t, `<g opacity=".5"><rect width="12" height="16" fill="blue"/>
    <rect x="4" width="12" height="16" fill="red"/></g>
    <rect x="4" y="20" width="16" height="8" stroke-width="4" fill="red" stroke="blue" opacity="50%"/>`)
	pixel(t, img, 2, 2, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 6, 2, color.RGBA{128, 0, 0, 128})
	pixel(t, img, 4, 22, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 12, 24, color.RGBA{128, 0, 0, 128})
}

func TestClippedArtworkAndLinks(t *testing.T) {
	path := fixture(t, root+`width="20" height="10" viewBox="0 0 10 10" preserveAspectRatio="none">
	<a href="https://example.test/"><path d="M-10-10H20V20H-10Z M2 2V8H8V2Z" fill="#00f"/></a>
	<g display="none"><text>Hidden</text></g>
	<g transform="matrix(1 0 0 1 5 5)"><circle r="2" fill="#f00"/></g></svg>`)
	img, err := Render(t.Context(), path, 96, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	pixel(t, img, 0, 0, blue)
	pixel(t, img, 19, 9, blue)
	pixel(t, img, 5, 4, clearPixel)
	pixel(t, img, 10, 5, red)
}

func TestRasterWorkLimit(t *testing.T) {
	// A compact path can cross thousands of scan lines with each segment.
	path := fixture(t, root+`width="32" height="8192"><path d="M0 0`+strings.Repeat("L32 8192 0 0", 1500)+`"/></svg>`)
	img, err := Render(t.Context(), path, 96, 0, 0)
	if img != nil || err == nil || !strings.Contains(err.Error(), "work limit") {
		t.Fatalf("expected work limit, got %T, %v", img, err)
	}
}
func TestUnsupportedFeatures(t *testing.T) {
	for _, body := range []string{
		`<text>Hello</text>`, `<image href="file.png"/>`, `<use href="#x"/>`,
		`<rect width="5" height="5" fill="url(#gradient)"/>`,
		`<g clip-path="url(#mask)"/>`, `<path stroke-dasharray="1 2"/>`,
		`<defs><style>rect{fill:red}</style></defs><rect width="1" height="1"/>`,
	} {
		path := fixture(t, root+`>`+body+`</svg>`)
		if _, _, err := Probe(t.Context(), path); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", body, err)
		}
	}
}
func TestMalformedAndLimits(t *testing.T) {
	for _, svg := range []string{
		"", root + `>`, root + `width="1" width="1"/>`, root + `viewBox="0 0 0 1"/>`,
		root + `width="8192" height="8192"/>`, root + `><circle r="-2"/></svg>`,
		root + `><path d="M0 0C1 2 3"/></svg>`, root + `><path d="M0 0A5 5 0 2 1 4 4"/></svg>`,
		root + `><path d="M0 0 z 1 2"/></svg>`, root + `><path d="M0 0h1e9999"/></svg>`,
		root + `><rect transform="scale(1e6) scale(2)"/></svg>`,
		root + `><rect fill="#xxf"/></svg>`, root + `><polyline points="1,2,3"/></svg>`,
		root + `>` + strings.Repeat("<g>", maxDepth) + strings.Repeat("</g>", maxDepth) + `</svg>`,
		root + `><path d="M0 0` + strings.Repeat("h1", 20000) + `"/></svg>`,
		root + `>` + strings.Repeat(`<circle r="900000"/>`, 64) + `</svg>`,
	} {
		if _, _, err := Probe(t.Context(), fixture(t, svg)); err == nil {
			t.Errorf("accepted %.80q", svg)
		}
	}
	path := fixture(t, root+`/>`)
	for _, opts := range [][3]int{{-1, 0, 0}, {1201, 0, 0}, {96, -1, 0}, {96, 9000, 0}} {
		if _, err := Render(t.Context(), path, opts[0], opts[1], opts[2]); err == nil {
			t.Errorf("accepted %v", opts)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Render(ctx, path, 0, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := Probe(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
