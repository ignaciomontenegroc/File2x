package integration

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func TestLiveOfficeHyperlinks(t *testing.T) {
	requireLiveTests(t)
	registry := engine.NewRegistry(hyperlinkDiagnosticRunner{t}, engine.Options{Timeout: 30 * time.Second})
	service := convertx.NewService(registry)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.LibreOffice))
	mupdf := registry.DiscoverEngine(ctx, engine.MuPDF)
	requireLiveEngine(t, mupdf)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1); w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	dir := t.TempDir()
	input, output := filepath.Join(dir, "linked.docx"), filepath.Join(dir, "linked.pdf")
	target := server.URL + "/passive"
	entries := []zipEntry{
		{name: "[Content_Types].xml", body: `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`},
		{name: "_rels/.rels", body: `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`},
		{name: "word/document.xml", body: `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body><w:p><w:hyperlink r:id="rLink"><w:r><w:t>Passive link</w:t></w:r></w:hyperlink></w:p><w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr></w:body></w:document>`},
		{name: "word/_rels/document.xml.rels", body: `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rLink" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" TargetMode="External" Target="` + target + `"/></Relationships>`},
		{name: "docProps/core.xml", body: `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:creator>Ignacio Montenegro</dc:creator></cp:coreProperties>`},
	}
	if err := writeZIP(input, entries); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(input)
	if _, err := service.Plan(ctx, input, output, media.PDF, convertx.Options{}); err == nil || !strings.Contains(err.Error(), "office.allow-http-hyperlinks") {
		t.Fatalf("default did not deny: %v", err)
	}
	plan, err := service.Plan(ctx, input, output, media.PDF, convertx.Options{OfficeLinks: media.OfficeLinkPolicy{AllowHTTP: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Execute(ctx, plan, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(input)
	if !bytes.Equal(before, after) {
		t.Fatal("source changed")
	}
	result, err := (processx.DirectRunner{}).Run(ctx, nil, mupdf.Path, "show", output, "pages/*/Annots/*/A/URI")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Stdout, target) {
		t.Fatalf("PDF hyperlink missing: %s", result.Stdout)
	}
	author, err := (processx.DirectRunner{}).Run(ctx, nil, mupdf.Path, "show", output, "trailer/Info/Author")
	// LibreOffice may encode even an ASCII author as a PDF UTF-16BE hex string.
	expectedAuthor := "Ignacio Montenegro"
	encodedAuthor := "<FEFF"
	for _, r := range expectedAuthor {
		encodedAuthor += fmt.Sprintf("%04X", r)
	}
	encodedAuthor += ">"
	if err != nil || !(strings.Contains(author.Stdout, expectedAuthor) || strings.EqualFold(strings.TrimSpace(author.Stdout), encodedAuthor)) {
		t.Fatalf("PDF author missing: %s %v", author.Stdout, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("conversion fetched passive link %d times", requests.Load())
	}
}

type hyperlinkDiagnosticRunner struct{ t *testing.T }

func TestLiveStrictOfficeHyperlinks(t *testing.T) {
	requireLiveTests(t)
	registry := engine.NewRegistry(hyperlinkDiagnosticRunner{t}, engine.Options{Timeout: time.Minute})
	service := convertx.NewService(registry)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.LibreOffice))
	mupdf := registry.DiscoverEngine(ctx, engine.MuPDF)
	requireLiveEngine(t, mupdf)
	for _, format := range []media.Format{media.DOCX, media.XLSX, media.PPTX} {
		t.Run(string(format), func(t *testing.T) {
			before, err := os.ReadFile(filepath.Join("..", "media", "testdata", "strict", "hyperlink."+string(format)))
			if err != nil {
				t.Fatal(err)
			}
			// Keep paths short for the Windows Office import/export filters.
			dir, err := os.MkdirTemp("", "f2x-strict-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			input := filepath.Join(dir, "linked."+string(format))
			output := filepath.Join(dir, "linked.pdf")
			if err := os.WriteFile(input, before, 0600); err != nil {
				t.Fatal(err)
			}
			plan, err := service.Plan(ctx, input, output, media.PDF, convertx.Options{OfficeLinks: media.OfficeLinkPolicy{AllowHTTPS: true}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := service.Execute(ctx, plan, false)
			if err != nil || result.Bytes <= 0 || result.Target != media.PDF {
				t.Fatalf("Strict Office conversion failed: %+v, %v", result, err)
			}
			after, err := os.ReadFile(input)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("conversion changed the Strict source")
			}
			runner := processx.DirectRunner{}
			link, err := runner.Run(ctx, nil, mupdf.Path, "show", output, "pages/*/Annots/*/A/URI")
			if err != nil || !strings.Contains(link.Stdout, "https://example.test/strict") {
				t.Fatalf("Strict PDF hyperlink missing: %s, %v", link.Stdout, err)
			}
			text, err := runner.Run(ctx, nil, mupdf.Path, "draw", "-F", "txt", "-o", "-", output)
			if err != nil || !strings.Contains(strings.Join(strings.Fields(text.Stdout), " "), "Strict Office hyperlink") {
				t.Fatalf("Strict PDF text missing: %s, %v", text.Stdout, err)
			}
			author, err := runner.Run(ctx, nil, mupdf.Path, "show", output, "trailer/Info/Author")
			expectedAuthor := "File2x Test Fixture"
			encodedAuthor := "<FEFF"
			for _, r := range expectedAuthor {
				encodedAuthor += fmt.Sprintf("%04X", r)
			}
			encodedAuthor += ">"
			if err != nil || !(strings.Contains(author.Stdout, expectedAuthor) || strings.EqualFold(strings.TrimSpace(author.Stdout), encodedAuthor)) {
				t.Fatalf("Strict PDF author missing: %s, %v", author.Stdout, err)
			}
		})
	}
}

func (r hyperlinkDiagnosticRunner) Run(ctx context.Context, env []string, executable string, args ...string) (processx.Result, error) {
	result, err := (processx.DirectRunner{}).Run(ctx, env, executable, args...)
	for _, arg := range args {
		if arg == "--convert-to" {
			r.t.Logf("Office fixture conversion diagnostics: executable=%q stdout=%q stderr=%q error=%v", executable, result.Stdout, result.Stderr, err)
			break
		}
	}
	return result, err
}
