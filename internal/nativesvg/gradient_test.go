package nativesvg

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
)

const redBlueStops = `<stop offset="0" stop-color="red"/><stop offset="100%" stop-color="blue"/>`

func TestLinearGradientForwardReferenceAndScale(t *testing.T) {
	path := fixture(t, root+`viewBox="10 10 32 32">
	<g transform="translate(14 12) scale(2)" style="fill:url( '#Ramp' )">
	  <rect width="8" height="8"/>
	  <rect y="9" width="4" height="2"/>
	  <rect y="12" width="4" height="2" fill="blue"/>
	</g>
	<defs color="red">
	  <linearGradient id="Ramp" x1="25%" x2=".75">
	    <stop offset="0" stop-color="currentColor"/>
	    <stop offset=".5" stop-color="black" style="stop-color:rgb(0 100% 0)"/>
	    <stop offset="1" stop-color="blue"/>
	  </linearGradient>
	</defs></svg>`)
	w, h, err := Probe(t.Context(), path)
	if err != nil || w != 32 || h != 32 {
		t.Fatalf("probe = %d x %d, %v", w, h, err)
	}
	for _, tc := range []struct {
		dpi, width, scale int
		sample            color.RGBA
	}{
		{96, 0, 1, color.RGBA{223, 32, 0, 255}},
		{192, 0, 2, color.RGBA{239, 16, 0, 255}},
		{96, 128, 4, color.RGBA{247, 8, 0, 255}},
	} {
		img, err := Render(t.Context(), path, tc.dpi, tc.width, 0)
		if err != nil {
			t.Fatal(err)
		}
		s := tc.scale
		if img.Bounds() != image.Rect(0, 0, 32*s, 32*s) {
			t.Fatal(img.Bounds())
		}
		pixel(t, img, 3*s, 6*s, clearPixel)
		pixel(t, img, 5*s, 6*s, red)
		pixel(t, img, 8*s, 6*s, tc.sample)
		pixel(t, img, 17*s, 6*s, blue)
		pixel(t, img, 11*s, 21*s, blue)
		pixel(t, img, 5*s, 27*s, blue)
	}
}

func TestGradientStopOpacityAndCoverage(t *testing.T) {
	img := icon(t, `<linearGradient id="alpha">
	<stop stop-color="red" style="stop-opacity:100%"/>
	<stop offset="1" stop-color="blue" stop-opacity="0"/>
	</linearGradient>
	<rect x="4.5" y="2" width="16" height="6" fill="url(#alpha)" fill-opacity="50%" opacity=".5"/>
	<rect x="4.5" y="10" width="16" height="6" fill="url(#alpha)"/>
	<linearGradient id="one"><stop style="stop-color:#ff000080; stop-opacity:50%"/></linearGradient>
	<rect y="20" width="16" height="8" fill="url(#one)"/>`)
	pixel(t, img, 4, 4, color.RGBA{32, 0, 0, 32})
	pixel(t, img, 12, 4, color.RGBA{16, 0, 16, 32})
	pixel(t, img, 12, 12, color.RGBA{64, 0, 64, 128})
	pixel(t, img, 20, 12, clearPixel)
	pixel(t, img, 8, 24, color.RGBA{64, 0, 0, 64})
}

func TestRadialGradientGeometry(t *testing.T) {
	img := icon(t, `<defs><radialGradient id="g">`+redBlueStops+`</radialGradient></defs>
	<rect x="4.5" y="10.5" width="24" height="12" fill="url(#g)"/>`)
	purple := color.RGBA{128, 0, 128, 255}
	pixel(t, img, 16, 16, red)
	pixel(t, img, 22, 16, purple)
	pixel(t, img, 16, 13, purple)
	pixel(t, img, 5, 11, blue)

	img = icon(t, `<rect width="32" height="32" fill="url(#g)"/>
	<radialGradient id="g" gradientUnits="userSpaceOnUse" gradientTransform="translate(2.5 4.5) scale(2 1)"
		cx="8" cy="8" fx="4" r="8">`+redBlueStops+`</radialGradient>`)
	pixel(t, img, 10, 12, red)
	pixel(t, img, 22, 12, purple)
	pixel(t, img, 6, 12, purple)
	pixel(t, img, 1, 12, blue)
}

func TestGradientStrokeTemplatesAndDuplicateStops(t *testing.T) {
	img := icon(t, `<path d="M0 8H32" fill="none" stroke="url(#stroke)" stroke-width="4" stroke-opacity=".5"/>
	<defs xmlns:xlink="http://www.w3.org/1999/xlink">
	  <linearGradient id="stroke" href="#mid" x2="50%" gradientTransform="translate(4.5 0)"/>
	  <linearGradient id="mid" xlink:href="#base" gradientUnits="userSpaceOnUse"/>
	  <linearGradient id="base">
	    <stop offset=".5" stop-color="red"/>
	    <stop offset=".3" stop-color="blue"/>
	  </linearGradient>
	</defs>`)
	pixel(t, img, 11, 8, color.RGBA{128, 0, 0, 128})
	pixel(t, img, 12, 8, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 22, 8, color.RGBA{0, 0, 128, 128})
	pixel(t, img, 12, 10, clearPixel)
}

func TestGradientErrors(t *testing.T) {
	for _, body := range []string{
		`<rect fill="url(https://example.test/logo.svg#g)"/>`,
		`<rect fill="url(#g) red"/>`, `<rect fill="url(#)"/>`, `<rect fill="url('#g)"/>`,
		`<rect fill="url(#g)"/><linearGradient id="g"/><path id="g"/>`,
		`<linearGradient id="g"/><radialGradient id="g"/>`,
		`<linearGradient id="g" href="#g"/>`,
		`<linearGradient id="g" href="#b"/><radialGradient id="b" href="#g"/>`,
		`<linearGradient id="g" href="#missing"/>`,
		`<linearGradient id="g" href="file:///other.svg#g"/>`,
		`<linearGradient id="g" gradientUnits="bad"/>`,
		`<linearGradient id="g" gradientTransform="scale(0)"/>`,
		`<linearGradient id="g" gradientTransform="scale(1e-20)"/>`,
		`<linearGradient id="g" x2="1e999"/>`,
		`<linearGradient id="g" x1="1px"/>`,
		`<linearGradient id="g" spreadMethod="reflect"/>`,
		`<linearGradient id="g" color-interpolation="linearRGB"/>`,
		`<radialGradient id="g" r="-1"/>`,
		`<radialGradient id="g" fx="100%"/>`,
		`<radialGradient id="g" fr="10%"/>`,
		`<linearGradient id="g"><stop offset="abc"/></linearGradient>`,
		`<linearGradient id="g"><stop stop-color="url(#g)"/></linearGradient>`,
		`<linearGradient id="g"><stop stop-opacity="NaN"/></linearGradient>`,
		`<linearGradient id="g"><stop><stop/></stop></linearGradient>`,
		`<linearGradient id="g"/><rect width="2" height="4" fill="url(#g)"/>`,
	} {
		path := fixture(t, root+`>`+body+`</svg>`)
		if _, _, err := Probe(t.Context(), path); err == nil {
			t.Errorf("accepted %s", body)
		}
		if img, err := Render(t.Context(), path, 96, 0, 0); err == nil || img != nil {
			t.Errorf("rendered %s", body)
		}
	}
}

func TestGradientLimits(t *testing.T) {
	var defs, chain, total strings.Builder
	for n := 0; n <= maxGradients; n++ {
		fmt.Fprintf(&defs, `<linearGradient id="g%d"/>`, n)
	}
	for n := 0; n < maxGradientDepth; n++ {
		fmt.Fprintf(&chain, `<linearGradient id="g%d" href="#g%d"/>`, n, n+1)
	}
	fmt.Fprintf(&chain, `<linearGradient id="g%d"/>`, maxGradientDepth)
	for n := 0; n <= maxTotalStops/maxGradientStops; n++ {
		fmt.Fprintf(&total, `<linearGradient id="g%d">%s</linearGradient>`, n, strings.Repeat("<stop/>", maxGradientStops))
	}
	for _, tc := range []struct{ body, want string }{
		{defs.String(), "count limit"},
		{chain.String(), "deep"},
		{total.String(), "stop limit"},
		{`<linearGradient id="g">` + strings.Repeat("<stop/>", maxGradientStops+1) + `</linearGradient>`, "stop limit"},
	} {
		data := []byte(root + `><defs>` + tc.body + `</defs></svg>`)
		if _, err := decode(t.Context(), data, 96, 0, 0); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q, got %v", tc.want, err)
		}
	}
}
