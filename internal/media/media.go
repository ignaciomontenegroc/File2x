package media

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

type Kind string
type Format string

const (
	KindUnknown      Kind = "unknown"
	KindRaster       Kind = "image" // Preserve the v0.1 JSON value while naming the taxonomy precisely.
	KindImage             = KindRaster
	KindVector       Kind = "vector"
	KindDocument     Kind = "document"
	KindSpreadsheet  Kind = "spreadsheet"
	KindPresentation Kind = "presentation"
	KindAudio        Kind = "audio"
	KindVideo        Kind = "video"
)

const (
	HEIC Format = "heic"
	HEIF Format = "heif"
	JPG  Format = "jpg"
	PNG  Format = "png"
	WebP Format = "webp"
	AVIF Format = "avif"
	GIF  Format = "gif"
	TIFF Format = "tiff"
	BMP  Format = "bmp"
	ICO  Format = "ico"
	PSD  Format = "psd"
	SVG  Format = "svg"
	PDF  Format = "pdf"
	DOCX Format = "docx"
	DOC  Format = "doc"
	XLSX Format = "xlsx"
	XLS  Format = "xls"
	PPTX Format = "pptx"
	PPT  Format = "ppt"
	EPUB Format = "epub"
	MP3  Format = "mp3"
	WAV  Format = "wav"
	FLAC Format = "flac"
	AAC  Format = "aac"
	OGG  Format = "ogg"
	M4A  Format = "m4a"
	AIFF Format = "aiff"
	Opus Format = "opus"
	MP4  Format = "mp4"
	MOV  Format = "mov"
	MKV  Format = "mkv"
	WebM Format = "webm"
	AVI  Format = "avi"
	MPG  Format = "mpg"
)

var kindByFormat = map[Format]Kind{
	HEIC: KindRaster, HEIF: KindRaster, JPG: KindRaster, PNG: KindRaster, WebP: KindRaster,
	AVIF: KindRaster, GIF: KindRaster, TIFF: KindRaster, BMP: KindRaster, ICO: KindRaster, PSD: KindRaster,
	SVG: KindVector,
	PDF: KindDocument, DOCX: KindDocument, DOC: KindDocument, EPUB: KindDocument,
	XLSX: KindSpreadsheet, XLS: KindSpreadsheet,
	PPTX: KindPresentation, PPT: KindPresentation,
	MP3: KindAudio, WAV: KindAudio, FLAC: KindAudio, AAC: KindAudio, OGG: KindAudio,
	M4A: KindAudio, AIFF: KindAudio, Opus: KindAudio,
	MP4: KindVideo, MOV: KindVideo, MKV: KindVideo, WebM: KindVideo, AVI: KindVideo, MPG: KindVideo,
}

func ParseFormat(value string) (Format, error) {
	value = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(value), "."))
	switch value {
	case "jpeg", "jpe":
		value = "jpg"
	case "tif":
		value = "tiff"
	case "aif", "aifc":
		value = "aiff"
	case "mpeg", "mpe":
		value = "mpg"
	}
	f := Format(value)
	if _, ok := kindByFormat[f]; !ok {
		return "", fmt.Errorf("unknown format %q", value)
	}
	return f, nil
}

func (f Format) Kind() Kind { return kindByFormat[f] }

func AllFormats() []Format {
	return []Format{
		HEIC, HEIF, JPG, PNG, WebP, AVIF, GIF, TIFF, BMP, ICO, PSD, SVG,
		PDF, DOCX, DOC, XLSX, XLS, PPTX, PPT, EPUB,
		MP3, WAV, FLAC, AAC, OGG, M4A, AIFF, Opus,
		MP4, MOV, MKV, WebM, AVI, MPG,
	}
}

type Detection struct {
	Format         Format   `json:"format"`
	Kind           Kind     `json:"kind"`
	ExtensionHint  Format   `json:"extension_hint,omitempty"`
	SignatureMatch bool     `json:"signature_match"`
	Features       []string `json:"features,omitempty"`
	SecurityRisks  []string `json:"security_risks,omitempty"`
	Rejection      string   `json:"rejection,omitempty"`
}

type DetectOptions struct {
	EPUB   EPUBPreflightOptions
	Office OfficeLinkPolicy
	SVG    OfficeLinkPolicy
}

const (
	maxSignatureBytes     = 1 << 20
	maxOOXMLEntries       = 10_000
	maxOOXMLExpandedBytes = 1 << 30
	maxRelationshipBytes  = 1 << 20
	maxRelationshipDepth  = 16
	maxRelationshipTokens = 100_000
	// Accepted and inspected sizes are the same bound. A larger file is
	// rejected instead of being scanned only in part.
	maxSVGBytes           = 64 << 20
	maxSVGInspectionBytes = maxSVGBytes
	maxSVGInputBytes      = maxSVGBytes
)

func Detect(path string) (Detection, error) {
	return DetectWithOptions(path, DetectOptions{})
}

func DetectWithOptions(path string, options DetectOptions) (Detection, error) {
	hint, _ := ParseFormat(filepath.Ext(path))
	f, err := os.Open(path)
	if err != nil {
		return Detection{}, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxSignatureBytes))
	if err != nil {
		return Detection{}, err
	}
	format := detectSignature(buf)
	features := []string(nil)
	risks := []string(nil)
	if len(buf) >= 8 && bytes.Equal(buf[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
		format, features, risks, err = detectCompoundDocument(path)
		if err != nil {
			return Detection{}, err
		}
	}
	rejection := ""
	if format == "" && len(buf) >= 4 && bytes.Equal(buf[:4], []byte{'P', 'K', 3, 4}) {
		if info, epubErr := PreflightEPUBWithOptions(path, options.EPUB); epubErr == nil {
			format = EPUB
			features = []string{fmt.Sprintf("rootfile=%s", info.Rootfile), fmt.Sprintf("entries=%d", info.Entries)}
			if info.ExternalHyperlinks > 0 {
				features = append(features, fmt.Sprintf("external_hyperlinks=%d", info.ExternalHyperlinks))
			}
		} else if hint == EPUB || LooksLikeEPUB(path) {
			format = EPUB
			risks = []string{epubErr.Error()}
			rejection = string(EPUBErrorCodeOf(epubErr))
		} else {
			format, features, risks, err = detectOOXML(path, options.Office)
			if err != nil {
				return Detection{}, err
			}
		}
	} else if format == "" && hint == EPUB {
		format = EPUB
		risks = []string{"EPUB input is not a ZIP container"}
		rejection = string(EPUBUnsupported)
	}
	if format == SVG {
		features, risks, err = inspectSVGWithOptions(path, &options.SVG)
		if err != nil {
			return Detection{}, err
		}
	}
	return Detection{
		Format: format, Kind: format.Kind(), ExtensionHint: hint, SignatureMatch: format != "" && rejection == "",
		Features: features, SecurityRisks: risks, Rejection: rejection,
	}, nil
}

func detectSignature(b []byte) Format {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return PNG
	case len(b) >= 5 && string(b[:5]) == "%PDF-":
		return PDF
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return GIF
	case len(b) >= 4 && (bytes.Equal(b[:4], []byte{'I', 'I', 42, 0}) || bytes.Equal(b[:4], []byte{'M', 'M', 0, 42})):
		return TIFF
	case len(b) >= 2 && string(b[:2]) == "BM":
		return BMP
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0, 0, 1, 0}):
		return ICO
	case len(b) >= 4 && string(b[:4]) == "8BPS":
		return PSD
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{'P', 'K', 3, 4}):
		// Inspect the ZIP container before considering SVG text in its entries.
		return ""
	case len(b) >= 3 && bytes.Equal(b[:3], []byte{0xff, 0xd8, 0xff}):
		return JPG
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return WebP
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return WAV
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "AVI ":
		return AVI
	case len(b) >= 12 && string(b[:4]) == "FORM" && (string(b[8:12]) == "AIFF" || string(b[8:12]) == "AIFC"):
		return AIFF
	case len(b) >= 4 && string(b[:4]) == "fLaC":
		return FLAC
	case len(b) >= 4 && string(b[:4]) == "OggS" && bytes.Contains(b, []byte("OpusHead")):
		return Opus
	case len(b) >= 4 && string(b[:4]) == "OggS":
		return OGG
	case len(b) >= 3 && string(b[:3]) == "ID3":
		if format, ok := audioFormatAfterID3(b); ok {
			return format
		}
		return MP3
	case len(b) >= 2 && b[0] == 0xff && b[1]&0xf6 == 0xf0:
		return AAC
	case len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0:
		return MP3
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		if webmDocType(b[4:]) {
			return WebM
		}
		return MKV
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0xd0, 0xcf, 0x11, 0xe0}):
		return detectCompoundFormat(b)
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0x00, 0x00, 0x01, 0xba}):
		return MPG
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		return detectISOBrand(b)
	case looksLikeSVG(b):
		return SVG
	default:
		return ""
	}
}

func looksLikeSVG(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	prefix := bytes.ToLower(bytes.TrimSpace(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})))
	if len(prefix) > 4096 {
		prefix = prefix[:4096]
	}
	return bytes.HasPrefix(prefix, []byte("<svg")) || bytes.Contains(prefix, []byte("<svg ")) || bytes.Contains(prefix, []byte("<svg>"))
}

// Only DocType in the EBML header identifies WebM. A codec tag, title or
// arbitrary frame payload can contain the word "webm" in a Matroska file.
func webmDocType(b []byte) bool {
	size, n := ebmlNumber(b, false)
	if n == 0 || size > uint64(len(b)-n) {
		return false
	}
	b = b[n : n+int(size)]
	for len(b) != 0 {
		id, n := ebmlNumber(b, true)
		if n == 0 || n > 4 {
			return false
		}
		b = b[n:]
		size, n := ebmlNumber(b, false)
		if n == 0 || size > uint64(len(b)-n) {
			return false
		}
		b = b[n:]
		if id == 0x4282 {
			return string(bytes.TrimRight(b[:int(size)], "\x00")) == "webm"
		}
		b = b[int(size):]
	}
	return false
}

func ebmlNumber(b []byte, id bool) (uint64, int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	mask, n := byte(0x80), 1
	for b[0]&mask == 0 {
		mask >>= 1
		n++
	}
	if n > len(b) {
		return 0, 0
	}
	v := b[0]
	if !id {
		v &^= mask
	}
	value := uint64(v)
	for _, next := range b[1:n] {
		value = value<<8 | uint64(next)
	}
	return value, n
}

func detectISOBrand(b []byte) Format {
	// Read the major brand and aligned compatible brands in ftyp only.
	// Neither the numeric minor version nor following boxes are brands.
	end := uint64(binary.BigEndian.Uint32(b))
	start := 8
	if end == 1 {
		if len(b) < 16 {
			return ""
		}
		end = binary.BigEndian.Uint64(b[8:])
		start = 16
	} else if end == 0 {
		end = uint64(len(b))
	}
	if end < uint64(start+8) || end > uint64(len(b)) || end%4 != 0 {
		return ""
	}
	best := MP4
	for i := start; i < int(end); i += 4 {
		if i == start+4 {
			continue
		}
		switch string(b[i : i+4]) {
		case "avif", "avis":
			return AVIF
		case "heic", "heix", "hevc", "hevx":
			best = HEIC
		case "mif1", "msf1":
			if best != HEIC {
				best = HEIF
			}
		case "M4A ", "M4B ", "M4P ":
			if best == MP4 || best == MOV {
				best = M4A
			}
		case "qt  ":
			if best == MP4 {
				best = MOV
			}
		}
	}
	return best
}

func readZipEntry(entry *zip.File, limit int64) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	content, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("entry %q exceeds %d bytes while reading", entry.Name, limit)
	}
	return content, nil
}

func detectCompoundFormat(b []byte) Format {
	lower := strings.ToLower(compoundText(b))
	switch {
	case strings.Contains(lower, "powerpoint document"):
		return PPT
	case strings.Contains(lower, "worddocument"):
		return DOC
	case strings.Contains(lower, "workbook") || strings.Contains(lower, "book"):
		return XLS
	default:
		return ""
	}
}

func inspectCompoundDocument(b []byte) ([]string, []string) {
	lower := strings.ToLower(compoundText(b))
	features, risks := []string{}, []string{}
	if strings.Contains(lower, "_vba_project") || strings.Contains(lower, "vbaproject") || strings.Contains(lower, "macros") {
		features = append(features, "macros")
		risks = append(risks, "embedded macros are not accepted")
	}
	if strings.Contains(lower, "externallink") || strings.Contains(lower, "linkinfo") || strings.Contains(lower, "moniker") {
		features = appendUnique(features, "external_links")
		risks = appendUnique(risks, "legacy Office external links are not accepted; passive hyperlink permissions apply only to OOXML DOCX/XLSX/PPTX relationships")
	}
	return features, risks
}

func detectCompoundDocument(path string) (Format, []string, []string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", nil, nil, err
	}
	defer file.Close()
	header := make([]byte, 512)
	if _, err := io.ReadFull(file, header); err != nil {
		return "", nil, nil, fmt.Errorf("truncated compound document header: %w", err)
	}
	if !bytes.Equal(header[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) || binary.LittleEndian.Uint16(header[28:30]) != 0xfffe {
		return "", nil, nil, fmt.Errorf("invalid compound document header")
	}
	sectorShift := binary.LittleEndian.Uint16(header[30:32])
	if sectorShift != 9 && sectorShift != 12 {
		return "", nil, nil, fmt.Errorf("unsupported compound document sector shift %d", sectorShift)
	}
	sectorSize := int64(1) << sectorShift
	fatCount := binary.LittleEndian.Uint32(header[44:48])
	if fatCount == 0 || fatCount > 109 {
		return "", nil, nil, fmt.Errorf("compound document FAT count %d exceeds the bounded detector", fatCount)
	}
	fat := make([]uint32, 0, int(fatCount)*(int(sectorSize)/4))
	sector := make([]byte, sectorSize)
	for index := uint32(0); index < fatCount; index++ {
		fatSector := binary.LittleEndian.Uint32(header[76+index*4 : 80+index*4])
		if fatSector >= 0xfffffffa {
			return "", nil, nil, fmt.Errorf("compound document has an invalid FAT sector")
		}
		if _, err := file.ReadAt(sector, compoundSectorOffset(fatSector, sectorSize)); err != nil {
			return "", nil, nil, fmt.Errorf("cannot read compound document FAT: %w", err)
		}
		for offset := 0; offset+4 <= len(sector); offset += 4 {
			fat = append(fat, binary.LittleEndian.Uint32(sector[offset:offset+4]))
		}
	}
	directorySector := binary.LittleEndian.Uint32(header[48:52])
	visited := map[uint32]bool{}
	names := strings.Builder{}
	for count := 0; count < 4096 && directorySector != 0xfffffffe; count++ {
		if directorySector >= 0xfffffffa || visited[directorySector] || int(directorySector) >= len(fat) {
			return "", nil, nil, fmt.Errorf("compound document directory chain is invalid")
		}
		visited[directorySector] = true
		if _, err := file.ReadAt(sector, compoundSectorOffset(directorySector, sectorSize)); err != nil {
			return "", nil, nil, fmt.Errorf("cannot read compound document directory: %w", err)
		}
		for offset := 0; offset+128 <= len(sector); offset += 128 {
			entry := sector[offset : offset+128]
			nameBytes := int(binary.LittleEndian.Uint16(entry[64:66]))
			if nameBytes < 2 || nameBytes > 64 || nameBytes%2 != 0 {
				continue
			}
			values := make([]uint16, 0, nameBytes/2-1)
			for nameOffset := 0; nameOffset+1 < nameBytes-2; nameOffset += 2 {
				values = append(values, binary.LittleEndian.Uint16(entry[nameOffset:nameOffset+2]))
			}
			names.WriteString(string(utf16.Decode(values)))
			names.WriteByte('\n')
		}
		directorySector = fat[directorySector]
	}
	if len(visited) == 4096 && directorySector != 0xfffffffe {
		return "", nil, nil, fmt.Errorf("compound document directory chain exceeds the inspection limit")
	}
	text := names.String()
	format := detectCompoundFormat([]byte(text))
	features, risks := inspectCompoundDocument([]byte(text))
	return format, features, risks, nil
}

func compoundSectorOffset(sector uint32, sectorSize int64) int64 {
	return (int64(sector) + 1) * sectorSize
}

func compoundText(b []byte) string {
	values := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		values = append(values, binary.LittleEndian.Uint16(b[i:i+2]))
	}
	return string(utf16.Decode(values)) + "\n" + string(b)
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
