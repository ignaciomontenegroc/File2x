package engine

import (
	"slices"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestRoutesExcludeSemanticallyFalseConversions(t *testing.T) {
	for _, pair := range [][2]media.Format{{media.JPG, media.SVG}, {media.JPG, media.PSD}, {media.PNG, media.DOCX}, {media.PDF, media.DOCX}} {
		if route, ok := FindRoute(pair[0], pair[1]); ok {
			t.Fatalf("unexpected false route %+v", route)
		}
	}
	if _, ok := FindRoute(media.PSD, media.PNG); !ok {
		t.Fatal("missing declared PSD flatten route")
	}
}

func TestPDFJPGRouteDeclaresBothRuntimeSteps(t *testing.T) {
	route, ok := FindRoute(media.PDF, media.JPG)
	if !ok || len(route.Steps) != 2 {
		t.Fatalf("unexpected route: %+v", route)
	}
	if route.Steps[0].Engine != MuPDF || route.Steps[0].To != media.PNG || route.Steps[1].Engine != ImageMagick || route.Steps[1].To != media.JPG {
		t.Fatalf("unexpected PDF-to-JPG steps: %+v", route.Steps)
	}
	if !slices.Equal(route.RequiredEngines(), []string{MuPDF, ImageMagick}) {
		t.Fatalf("unexpected requirements: %+v", route.RequiredEngines())
	}
}

func TestEPUBRouteRequiresTrustedCalibreAndMuPDFValidation(t *testing.T) {
	route, ok := FindRoute(media.EPUB, media.PDF)
	if !ok || len(route.Steps) != 1 || route.Steps[0].Engine != Calibre {
		t.Fatalf("unexpected EPUB route: %+v", route)
	}
	if !slices.Equal(route.RequiredEngines(), []string{Calibre, MuPDF}) {
		t.Fatalf("unexpected EPUB requirements: %+v", route.RequiredEngines())
	}
	calibreCapabilities := map[media.Format]Capability{
		media.EPUB: {Format: media.EPUB, Read: true},
		media.PDF:  {Format: media.PDF, Write: true},
	}
	mupdfCapabilities := map[media.Format]Capability{media.PDF: {Format: media.PDF, Read: true}}
	usable := Inventory{Engines: []EngineInfo{
		{Name: Calibre, Available: true, Managed: true, Trust: "verified", Capabilities: calibreCapabilities},
		{Name: MuPDF, Available: true, Capabilities: mupdfCapabilities},
	}}
	if ok, reason := route.Available(usable); !ok {
		t.Fatalf("trusted usable chain was not advertised: %s", reason)
	}
	untrusted := usable
	untrusted.Engines = append([]EngineInfo(nil), usable.Engines...)
	untrusted.Engines[0].Available = false
	untrusted.Engines[0].Trust = "unknown"
	if ok, _ := route.Available(untrusted); ok {
		t.Fatal("untrusted Calibre chain was advertised")
	}
}

func TestRouteCatalogHasNoDuplicateDirectedPairs(t *testing.T) {
	seen := map[[2]media.Format]bool{}
	for _, route := range Routes() {
		key := [2]media.Format{route.From, route.To}
		if seen[key] {
			t.Fatalf("duplicate route %s -> %s", route.From, route.To)
		}
		seen[key] = true
	}
}

func TestSelectionPoliciesAreExplicit(t *testing.T) {
	pdfPNG, _ := FindRoute(media.PDF, media.PNG)
	if pdfPNG.Selection != SelectionIfMultiple {
		t.Fatalf("PDF raster route must require page selection: %+v", pdfPNG)
	}
	gifPDF, _ := FindRoute(media.GIF, media.PDF)
	if gifPDF.Selection != SelectionPreserve {
		t.Fatalf("GIF-to-PDF must preserve frames as pages: %+v", gifPDF)
	}
	psdPNG, _ := FindRoute(media.PSD, media.PNG)
	if psdPNG.Selection != SelectionComposite || len(psdPNG.Limitations) == 0 {
		t.Fatalf("PSD flatten limitation is missing: %+v", psdPNG)
	}
}

func TestAudioExtractionAndPCMRoutesUseFFmpeg(t *testing.T) {
	for _, pair := range [][2]media.Format{
		{media.MP4, media.WAV}, {media.MOV, media.WAV},
		{media.MP4, media.MP3}, {media.MOV, media.MP3},
		{media.MP3, media.WAV}, {media.WAV, media.MP3},
	} {
		route, ok := FindRoute(pair[0], pair[1])
		if !ok {
			t.Fatalf("missing route %s -> %s", pair[0], pair[1])
		}
		if len(route.Steps) != 1 || route.Steps[0].Engine != FFmpeg || route.Selection != SelectionNone {
			t.Fatalf("unexpected %s -> %s route: %+v", pair[0], pair[1], route)
		}
	}
}
