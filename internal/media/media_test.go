package media

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDetectUsesSignatureOverExtension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "misleading.mp3")
	data := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != PNG || detection.Kind != KindImage {
		t.Fatalf("unexpected detection: %+v", detection)
	}
	if detection.ExtensionHint != MP3 {
		t.Fatalf("expected mp3 hint, got %s", detection.ExtensionHint)
	}
}

func TestParseFormatAliasesJPEG(t *testing.T) {
	format, err := ParseFormat(".JPEG")
	if err != nil {
		t.Fatal(err)
	}
	if format != JPG {
		t.Fatalf("got %s", format)
	}
}

func TestDetectSignatures(t *testing.T) {
	cases := map[Format][]byte{
		JPG:  {0xff, 0xd8, 0xff, 0xdb},
		PDF:  {'%', 'P', 'D', 'F', '-'},
		GIF:  {'G', 'I', 'F', '8', '9', 'a'},
		TIFF: {'I', 'I', 42, 0},
		BMP:  {'B', 'M'},
		ICO:  {0, 0, 1, 0},
		PSD:  {'8', 'B', 'P', 'S'},
		WAV:  {'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'A', 'V', 'E'},
		AVI:  {'R', 'I', 'F', 'F', 0, 0, 0, 0, 'A', 'V', 'I', ' '},
		AIFF: {'F', 'O', 'R', 'M', 0, 0, 0, 0, 'A', 'I', 'F', 'F'},
		WebP: {'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'E', 'B', 'P'},
		FLAC: {'f', 'L', 'a', 'C'},
		OGG:  {'O', 'g', 'g', 'S'},
		MP3:  {'I', 'D', '3'},
		MKV:  {0x1a, 0x45, 0xdf, 0xa3},
	}
	for want, data := range cases {
		data := data
		if len(data) < 16 {
			data = append(data, make([]byte, 16-len(data))...)
		}
		if got := detectSignature(data); got != want {
			t.Errorf("signature for %s detected as %s", want, got)
		}
	}
}

func TestDetectOOXMLKindsAndSecurityMarkers(t *testing.T) {
	tests := []struct {
		name   string
		dir    string
		format Format
	}{
		{name: "word", dir: "word/document.xml", format: DOCX},
		{name: "excel", dir: "xl/workbook.xml", format: XLSX},
		{name: "powerpoint", dir: "ppt/presentation.xml", format: PPTX},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fixture.bin")
			writeZipFixture(t, path, map[string]string{
				"[Content_Types].xml": "<Types/>",
				test.dir:              "<document/>",
			})
			detection, err := Detect(path)
			if err != nil {
				t.Fatal(err)
			}
			if detection.Format != test.format || len(detection.SecurityRisks) != 0 {
				t.Fatalf("unexpected detection: %+v", detection)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "unsafe.docx")
	writeZipFixture(t, path, map[string]string{
		"[Content_Types].xml":          "<Types/>",
		"word/document.xml":            "<document/>",
		"word/vbaProject.bin":          "macro",
		"word/_rels/document.xml.rels": officeRelationships(`<Relationship Id="rId1" Type="` + ooxmlHyperlinkType + `" TargetMode="External" Target="https://example.test"/>`),
	})
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != DOCX || len(detection.SecurityRisks) != 2 {
		t.Fatalf("expected macro and external-link risks: %+v", detection)
	}
}

func TestDetectOOXMLWithStoredSVG(t *testing.T) {
	for _, test := range []struct {
		part   string
		format Format
	}{
		{part: "word/document.xml", format: DOCX},
		{part: "xl/workbook.xml", format: XLSX},
		{part: "ppt/presentation.xml", format: PPTX},
	} {
		t.Run(string(test.format), func(t *testing.T) {
			// A misleading extension must not let embedded SVG text override ZIP magic.
			filename := filepath.Join(t.TempDir(), "office.svg")
			file, err := os.Create(filename)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			writer := zip.NewWriter(file)
			for _, part := range []struct{ name, content string }{
				{"[Content_Types].xml", "<Types/>"},
				{test.part, "<document/>"},
				{"media/image.svg", `<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`},
			} {
				entry, err := writer.CreateHeader(&zip.FileHeader{Name: part.name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := entry.Write([]byte(part.content)); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			detection, err := Detect(filename)
			if err != nil {
				t.Fatal(err)
			}
			if detection.Format != test.format || !detection.SignatureMatch || len(detection.SecurityRisks) != 0 {
				t.Fatalf("unexpected detection: %+v", detection)
			}
		})
	}
}

func TestDetectOOXMLRejectsExternalRelationshipVariants(t *testing.T) {
	tests := map[string]string{
		"whitespace around equals": officeRelationships(`<Relationship Id="rId1" Type="` + ooxmlHyperlinkType + `" Target="https://example.test" TargetMode
 =
 "External"/>`),
		"reordered single quoted": officeRelationships(`<Relationship TargetMode='External' Id='rId1' Type='` + ooxmlHyperlinkType + `' Target='https://example.test'/>`),
		"namespace prefixed":      `<r:Relationships xmlns:r="` + ooxmlRelationshipsNS + `"><r:Relationship Id="rId1" Type="` + ooxmlHyperlinkType + `" Target="https://example.test" TargetMode="External"/></r:Relationships>`,
	}
	for name, relationships := range tests {
		t.Run(name, func(t *testing.T) {
			detection, err := Detect(officeFixture(t, DOCX, relationships, "<document/>"))
			if err != nil {
				t.Fatal(err)
			}
			if detection.Format != DOCX || !slices.Contains(detection.Features, "external_links") || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "office.allow-https-hyperlinks") {
				t.Fatalf("external relationship was not rejected: %+v", detection)
			}
		})
	}
}

func TestDetectOOXMLAcceptsBenignInternalRelationships(t *testing.T) {
	path := filepath.Join(t.TempDir(), "benign.docx")
	writeZipFixture(t, path, map[string]string{
		"[Content_Types].xml": "<Types/>",
		"word/document.xml":   "<document/>",
		"word/_rels/document.xml.rels": `<pkg:Relationships xmlns:pkg="http://schemas.openxmlformats.org/package/2006/relationships">
			<pkg:Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>
			<pkg:Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" TargetMode="Internal" Target="styles.xml"/>
		</pkg:Relationships>`,
	})
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != DOCX || len(detection.SecurityRisks) != 0 || slices.Contains(detection.Features, "external_links") {
		t.Fatalf("unexpected benign relationship detection: %+v", detection)
	}
}

func TestDetectOOXMLMalformedOrAmbiguousRelationshipsFailClosed(t *testing.T) {
	tests := map[string]string{
		"mismatched close tag":  `<Relationships><Relationship Target="media/image1.png"></Relationships>`,
		"undefined entity":      `<Relationships><Relationship Target="&unknown;"/></Relationships>`,
		"multiple roots":        `<Relationships></Relationships><Relationships></Relationships>`,
		"ambiguous target mode": `<Relationships><Relationship TargetMode="Internal" targetmode="External" Target="https://example.test"/></Relationships>`,
		"unknown target mode":   `<Relationships><Relationship TargetMode="Remote" Target="https://example.test"/></Relationships>`,
	}
	for name, relationships := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "malformed.docx")
			writeZipFixture(t, path, map[string]string{
				"[Content_Types].xml":          "<Types/>",
				"word/document.xml":            "<document/>",
				"word/_rels/document.xml.rels": relationships,
			})
			if _, err := Detect(path); err == nil || !strings.Contains(err.Error(), "invalid OOXML relationship part") {
				t.Fatalf("expected fail-closed relationship error, got %v", err)
			}
		})
	}
}

func TestDetectOOXMLRelationshipInspectionIsBounded(t *testing.T) {
	tests := map[string]string{
		"oversized XML": `<Relationships>` + strings.Repeat(" ", maxRelationshipBytes) + `</Relationships>`,
		"token abuse":   officeRelationships(strings.Repeat("<!--x-->", maxRelationshipTokens)),
	}
	for name, relationships := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bounded.docx")
			writeZipFixture(t, path, map[string]string{
				"[Content_Types].xml":          "<Types/>",
				"word/document.xml":            "<document/>",
				"word/_rels/document.xml.rels": relationships,
			})
			if _, err := Detect(path); err == nil {
				t.Fatal("expected relationship inspection limit error")
			}
		})
	}
}

func TestDetectCompoundOfficeKinds(t *testing.T) {
	for name, want := range map[string]Format{"WordDocument": DOC, "Workbook": XLS, "PowerPoint Document": PPT} {
		data := append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 512)...)
		for _, value := range []rune(name) {
			pair := make([]byte, 2)
			binary.LittleEndian.PutUint16(pair, uint16(value))
			data = append(data, pair...)
		}
		if got := detectSignature(data); got != want {
			t.Errorf("compound marker %q detected as %s, want %s", name, got, want)
		}
	}
}

func TestDetectCompoundOfficeDirectoryBeyondSignatureWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.bin")
	writeCompoundFixture(t, path, "PowerPoint Document")
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != PPT || detection.Kind != KindPresentation {
		t.Fatalf("unexpected compound detection: %+v", detection)
	}
}

func TestDetectSVGRejectsExternalResourcesAndEntities(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unsafe.svg")
	content := `<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><image href="https://example.test/a.png"/></svg>`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) != 2 || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "external") {
		t.Fatalf("unexpected SVG preflight: %+v", detection)
	}
}

func TestDetectSVGRejectsScriptAndHandlerElements(t *testing.T) {
	cases := map[string]string{
		"script":          `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"script external": `<svg xmlns="http://www.w3.org/2000/svg"><script href="data:text/javascript,alert(1)"/></svg>`,
		"handler":         `<svg xmlns="http://www.w3.org/2000/svg"><handler type="text/ecmascript">alert(1)</handler></svg>`,
		"namespaced":      `<svg xmlns="http://www.w3.org/2000/svg" xmlns:ev="http://www.w3.org/2001/xml-events"><ev:handler>alert(1)</ev:handler></svg>`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "unsafe.svg")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			detection, err := Detect(path)
			if err != nil {
				t.Fatal(err)
			}
			if detection.Format != SVG || len(detection.SecurityRisks) == 0 || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "executable") {
				t.Fatalf("unexpected SVG preflight: %+v", detection)
			}
		})
	}
}

func TestDetectSVGAcceptsBenignContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "benign.svg")
	content := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="red"/></svg>`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) != 0 {
		t.Fatalf("unexpected SVG preflight: %+v", detection)
	}
}

func TestDetectSVGAcceptsWellFormedStrictXML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "well-formed.svg")
	content := `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><defs><linearGradient id="g"><stop offset="0" stop-color="#fff"/></linearGradient></defs><rect width="16" height="16" fill="url(#g)"/><text x="1" y="8">A &amp; B &#8212; ok</text></svg>`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) != 0 {
		t.Fatalf("unexpected SVG preflight: %+v", detection)
	}
}

func TestDetectSVGMalformedFailsClosed(t *testing.T) {
	cases := map[string]string{
		"mismatched close tag":  `<svg xmlns="http://www.w3.org/2000/svg"><g><rect width="1" height="1"/></svg>`,
		"undefined HTML entity": `<svg xmlns="http://www.w3.org/2000/svg"><text>&nbsp;</text></svg>`,
		"truncated tag":         `<svg xmlns="http://www.w3.org/2000/svg"><rect width="1"`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "malformed.svg")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Detect(path); err == nil {
				t.Fatalf("expected strict SVG parse failure for %s", name)
			}
		})
	}
}

func TestDetectSVGInspectionMatchesAcceptedSize(t *testing.T) {
	if maxSVGInspectionBytes != maxSVGInputBytes || maxSVGInputBytes != 64<<20 {
		t.Fatalf("SVG inspection bound %d does not match accepted bound %d", maxSVGInspectionBytes, maxSVGInputBytes)
	}
	dir := t.TempDir()
	benign := filepath.Join(dir, "large.svg")
	hostile := filepath.Join(dir, "late-script.svg")
	const pad = 17 << 20
	writePaddedSVG(t, benign, `<svg xmlns="http://www.w3.org/2000/svg"><text>`, `</text></svg>`, pad)
	writePaddedSVG(t, hostile, `<svg xmlns="http://www.w3.org/2000/svg"><text>`, `</text><script>alert(1)</script></svg>`, pad)
	detection, err := Detect(benign)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) != 0 {
		t.Fatalf("benign SVG past 16 MiB was rejected: %+v", detection)
	}
	detection, err = Detect(hostile)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) == 0 || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "executable") {
		t.Fatalf("script past 16 MiB was accepted: %+v", detection)
	}
	oversize := filepath.Join(dir, "oversize.svg")
	file, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`); err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxSVGInputBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = Detect(oversize); err == nil || !strings.Contains(err.Error(), "inspection limit") {
		t.Fatalf("SVG above the shared limit was accepted: %v", err)
	}
}

func writePaddedSVG(t *testing.T, path, head, tail string, pad int) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(head); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte{' '}, 1<<20)
	for remaining := pad; remaining > 0; {
		n := remaining
		if n > len(chunk) {
			n = len(chunk)
		}
		if _, err := file.Write(chunk[:n]); err != nil {
			t.Fatal(err)
		}
		remaining -= n
	}
	if _, err := file.WriteString(tail); err != nil {
		t.Fatal(err)
	}
}

func TestDetectSVGRejectsQuotedStyleURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quoted-style.svg")
	content := `<svg xmlns="http://www.w3.org/2000/svg"><style>.a { fill: url("https://example.test/pixel.svg"); }</style><rect width="1" height="1"/></svg>`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := Detect(path)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG || len(detection.SecurityRisks) == 0 || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "external") {
		t.Fatalf("unexpected SVG preflight: %+v", detection)
	}
}

func writeZipFixture(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, createErr := writer.Create(name)
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, writeErr := entry.Write([]byte(content)); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeCompoundFixture(t *testing.T, path, streamName string) {
	t.Helper()
	header := make([]byte, 512)
	copy(header[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	binary.LittleEndian.PutUint16(header[24:26], 0x003e)
	binary.LittleEndian.PutUint16(header[26:28], 0x0003)
	binary.LittleEndian.PutUint16(header[28:30], 0xfffe)
	binary.LittleEndian.PutUint16(header[30:32], 9)
	binary.LittleEndian.PutUint16(header[32:34], 6)
	binary.LittleEndian.PutUint32(header[44:48], 1)
	binary.LittleEndian.PutUint32(header[48:52], 1)
	binary.LittleEndian.PutUint32(header[56:60], 4096)
	binary.LittleEndian.PutUint32(header[60:64], 0xfffffffe)
	binary.LittleEndian.PutUint32(header[68:72], 0xfffffffe)
	for offset := 76; offset < 512; offset += 4 {
		binary.LittleEndian.PutUint32(header[offset:offset+4], 0xffffffff)
	}
	binary.LittleEndian.PutUint32(header[76:80], 0)
	fat := make([]byte, 512)
	for offset := 0; offset < len(fat); offset += 4 {
		binary.LittleEndian.PutUint32(fat[offset:offset+4], 0xffffffff)
	}
	binary.LittleEndian.PutUint32(fat[0:4], 0xfffffffd)
	binary.LittleEndian.PutUint32(fat[4:8], 0xfffffffe)
	directory := make([]byte, 512)
	for index, value := range []rune(streamName) {
		binary.LittleEndian.PutUint16(directory[index*2:index*2+2], uint16(value))
	}
	binary.LittleEndian.PutUint16(directory[len([]rune(streamName))*2:len([]rune(streamName))*2+2], 0)
	binary.LittleEndian.PutUint16(directory[64:66], uint16((len([]rune(streamName))+1)*2))
	directory[66] = 2
	data := append(append(header, fat...), directory...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
