package media

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type testEPUBEntry struct {
	name    string
	content []byte
	method  uint16
	mode    os.FileMode
}

func TestEPUBGranularHyperlinkSchemesOverrideLegacyAggregate(t *testing.T) {
	for _, scheme := range []string{"http", "https", "mailto"} {
		for _, allowed := range []string{"", "http", "https", "mailto"} {
			t.Run(scheme+"/"+allowed, func(t *testing.T) {
				target := scheme + "://example.test/link"
				if scheme == "mailto" {
					target = "mailto:reader@example.test"
				}
				filePath := filepath.Join(t.TempDir(), "links.epub")
				writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="` + target + `">Link</a></body></html>`), method: zip.Deflate}})
				policy := &OfficeLinkPolicy{AllowHTTP: allowed == "http", AllowHTTPS: allowed == "https", AllowMailto: allowed == "mailto"}
				info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true, Hyperlinks: policy})
				if scheme == allowed {
					if err != nil || info.ExternalHyperlinks != 1 {
						t.Fatalf("explicit permission rejected: %+v %v", info, err)
					}
				} else if err == nil || EPUBErrorCodeOf(err) != EPUBUnsafe || !strings.Contains(err.Error(), "epub.allow-"+scheme+"-hyperlinks") {
					t.Fatalf("scheme permission not enforced precisely: %v", err)
				}
			})
		}
	}
}

func TestEPUBGranularMetadataLinkSchemes(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		filePath := filepath.Join(t.TempDir(), "metadata.epub")
		writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(validTestOPF("", `<link href="`+scheme+`://example.test/a11y" rel="dcterms:conformsTo"/>`)), method: zip.Deflate}})
		for _, policy := range []OfficeLinkPolicy{{AllowHTTP: true}, {AllowHTTPS: true}, {AllowMailto: true}} {
			info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{Hyperlinks: &policy})
			allowed := scheme == "http" && policy.AllowHTTP || scheme == "https" && policy.AllowHTTPS
			if (err == nil) != allowed || allowed && info.ExternalHyperlinks != 1 {
				t.Fatalf("metadata permission mismatch %s %+v: %+v %v", scheme, policy, info, err)
			}
		}
	}
}

func TestEPUBGranularPermissionsRejectUnsafeTargetsAndResources(t *testing.T) {
	for _, body := range []string{
		`<a href="mailto:reader@example.test?">Link</a>`,
		`<a href="mailto:reader@example.test#">Link</a>`,
		`<a href="https://user:pass@example.test/x">Link</a>`,
		`<a href="https://example.test/%0a">Link</a>`,
		`<a href=" https://example.test/x">Link</a>`,
		`<a href="//example.test/x">Link</a>`,
		`<a href="file:///secret">Link</a>`,
		`<img src="https://example.test/image.png"/>`,
		`<style>@import "https://example.test/style";</style>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><a href="https://example.test/x"/></svg>`,
	} {
		t.Run(body, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "unsafe.epub")
			writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body>` + body + `</body></html>`), method: zip.Deflate}})
			_, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{Hyperlinks: &OfficeLinkPolicy{AllowHTTP: true, AllowHTTPS: true, AllowMailto: true}})
			if err == nil || EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("unsafe EPUB accepted: %v", err)
			}
		})
	}
}

func TestDetectAndPreflightValidEPUB(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "book.epub")
	writeTestEPUB(t, filePath, nil)
	detection, err := Detect(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != EPUB || detection.Kind != KindDocument || !detection.SignatureMatch || len(detection.SecurityRisks) != 0 {
		t.Fatalf("unexpected EPUB detection: %+v", detection)
	}
	info, err := PreflightEPUB(filePath)
	if err != nil || info.Rootfile != "OEBPS/content.opf" || info.Entries != 4 {
		t.Fatalf("unexpected EPUB preflight: info=%+v err=%v", info, err)
	}
}

func TestEPUBPreflightRejectsUnsafePathsLinksAndCollisions(t *testing.T) {
	tests := []struct {
		name  string
		extra []testEPUBEntry
	}{
		{name: "traversal", extra: []testEPUBEntry{{name: "../escape", content: []byte("x"), method: zip.Store}}},
		{name: "absolute", extra: []testEPUBEntry{{name: "/escape", content: []byte("x"), method: zip.Store}}},
		{name: "drive", extra: []testEPUBEntry{{name: "C:/escape", content: []byte("x"), method: zip.Store}}},
		{name: "reserved", extra: []testEPUBEntry{{name: "OEBPS/CON.txt", content: []byte("x"), method: zip.Store}}},
		{name: "case collision", extra: []testEPUBEntry{{name: "OEBPS/Chapter.xhtml", content: []byte("x"), method: zip.Store}}},
		{name: "unicode collision fail closed", extra: []testEPUBEntry{{name: "OEBPS/caf\u00e9.xhtml", content: []byte("x"), method: zip.Store}}},
		{name: "symlink", extra: []testEPUBEntry{{name: "OEBPS/link", content: []byte("chapter.xhtml"), method: zip.Store, mode: os.ModeSymlink | 0o777}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "unsafe.epub")
			writeTestEPUB(t, filePath, test.extra)
			_, err := PreflightEPUB(filePath)
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("expected unsafe EPUB, got %v", err)
			}
		})
	}
}

func TestEPUBPreflightRejectsBombAndBounds(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "bomb.epub")
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/bomb.bin", content: make([]byte, 2<<20), method: zip.Deflate}})
	_, err := PreflightEPUB(filePath)
	if EPUBErrorCodeOf(err) != EPUBLimit || !strings.Contains(err.Error(), "compression ratio") {
		t.Fatalf("expected compression-ratio limit, got %v", err)
	}
}

func TestEPUBPreflightEnforcesStructuralLimits(t *testing.T) {
	t.Run("input size", func(t *testing.T) {
		filePath := filepath.Join(t.TempDir(), "large.epub")
		file, err := os.Create(filePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(MaxEPUBInputBytes + 1); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := PreflightEPUB(filePath); EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected input-size limit, got %v", err)
		}
	})
	t.Run("entry count", func(t *testing.T) {
		entries := defaultTestEPUBEntries()
		for index := len(entries); index <= MaxEPUBEntries; index++ {
			entries = append(entries, testEPUBEntry{name: fmt.Sprintf("OEBPS/padding/%04d", index), method: zip.Store})
		}
		filePath := filepath.Join(t.TempDir(), "entries.epub")
		writeRawEPUB(t, filePath, entries)
		_, err := PreflightEPUB(filePath)
		if EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected entry-count limit, got %v", err)
		}
	})
	t.Run("entry size", func(t *testing.T) {
		_, _, err := validateEPUBEntries([]*zip.File{{FileHeader: zip.FileHeader{Name: "large", UncompressedSize64: MaxEPUBEntryBytes + 1, CompressedSize64: MaxEPUBEntryBytes + 1}}})
		if EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected entry-size limit, got %v", err)
		}
	})
	t.Run("total expansion", func(t *testing.T) {
		files := make([]*zip.File, 9)
		for index := range files {
			files[index] = &zip.File{FileHeader: zip.FileHeader{Name: fmt.Sprintf("entry-%d", index), UncompressedSize64: MaxEPUBEntryBytes, CompressedSize64: MaxEPUBEntryBytes}}
		}
		_, _, err := validateEPUBEntries(files)
		if EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected total-expansion limit, got %v", err)
		}
	})
	t.Run("path length", func(t *testing.T) {
		if err := validateEPUBName(strings.Repeat("a", maxEPUBNameBytes+1)); EPUBErrorCodeOf(err) != EPUBUnsafe {
			t.Fatalf("expected path-name limit, got %v", err)
		}
	})
	t.Run("ZIP encryption", func(t *testing.T) {
		_, _, err := validateEPUBEntries([]*zip.File{{FileHeader: zip.FileHeader{Name: "encrypted", Flags: 1}}})
		if EPUBErrorCodeOf(err) != EPUBDRM {
			t.Fatalf("expected encrypted-entry rejection, got %v", err)
		}
	})
	t.Run("reparse point", func(t *testing.T) {
		_, _, err := validateEPUBEntries([]*zip.File{{FileHeader: zip.FileHeader{Name: "reparse", ExternalAttrs: 0x400}}})
		if EPUBErrorCodeOf(err) != EPUBUnsafe {
			t.Fatalf("expected reparse-point rejection, got %v", err)
		}
	})
	t.Run("XML depth", func(t *testing.T) {
		xmlData := []byte(strings.Repeat("<x>", maxEPUBXMLDepth+1) + strings.Repeat("</x>", maxEPUBXMLDepth+1))
		if err := scanBoundedXML(xmlData, maxEPUBXMLDepth, maxEPUBXMLTextBytes, nil); EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected XML depth limit, got %v", err)
		}
	})
	t.Run("XML text", func(t *testing.T) {
		xmlData := []byte("<x>" + strings.Repeat("a", maxEPUBXMLTextBytes+1) + "</x>")
		if err := scanBoundedXML(xmlData, maxEPUBXMLDepth, maxEPUBXMLTextBytes, nil); EPUBErrorCodeOf(err) != EPUBLimit {
			t.Fatalf("expected XML text limit, got %v", err)
		}
	})
}

func TestEPUBPreflightRejectsMalformedXMLRemoteReferencesAndDRM(t *testing.T) {
	container := `<?xml version="1.0"?><container><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>`
	remoteChapter := `<?xml version="1.0"?><html><body><img src="https://attacker.invalid/pixel"/></body></html>`
	outOfPackage := `<?xml version="1.0"?><html><body><img src="../../../outside"/></body></html>`
	srcsetChapter := `<?xml version="1.0"?><html><body><img srcset="https://attacker.invalid/a 1x"/></body></html>`
	baseChapter := `<?xml version="1.0"?><html><head><base href="https://attacker.invalid/"/></head><body/></html>`
	remoteOPF := validTestOPF("", `<link rel="record" href="https://attacker.invalid/metadata"/>`)
	tests := []struct {
		name string
		mods []testEPUBEntry
		code EPUBErrorCode
	}{
		{name: "malformed XML", mods: []testEPUBEntry{{name: "META-INF/container.xml", content: []byte(container), method: zip.Deflate}}, code: EPUBUnsupported},
		{name: "remote URL", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(remoteChapter), method: zip.Deflate}}, code: EPUBUnsafe},
		{name: "out of package", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(outOfPackage), method: zip.Deflate}}, code: EPUBUnsafe},
		{name: "srcset URL", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(srcsetChapter), method: zip.Deflate}}, code: EPUBUnsafe},
		{name: "base URL", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(baseChapter), method: zip.Deflate}}, code: EPUBUnsafe},
		{name: "OPF link", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(remoteOPF), method: zip.Deflate}}, code: EPUBUnsafe},
		{name: "DRM", mods: []testEPUBEntry{{name: "META-INF/encryption.xml", content: []byte("<encryption/>"), method: zip.Deflate}}, code: EPUBDRM},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "unsafe.epub")
			writeTestEPUB(t, filePath, test.mods)
			_, err := PreflightEPUB(filePath)
			if EPUBErrorCodeOf(err) != test.code {
				t.Fatalf("expected %s, got %v", test.code, err)
			}
		})
	}
}

func TestEPUBExternalHyperlinksAreDefaultDeniedAndNarrowlyOptIn(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "links.epub")
	chapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><a href="http://example.test/a?x=1#part">HTTP</a><a href="https://example.test/b">HTTPS</a></body></html>`
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate}})

	if _, err := PreflightEPUB(filePath); EPUBErrorCodeOf(err) != EPUBUnsafe {
		t.Fatalf("default preflight accepted external hyperlinks: %v", err)
	}
	defaultDetection, err := Detect(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if defaultDetection.SignatureMatch || defaultDetection.Rejection != string(EPUBUnsafe) {
		t.Fatalf("default detection accepted external hyperlinks: %+v", defaultDetection)
	}
	info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 2 {
		t.Fatalf("external hyperlink count = %d, want 2", info.ExternalHyperlinks)
	}
	allowedDetection, err := DetectWithOptions(filePath, DetectOptions{EPUB: EPUBPreflightOptions{AllowExternalHyperlinks: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !allowedDetection.SignatureMatch || !slicesContain(allowedDetection.Features, "external_hyperlinks=2") {
		t.Fatalf("opt-in detection did not expose the accepted policy: %+v", allowedDetection)
	}
}

func TestEPUBPassiveOPFMetadataLinksAreDefaultDeniedAndNarrowlyOptIn(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "metadata-links.epub")
	metadata := `<link href="http://www.idpf.org/epub/a11y/accessibility-20170105.html#wcag-aa" rel="dcterms:conformsTo"/>` +
		`<link href="https://example.test/reports/a11y/pub.html" rel="a11y:certifierReport"/>`
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(validTestOPF("", metadata)), method: zip.Deflate}})

	if _, err := PreflightEPUB(filePath); EPUBErrorCodeOf(err) != EPUBUnsafe {
		t.Fatalf("default preflight accepted external OPF metadata links: %v", err)
	}
	info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 2 {
		t.Fatalf("external hyperlink count = %d, want 2", info.ExternalHyperlinks)
	}
	detection, err := DetectWithOptions(filePath, DetectOptions{EPUB: EPUBPreflightOptions{AllowExternalHyperlinks: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !detection.SignatureMatch || !slicesContain(detection.Features, "external_hyperlinks=2") {
		t.Fatalf("opt-in detection did not expose accepted OPF metadata links: %+v", detection)
	}
}

func TestEPUBPassiveOPFMetadataLinksRequireRecognizedRelationsAndPlacement(t *testing.T) {
	remote := "https://example.test/passive"
	recognized := `<link href="` + remote + `" rel="dcterms:conformsTo"/>`
	tests := []struct {
		name string
		opf  string
	}{
		{name: "unknown relation", opf: validTestOPF("", `<link href="`+remote+`" rel="record"/>`)},
		{name: "mixed relations", opf: validTestOPF("", `<link href="`+remote+`" rel="dcterms:conformsTo record"/>`)},
		{name: "uppercase relation", opf: validTestOPF("", `<link href="`+remote+`" rel="DCTERMS:conformsTo"/>`)},
		{name: "missing relation", opf: validTestOPF("", `<link href="`+remote+`"/>`)},
		{name: "nested metadata placement", opf: validTestOPF("", `<meta>`+recognized+`</meta>`)},
		{name: "package placement", opf: strings.Replace(validTestOPF("", ""), "</metadata>", "</metadata>"+recognized, 1)},
		{name: "manifest placement", opf: validTestOPF(recognized, "")},
		{name: "reserved prefix override", opf: strings.Replace(validTestOPF("", recognized), `<package `, `<package prefix="dcterms: https://attacker.invalid/vocabulary#" `, 1)},
		{name: "a11y prefix override", opf: strings.Replace(validTestOPF("", strings.Replace(recognized, "dcterms:conformsTo", "a11y:certifierReport", 1)), `<package `, `<package prefix="a11y: https://attacker.invalid/vocabulary#" `, 1)},
		{name: "namespaced prefix shadow", opf: strings.Replace(validTestOPF("", recognized), `<package `, `<package xmlns:x="urn:test" x:prefix="foo: https://safe.test/#" prefix="dcterms: https://attacker.invalid/vocabulary#" `, 1)},
		{name: "malformed prefix declaration", opf: strings.Replace(validTestOPF("", recognized), `<package `, `<package prefix="dcterms:" `, 1)},
		{name: "duplicate href", opf: validTestOPF("", `<link href="https://safe.test/" href="file:///etc/passwd" rel="dcterms:conformsTo"/>`)},
		{name: "duplicate relation", opf: validTestOPF("", `<link href="https://safe.test/" rel="dcterms:conformsTo" rel="record"/>`)},
		{name: "namespaced href", opf: validTestOPF("", `<link xmlns:xlink="http://www.w3.org/1999/xlink" xlink:href="`+remote+`" rel="dcterms:conformsTo"/>`)},
		{name: "EPUB 2 package", opf: strings.Replace(validTestOPF("", recognized), `version="3.0"`, `version="2.0"`, 1)},
		{name: "EPUB 2 package with namespaced version shadow", opf: strings.Replace(strings.Replace(validTestOPF("", recognized), `version="3.0"`, `version="2.0"`, 1), `<package `, `<package xmlns:x="urn:test" x:version="3.0" `, 1)},
		{name: "unrelated package ancestor", opf: validTestOPF("", "") + `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="other"><metadata>` + recognized + `</metadata></package>`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "metadata-placement.epub")
			writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(test.opf), method: zip.Deflate}})
			_, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
			if err == nil {
				t.Fatalf("opt-in accepted %s: %v", test.name, err)
			}
		})
	}
}

func TestEPUBPassiveOPFMetadataLinkAcceptsCanonicalReservedPrefixMapping(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "canonical-prefix.epub")
	metadata := `<link href="https://example.test/report" rel="dcterms:conformsTo"/>` +
		`<link href="https://example.test/a11y" rel="a11y:certifierReport"/>`
	opf := strings.Replace(validTestOPF("", metadata), `<package `, `<package prefix="dcterms: http://purl.org/dc/terms/ a11y: http://www.idpf.org/epub/vocab/package/a11y/#" `, 1)
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(opf), method: zip.Deflate}})
	info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 2 {
		t.Fatalf("external hyperlink count = %d, want 2", info.ExternalHyperlinks)
	}
}

func TestEPUBPassiveOPFMetadataLinksKeepLocalReferenceValidation(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "local-metadata-link.epub")
	metadata := `<link href="report.xhtml" rel="a11y:certifierReport"/>`
	writeTestEPUB(t, filePath, []testEPUBEntry{
		{name: "OEBPS/content.opf", content: []byte(validTestOPF("", metadata)), method: zip.Deflate},
		{name: "OEBPS/report.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body>Report</body></html>`), method: zip.Deflate},
	})
	info, err := PreflightEPUB(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 0 {
		t.Fatalf("local metadata link counted as external: %+v", info)
	}

	missingPath := filepath.Join(t.TempDir(), "missing-local-metadata-link.epub")
	writeTestEPUB(t, missingPath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(validTestOPF("", metadata)), method: zip.Deflate}})
	if _, err := PreflightEPUBWithOptions(missingPath, EPUBPreflightOptions{AllowExternalHyperlinks: true}); EPUBErrorCodeOf(err) != EPUBUnsafe {
		t.Fatalf("missing local metadata target was accepted: %v", err)
	}

	unknownPath := filepath.Join(t.TempDir(), "unknown-local-metadata-link.epub")
	unknownMetadata := `<link href="report.xhtml" rel="record"/>`
	writeTestEPUB(t, unknownPath, []testEPUBEntry{
		{name: "OEBPS/content.opf", content: []byte(validTestOPF("", unknownMetadata)), method: zip.Deflate},
		{name: "OEBPS/report.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body>Report</body></html>`), method: zip.Deflate},
	})
	if _, err := PreflightEPUBWithOptions(unknownPath, EPUBPreflightOptions{AllowExternalHyperlinks: true}); EPUBErrorCodeOf(err) != EPUBUnsafe {
		t.Fatalf("unknown local metadata relation was accepted: %v", err)
	}
}

func TestEPUBExternalHyperlinkOptInRejectsMalformedAndForbiddenURLs(t *testing.T) {
	for name, reference := range map[string]string{
		"javascript":        "javascript:alert(1)",
		"data":              "data:text/plain,hello",
		"file":              "file:///etc/passwd",
		"protocol relative": "//example.test/path",
		"credentials":       "https://user:password@example.test/path",
		"missing host":      "https:///path",
		"invalid port":      "https://example.test:not-a-port/path",
		"empty port":        "https://example.test:/path",
		"out of range port": "https://example.test:65536/path",
		"raw space":         "https://example.test/a b",
		"backslash":         `https://example.test\path`,
		"malformed escape":  "https://example.test/%zz",
		"malformed host":    "https://[::1",
		"underscore host":   "https://bad_host.example/path",
		"comma host":        "https://bad,host.example/path",
		"empty label":       "https://bad..example/path",
		"leading hyphen":    "https://-bad.example/path",
		"trailing hyphen":   "https://bad-.example/path",
		"trailing dot":      "https://example.test./path",
		"invalid dotted IP": "https://999.999.999.999/path",
		"literal control":   "https://example.test/&#10;path",
		"encoded control":   "https://example.test/%0Apath",
		"encoded space":     "https://example.test/%20path",
		"encoded tab":       "https://example.test/%09path",
		"encoded backslash": "https://example.test/%5Cpath",
	} {
		t.Run(name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "bad-link.epub")
			chapter := fmt.Sprintf(`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><a href="%s">bad</a></body></html>`, reference)
			writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate}})
			_, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("opt-in accepted forbidden hyperlink %q: %v", reference, err)
			}
		})
	}
}

func TestEPUBExternalHyperlinkOptInAllowsOnlyBareMailtoAnchors(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "mailto.epub")
	chapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><a href="mailto:reader@example.test">Email</a></body></html>`
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate}})
	if _, err := PreflightEPUB(filePath); EPUBErrorCodeOf(err) != EPUBUnsafe {
		t.Fatalf("default preflight accepted mailto anchor: %v", err)
	}
	info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 1 {
		t.Fatalf("external hyperlink count = %d, want 1", info.ExternalHyperlinks)
	}

	for name, reference := range map[string]string{
		"header query":       "mailto:reader@example.test?subject=hello",
		"fragment":           "mailto:reader@example.test#fragment",
		"multiple addresses": "mailto:one@example.test,two@example.test",
		"encoded address":    "mailto:reader%40example.test",
		"missing local":      "mailto:@example.test",
		"missing domain":     "mailto:reader@",
		"local domain":       "mailto:reader@localhost",
		"invalid domain":     "mailto:reader@bad_domain.test",
		"userinfo form":      "mailto://reader@example.test",
	} {
		t.Run(name, func(t *testing.T) {
			badPath := filepath.Join(t.TempDir(), "bad-mailto.epub")
			badChapter := fmt.Sprintf(`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><a href="%s">Email</a></body></html>`, reference)
			writeTestEPUB(t, badPath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(badChapter), method: zip.Deflate}})
			if _, err := PreflightEPUBWithOptions(badPath, EPUBPreflightOptions{AllowExternalHyperlinks: true}); EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("opt-in accepted malformed mailto link %q: %v", reference, err)
			}
		})
	}
}

func TestEPUBPassiveOPFMetadataLinkOptInRejectsMalformedAndForbiddenURLs(t *testing.T) {
	for name, reference := range map[string]string{
		"javascript":        "javascript:alert(1)",
		"data":              "data:text/plain,hello",
		"file":              "file:///etc/passwd",
		"ftp":               "ftp://example.test/file",
		"mailto":            "mailto:reader@example.test",
		"protocol relative": "//example.test/path",
		"credentials":       "https://user:password@example.test/path",
		"missing host":      "https:///path",
		"invalid port":      "https://example.test:not-a-port/path",
		"zero port":         "https://example.test:0/path",
		"out of range port": "https://example.test:65536/path",
		"raw space":         "https://example.test/a b",
		"backslash":         `https://example.test\path`,
		"malformed escape":  "https://example.test/%zz",
		"malformed host":    "https://[::1",
		"underscore host":   "https://bad_host.example/path",
		"comma host":        "https://bad,host.example/path",
		"empty label":       "https://bad..example/path",
		"leading hyphen":    "https://-bad.example/path",
		"trailing hyphen":   "https://bad-.example/path",
		"trailing dot":      "https://example.test./path",
		"invalid dotted IP": "https://999.999.999.999/path",
		"literal control":   "https://example.test/&#10;path",
		"encoded control":   "https://example.test/%0Apath",
		"encoded space":     "https://example.test/%20path",
		"encoded backslash": "https://example.test/%5Cpath",
	} {
		t.Run(name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "bad-metadata-link.epub")
			metadata := fmt.Sprintf(`<link href="%s" rel="dcterms:conformsTo"/>`, reference)
			writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(validTestOPF("", metadata)), method: zip.Deflate}})
			_, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("opt-in accepted forbidden OPF metadata hyperlink %q: %v", reference, err)
			}
		})
	}
}

func TestEPUBExternalHyperlinkOptInStillRejectsRemoteContentContexts(t *testing.T) {
	remote := "https://attacker.invalid/resource"
	cssOPF := validTestOPF(`<item id="style" href="style.css" media-type="text/css"/>`, "")
	metadataOPF := validTestOPF("", `<link rel="record" href="https://attacker.invalid/metadata"/>`)
	tests := []struct {
		name string
		mods []testEPUBEntry
	}{
		{name: "image", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><img src="` + remote + `"/></body></html>`), method: zip.Deflate}}},
		{name: "stylesheet", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><head><link rel="stylesheet" href="` + remote + `"/></head><body/></html>`), method: zip.Deflate}}},
		{name: "script", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><script src="` + remote + `"></script></body></html>`), method: zip.Deflate}}},
		{name: "font", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(cssOPF), method: zip.Deflate}, {name: "OEBPS/style.css", content: []byte(`@font-face{font-family:x;src:url("` + remote + `")}`), method: zip.Deflate}}},
		{name: "iframe", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><iframe src="` + remote + `"/></body></html>`), method: zip.Deflate}}},
		{name: "object", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><object data="` + remote + `"/></body></html>`), method: zip.Deflate}}},
		{name: "embed", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><embed src="` + remote + `"/></body></html>`), method: zip.Deflate}}},
		{name: "SVG resource", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><svg xmlns="http://www.w3.org/2000/svg"><image href="` + remote + `"/></svg></body></html>`), method: zip.Deflate}}},
		{name: "SVG anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><svg xmlns="http://www.w3.org/2000/svg"><a href="` + remote + `">link</a></svg></body></html>`), method: zip.Deflate}}},
		{name: "implicit SVG anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><svg><a href="` + remote + `">link</a></svg></body></html>`), method: zip.Deflate}}},
		{name: "SVG foreign object XHTML anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><svg xmlns="http://www.w3.org/2000/svg"><foreignObject><div xmlns="http://www.w3.org/1999/xhtml"><a href="` + remote + `">link</a></div></foreignObject></svg></body></html>`), method: zip.Deflate}}},
		{name: "MathML anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><math><a href="` + remote + `">link</a></math></body></html>`), method: zip.Deflate}}},
		{name: "nested foreign content anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><svg><math><mrow/></math><a href="` + remote + `">link</a></svg></body></html>`), method: zip.Deflate}}},
		{name: "XHTML namespace reset anchor", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><section xmlns=""><a href="` + remote + `">link</a></section></body></html>`), method: zip.Deflate}}},
		{name: "namespaced anchor href", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:xlink="http://www.w3.org/1999/xlink"><body><a xlink:href="` + remote + `">link</a></body></html>`), method: zip.Deflate}}},
		{name: "area href", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><map><area href="` + remote + `"/></map></body></html>`), method: zip.Deflate}}},
		{name: "anchor ping", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><a href="https://example.test/passive" ping="` + remote + `">link</a></body></html>`), method: zip.Deflate}}},
		{name: "CSS url", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><p style="background:url('` + remote + `')">x</p></body></html>`), method: zip.Deflate}}},
		{name: "form", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><form action="` + remote + `"/></body></html>`), method: zip.Deflate}}},
		{name: "metadata link", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(metadataOPF), method: zip.Deflate}}},
		{name: "manifest item", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(validTestOPF(`<item id="remote" href="`+remote+`" media-type="image/png"/>`, "")), method: zip.Deflate}}},
		{name: "guide reference", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(strings.Replace(validTestOPF("", ""), `</package>`, `<guide><reference type="cover" href="`+remote+`"/></guide></package>`, 1)), method: zip.Deflate}}},
		{name: "base", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><head><base href="` + remote + `"/></head><body/></html>`), method: zip.Deflate}}},
		{name: "xml base", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html xml:base="` + remote + `"><body/></html>`), method: zip.Deflate}}},
		{name: "refresh", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><head><meta http-equiv="refresh" content="0;url=` + remote + `"/></head><body/></html>`), method: zip.Deflate}}},
		{name: "srcset", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(`<html><body><img srcset="` + remote + ` 1x"/></body></html>`), method: zip.Deflate}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "remote-content.epub")
			writeTestEPUB(t, filePath, test.mods)
			_, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("opt-in accepted remote %s context: %v", test.name, err)
			}
		})
	}
}

func TestEPUBExternalHyperlinkOptInDoesNotFetch(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	filePath := filepath.Join(t.TempDir(), "offline-links.epub")
	chapter := `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="` + server.URL + `/never-fetch-anchor">link</a></body></html>`
	metadata := `<link href="` + server.URL + `/never-fetch-metadata" rel="a11y:certifierReport"/>`
	writeTestEPUB(t, filePath, []testEPUBEntry{
		{name: "OEBPS/content.opf", content: []byte(validTestOPF("", metadata)), method: zip.Deflate},
		{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate},
	})
	info, err := PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.ExternalHyperlinks != 2 {
		t.Fatalf("external hyperlink count = %d, want 2", info.ExternalHyperlinks)
	}
	if requests.Load() != 0 {
		t.Fatalf("EPUB preflight performed %d network request(s)", requests.Load())
	}
}

func TestEPUBCSSReferencesPreserveCanonicalPackagePathCasing(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "mixed-case-font.epub")
	opf := validTestOPF(
		`<item id="style" href="styles/stylesheet.css" media-type="text/css"/>`+
			`<item id="font" href="fonts/Gotham-Book.ttf" media-type="font/ttf"/>`,
		"",
	)
	writeTestEPUB(t, filePath, []testEPUBEntry{
		{name: "OEBPS/content.opf", content: []byte(opf), method: zip.Deflate},
		{name: "OEBPS/styles/stylesheet.css", content: []byte(`@font-face{font-family:Gotham;src:URL(../fonts/Gotham-Book.ttf)}`), method: zip.Deflate},
		{name: "OEBPS/fonts/Gotham-Book.ttf", content: []byte("font"), method: zip.Deflate},
	})
	if _, err := PreflightEPUB(filePath); err != nil {
		t.Fatalf("canonical mixed-case CSS package reference was rejected: %v", err)
	}
}

func TestEPUBAllowsOnlyExactTopLevelHTML5Doctype(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "html5-doctype.epub")
	chapter := `<?xml version="1.0"?><!DOCTYPE html><html xmlns="http://www.w3.org/1999/xhtml"><body><p>Safe</p></body></html>`
	writeTestEPUB(t, filePath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate}})
	if _, err := PreflightEPUB(filePath); err != nil {
		t.Fatalf("exact HTML5 doctype was rejected: %v", err)
	}

	for name, directive := range map[string]string{
		"system identifier":             `<!DOCTYPE html SYSTEM "https://attacker.invalid/xhtml.dtd">`,
		"entity subset":                 `<!DOCTYPE html [<!ENTITY exfil SYSTEM "file:///etc/passwd">]>`,
		"nested directive":              `<html xmlns="http://www.w3.org/1999/xhtml"><body><!DOCTYPE html></body></html>`,
		"repeated doctype":              `<!DOCTYPE html><!DOCTYPE html>`,
		"XML declaration after doctype": `<!DOCTYPE html><?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`,
		"XML declaration after comment": `<!--comment--><?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`,
		"post-root doctype":             `<html xmlns="http://www.w3.org/1999/xhtml"><body/></html><!DOCTYPE html>`,
		"multiple roots":                `<html xmlns="http://www.w3.org/1999/xhtml"><body/></html><html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`,
	} {
		t.Run(name, func(t *testing.T) {
			badPath := filepath.Join(t.TempDir(), "unsafe-doctype.epub")
			badChapter := directive
			if !strings.Contains(directive, "<html") {
				badChapter += `<html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`
			}
			writeTestEPUB(t, badPath, []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(badChapter), method: zip.Deflate}})
			if _, err := PreflightEPUB(badPath); err == nil {
				t.Fatalf("unsafe HTML directive was accepted: %v", err)
			}
		})
	}
}

func TestEPUBPreflightRejectsScriptsAndCVE202653511Metadata(t *testing.T) {
	scriptOPF := validTestOPF(`<item id="script" href="payload.js" media-type="text/javascript"/>`, "")
	cveMeta := `<meta name="calibre:user_metadata:#pwn" content='{"datatype":"composite","display":{"composite_template":"python: exec"}}'/>`
	cveOPF := validTestOPF("", cveMeta)
	tests := []struct {
		name string
		mods []testEPUBEntry
	}{
		{name: "script manifest", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(scriptOPF), method: zip.Deflate}, {name: "OEBPS/payload.js", content: []byte("alert(1)"), method: zip.Deflate}}},
		{name: "CVE metadata", mods: []testEPUBEntry{{name: "OEBPS/content.opf", content: []byte(cveOPF), method: zip.Deflate}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "payload.epub")
			writeTestEPUB(t, filePath, test.mods)
			_, err := PreflightEPUB(filePath)
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("expected unsafe EPUB, got %v", err)
			}
		})
	}
}

func TestEPUBPreflightRejectsDisguisedOrObfuscatedActiveContent(t *testing.T) {
	disguisedOPF := validTestOPF(`<item id="payload" href="payload.xhtml" media-type="image/png"/>`, "")
	unmanifestedChapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><iframe src="hidden.xhtml"/></body></html>`
	cssOPF := validTestOPF(`<item id="style" href="style.css" media-type="text/css"/>`, "")
	scriptedOPF := validTestOPF(`<item id="payload" href="payload.xhtml" media-type="application/xhtml+xml" properties="scripted"/>`, "")
	ecmaScriptOPF := validTestOPF(`<item id="payload" href="payload.bin" media-type="application/ecmascript"/>`, "")
	xmlBaseChapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml" xml:base="https://attacker.invalid/"><body/></html>`
	tests := []struct {
		name string
		mods []testEPUBEntry
	}{
		{
			name: "active XML disguised by media type",
			mods: []testEPUBEntry{
				{name: "OEBPS/content.opf", content: []byte(disguisedOPF), method: zip.Deflate},
				{name: "OEBPS/payload.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><script>alert(1)</script></html>`), method: zip.Deflate},
			},
		},
		{
			name: "unmanifested content target",
			mods: []testEPUBEntry{
				{name: "OEBPS/chapter.xhtml", content: []byte(unmanifestedChapter), method: zip.Deflate},
				{name: "OEBPS/hidden.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><script>alert(1)</script></html>`), method: zip.Deflate},
			},
		},
		{
			name: "comment-obfuscated CSS import",
			mods: []testEPUBEntry{
				{name: "OEBPS/content.opf", content: []byte(cssOPF), method: zip.Deflate},
				{name: "OEBPS/style.css", content: []byte(`@im/**/port "https://attacker.invalid/style.css";`), method: zip.Deflate},
			},
		},
		{
			name: "escaped CSS token",
			mods: []testEPUBEntry{
				{name: "OEBPS/content.opf", content: []byte(cssOPF), method: zip.Deflate},
				{name: "OEBPS/style.css", content: []byte(`@\69mport "https://attacker.invalid/style.css";`), method: zip.Deflate},
			},
		},
		{
			name: "scripted manifest property",
			mods: []testEPUBEntry{
				{name: "OEBPS/content.opf", content: []byte(scriptedOPF), method: zip.Deflate},
				{name: "OEBPS/payload.xhtml", content: []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`), method: zip.Deflate},
			},
		},
		{
			name: "ECMAScript media type",
			mods: []testEPUBEntry{
				{name: "OEBPS/content.opf", content: []byte(ecmaScriptOPF), method: zip.Deflate},
				{name: "OEBPS/payload.bin", content: []byte(`alert(1)`), method: zip.Deflate},
			},
		},
		{name: "XML base attribute", mods: []testEPUBEntry{{name: "OEBPS/chapter.xhtml", content: []byte(xmlBaseChapter), method: zip.Deflate}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "active.epub")
			writeTestEPUB(t, filePath, test.mods)
			_, err := PreflightEPUB(filePath)
			if EPUBErrorCodeOf(err) != EPUBUnsafe {
				t.Fatalf("expected unsafe EPUB, got %v", err)
			}
		})
	}
}

func TestEPUBRequiresFirstStoredExactMimetype(t *testing.T) {
	for _, test := range []struct {
		name    string
		entries []testEPUBEntry
	}{
		{name: "compressed", entries: append([]testEPUBEntry{{name: "mimetype", content: []byte("application/epub+zip"), method: zip.Deflate}}, defaultTestEPUBEntries()[1:]...)},
		{name: "not first", entries: append([]testEPUBEntry{{name: "OEBPS/early", content: []byte("x"), method: zip.Store}}, defaultTestEPUBEntries()...)},
		{name: "newline", entries: append([]testEPUBEntry{{name: "mimetype", content: []byte("application/epub+zip\n"), method: zip.Store}}, defaultTestEPUBEntries()[1:]...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "bad.epub")
			writeRawEPUB(t, filePath, test.entries)
			_, err := PreflightEPUB(filePath)
			if EPUBErrorCodeOf(err) != EPUBUnsupported {
				t.Fatalf("expected unsupported EPUB, got %v", err)
			}
		})
	}
}

func FuzzEPUBPreflight(f *testing.F) {
	f.Add([]byte("not a zip"))
	f.Add(testEPUBBytes(defaultTestEPUBEntries()))
	f.Fuzz(func(t *testing.T, data []byte) {
		filePath := filepath.Join(t.TempDir(), "fuzz.epub")
		if err := os.WriteFile(filePath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = PreflightEPUB(filePath)
		_, _ = PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{AllowExternalHyperlinks: true})
	})
}

func writeTestEPUB(t *testing.T, filePath string, modifications []testEPUBEntry) {
	t.Helper()
	entries := defaultTestEPUBEntries()
	for _, modification := range modifications {
		replaced := false
		for index := range entries {
			if entries[index].name == modification.name {
				entries[index] = modification
				replaced = true
				break
			}
		}
		if !replaced {
			entries = append(entries, modification)
		}
	}
	writeRawEPUB(t, filePath, entries)
}

func writeRawEPUB(t *testing.T, filePath string, entries []testEPUBEntry) {
	t.Helper()
	if err := os.WriteFile(filePath, testEPUBBytes(entries), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testEPUBBytes(entries []testEPUBEntry) []byte {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, item := range entries {
		header := &zip.FileHeader{Name: item.name, Method: item.method}
		if item.mode != 0 {
			header.SetMode(item.mode)
		}
		entry, err := writer.CreateHeader(header)
		if err != nil {
			panic(err)
		}
		if _, err := entry.Write(item.content); err != nil {
			panic(err)
		}
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return buffer.Bytes()
}

func defaultTestEPUBEntries() []testEPUBEntry {
	container := `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`
	chapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>Book</title></head><body><p>Hello</p></body></html>`
	return []testEPUBEntry{
		{name: "mimetype", content: []byte("application/epub+zip"), method: zip.Store},
		{name: "META-INF/container.xml", content: []byte(container), method: zip.Deflate},
		{name: "OEBPS/content.opf", content: []byte(validTestOPF("", "")), method: zip.Deflate},
		{name: "OEBPS/chapter.xhtml", content: []byte(chapter), method: zip.Deflate},
	}
}

func validTestOPF(extraManifest, extraMetadata string) string {
	return fmt.Sprintf(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">urn:uuid:test</dc:identifier><dc:title>Test</dc:title>%s</metadata><manifest><item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/>%s</manifest><spine><itemref idref="chapter"/></spine></package>`, extraMetadata, extraManifest)
}
