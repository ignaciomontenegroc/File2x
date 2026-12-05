package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type SelectionPolicy string

const (
	SelectionNone       SelectionPolicy = "none"
	SelectionIfMultiple SelectionPolicy = "required_if_multiple"
	SelectionPreserve   SelectionPolicy = "preserve_all"
	SelectionComposite  SelectionPolicy = "flatten_composite"
)

type RouteStep struct {
	Engine string       `json:"engine"`
	From   media.Format `json:"from"`
	To     media.Format `json:"to"`
}

func (s RouteStep) supportsWebMMuxOnly(info EngineInfo) bool {
	return s.Engine == FFmpeg && s.To == media.WebM && info.SupportsMux(s.To)
}

type Route struct {
	From        media.Format    `json:"from"`
	To          media.Format    `json:"to"`
	Steps       []RouteStep     `json:"steps"`
	Validators  []string        `json:"validators,omitempty"`
	Selection   SelectionPolicy `json:"selection"`
	Limitations []string        `json:"limitations,omitempty"`
}

func (r Route) EngineName() string { return strings.Join(r.RequiredEngines(), "+") }

func (r Route) RequiredEngines() []string {
	seen := map[string]bool{}
	names := []string{}
	for _, step := range r.Steps {
		if step.Engine != "" && !seen[step.Engine] {
			seen[step.Engine] = true
			names = append(names, step.Engine)
		}
	}
	for _, name := range r.Validators {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func (r Route) Available(inventory Inventory) (bool, string) {
	return r.available(inventory, false)
}

func (r Route) AvailableForProbe(inventory Inventory) (bool, string) {
	return r.available(inventory, true)
}

func (r Route) available(inventory Inventory, allowWebMMuxOnly bool) (bool, string) {
	for _, step := range r.Steps {
		info, ok := inventory.Engine(step.Engine)
		if !ok || !info.Available {
			return false, fmt.Sprintf("%s is unavailable", step.Engine)
		}
		info = info.forStep(step)
		if !info.SupportsRead(step.From) {
			if step.Engine == ImageMagick && step.From == media.SVG && info.Recommendation != "" {
				return false, info.Recommendation
			}
			return false, fmt.Sprintf("%s cannot read %s", step.Engine, step.From)
		}
		if allowWebMMuxOnly && step.supportsWebMMuxOnly(info) {
			continue
		}
		if !info.SupportsWrite(step.To) {
			if step.Engine == FFmpeg && step.To == media.OGG {
				return false, "ffmpeg cannot write ogg: use a build with the Ogg muxer and a non-experimental Vorbis encoder (such as libvorbis), or choose opus if available"
			}
			return false, fmt.Sprintf("%s cannot write %s", step.Engine, step.To)
		}
	}
	for _, name := range r.Validators {
		info, ok := inventory.Engine(name)
		if !ok || !info.Available {
			return false, fmt.Sprintf("%s validator is unavailable", name)
		}
		if !info.SupportsRead(r.To) {
			return false, fmt.Sprintf("%s cannot validate %s", name, r.To)
		}
	}
	return true, ""
}

func (e EngineInfo) forStep(step RouteStep) EngineInfo {
	for _, candidate := range e.imageMagickCandidates {
		if candidate.SupportsRead(step.From) && candidate.SupportsWrite(step.To) {
			return candidate
		}
	}
	return e
}

func FindRoute(from, to media.Format) (Route, bool) {
	for _, route := range Routes() {
		if route.From == from && route.To == to {
			return route, true
		}
	}
	return Route{}, false
}

func Routes() []Route {
	routes := make([]Route, 0, 180)
	add := func(from media.Format, targets []media.Format, engineName string) {
		for _, to := range targets {
			route := Route{From: from, To: to, Steps: []RouteStep{{Engine: engineName, From: from, To: to}}, Selection: selectionPolicy(from, to)}
			if to == media.PDF {
				route.Validators = []string{MuPDF}
			}
			if from == media.PSD {
				route.Limitations = []string{"PSD is flattened from its composite image; editable layers are not preserved"}
			}
			routes = append(routes, route)
		}
	}

	// Raster routes are declared per source. No route creates vector or editable layered content.
	add(media.HEIC, []media.Format{media.HEIF, media.JPG, media.PNG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.HEIF, []media.Format{media.HEIC, media.JPG, media.PNG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.JPG, []media.Format{media.HEIC, media.HEIF, media.PNG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.PNG, []media.Format{media.HEIC, media.HEIF, media.JPG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.WebP, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.AVIF, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.AVIF, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.WebP, media.GIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.GIF, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.WebP, media.AVIF, media.TIFF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.TIFF, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.WebP, media.AVIF, media.GIF, media.BMP, media.ICO, media.PDF}, ImageMagick)
	add(media.BMP, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.ICO, media.PDF}, ImageMagick)
	add(media.ICO, []media.Format{media.HEIC, media.HEIF, media.JPG, media.PNG, media.WebP, media.AVIF, media.GIF, media.TIFF, media.BMP, media.PDF}, ImageMagick)
	add(media.PSD, []media.Format{media.JPG, media.PNG, media.WebP, media.PDF}, ImageMagick)
	add(media.SVG, []media.Format{media.JPG, media.PNG, media.WebP, media.PDF}, ImageMagick)

	// MuPDF emits PNG and SVG directly. JPG and WebP are explicit two-engine routes.
	routes = append(routes,
		Route{From: media.PDF, To: media.PNG, Steps: []RouteStep{{Engine: MuPDF, From: media.PDF, To: media.PNG}}, Selection: SelectionIfMultiple},
		Route{From: media.PDF, To: media.SVG, Steps: []RouteStep{{Engine: MuPDF, From: media.PDF, To: media.SVG}}, Selection: SelectionIfMultiple},
		Route{From: media.PDF, To: media.JPG, Steps: []RouteStep{{Engine: MuPDF, From: media.PDF, To: media.PNG}, {Engine: ImageMagick, From: media.PNG, To: media.JPG}}, Selection: SelectionIfMultiple},
		Route{From: media.PDF, To: media.WebP, Steps: []RouteStep{{Engine: MuPDF, From: media.PDF, To: media.PNG}, {Engine: ImageMagick, From: media.PNG, To: media.WebP}}, Selection: SelectionIfMultiple},
	)

	for _, from := range []media.Format{media.DOCX, media.DOC, media.XLSX, media.XLS, media.PPTX, media.PPT} {
		routes = append(routes, Route{
			From: from, To: media.PDF,
			Steps:      []RouteStep{{Engine: LibreOffice, From: from, To: media.PDF}},
			Validators: []string{MuPDF}, Selection: SelectionPreserve,
			Limitations: []string{"LibreOffice renders the complete document to PDF; editing semantics are not preserved"},
		})
	}
	routes = append(routes, Route{
		From: media.EPUB, To: media.PDF,
		Steps:      []RouteStep{{Engine: Calibre, From: media.EPUB, To: media.PDF}},
		Validators: []string{MuPDF}, Selection: SelectionPreserve,
		Limitations: []string{
			"EPUB is preflighted and rendered by a trusted Calibre build; editing semantics are not preserved",
			"Non-ASCII package paths are rejected to fail closed on Unicode normalization collisions",
			"The restricted transaction is not an OS sandbox and does not itself contain network access",
		},
	})

	add(media.MP3, []media.Format{media.WAV, media.FLAC, media.AAC, media.OGG, media.M4A, media.AIFF, media.Opus}, FFmpeg)
	add(media.WAV, []media.Format{media.MP3, media.FLAC, media.AAC, media.OGG, media.M4A, media.AIFF, media.Opus}, FFmpeg)
	add(media.FLAC, []media.Format{media.MP3, media.WAV, media.AAC, media.OGG, media.M4A, media.AIFF, media.Opus}, FFmpeg)
	add(media.AAC, []media.Format{media.MP3, media.WAV, media.FLAC, media.OGG, media.M4A, media.AIFF, media.Opus}, FFmpeg)
	add(media.OGG, []media.Format{media.MP3, media.WAV, media.FLAC, media.AAC, media.M4A, media.AIFF, media.Opus}, FFmpeg)
	add(media.M4A, []media.Format{media.MP3, media.WAV, media.FLAC, media.AAC, media.OGG, media.AIFF, media.Opus}, FFmpeg)
	add(media.AIFF, []media.Format{media.MP3, media.WAV, media.FLAC, media.AAC, media.OGG, media.M4A, media.Opus}, FFmpeg)
	add(media.Opus, []media.Format{media.MP3, media.WAV, media.FLAC, media.AAC, media.OGG, media.M4A, media.AIFF}, FFmpeg)

	add(media.MP4, []media.Format{media.MP3, media.WAV, media.MOV, media.MKV, media.WebM, media.AVI, media.MPG}, FFmpeg)
	add(media.MOV, []media.Format{media.MP3, media.WAV, media.MP4, media.MKV, media.WebM, media.AVI, media.MPG}, FFmpeg)
	add(media.MKV, []media.Format{media.MP4, media.MOV, media.WebM, media.AVI, media.MPG}, FFmpeg)
	add(media.WebM, []media.Format{media.MP4, media.MOV, media.MKV, media.AVI, media.MPG}, FFmpeg)
	add(media.AVI, []media.Format{media.MP4, media.MOV, media.MKV, media.WebM, media.MPG}, FFmpeg)
	add(media.MPG, []media.Format{media.MP4, media.MOV, media.MKV, media.WebM, media.AVI}, FFmpeg)

	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].From != routes[j].From {
			return routes[i].From < routes[j].From
		}
		return routes[i].To < routes[j].To
	})
	return routes
}

func selectionPolicy(from, to media.Format) SelectionPolicy {
	if from == media.PSD {
		return SelectionComposite
	}
	if to == media.GIF || to == media.TIFF || to == media.ICO || to == media.PDF {
		return SelectionPreserve
	}
	if from.Kind() == media.KindRaster {
		return SelectionIfMultiple
	}
	return SelectionNone
}
