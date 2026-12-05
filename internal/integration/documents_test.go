package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func TestLiveMuPDFPDFRoutes(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.MuPDF))

	dir := t.TempDir()
	input := filepath.Join(dir, "document with spaces.pdf")
	if err := writeMinimalPDF(input); err != nil {
		t.Fatal(err)
	}
	for _, target := range []media.Format{media.PNG, media.SVG} {
		t.Run(string(target), func(t *testing.T) {
			output := filepath.Join(dir, "rendered."+string(target))
			plan, err := service.Plan(ctx, input, output, target, convertx.Options{Density: 144, Width: 320, Height: 320})
			if err != nil {
				t.Fatal(err)
			}
			result, err := service.Execute(ctx, plan, false)
			if err != nil {
				t.Fatal(err)
			}
			if result.Bytes <= 0 || result.Target != target || result.Method != engine.MethodTranscode {
				t.Fatalf("unexpected MuPDF result: %+v", result)
			}
		})
	}
}

func TestLiveLibreOfficeDOCXToPDF(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.LibreOffice))
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.MuPDF))

	dir := t.TempDir()
	input := filepath.Join(dir, "office fixture ü.docx")
	if err := writeMinimalDOCX(input); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "office result.pdf")
	plan, err := service.Plan(ctx, input, output, media.PDF, convertx.Options{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(ctx, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("LibreOffice conversion modified the source DOCX")
	}
	if result.Bytes <= 0 || result.Target != media.PDF || len(result.Limitations) == 0 {
		t.Fatalf("unexpected LibreOffice result: %+v", result)
	}
}

func TestLiveCalibreEPUBToPDF(t *testing.T) {
	requireLiveTests(t)
	service, registry := liveService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.Calibre))
	requireLiveEngine(t, registry.DiscoverEngine(ctx, engine.MuPDF))

	dir := t.TempDir()
	input := filepath.Join(dir, "book fixture.epub")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	if err := writeMinimalEPUB(input, server.URL+"/accessibility-report"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "book result.pdf")
	plan, err := service.Plan(ctx, input, output, media.PDF, convertx.Options{AllowExternalHyperlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(ctx, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("Calibre conversion modified the source EPUB")
	}
	if result.Bytes <= 0 || result.Target != media.PDF || result.Engine != engine.Calibre+"+"+engine.MuPDF {
		t.Fatalf("unexpected Calibre result: %+v", result)
	}
	if requests.Load() != 0 {
		t.Fatalf("Calibre EPUB conversion fetched %d accepted metadata link(s)", requests.Load())
	}
}

func writeMinimalPDF(path string) error {
	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n%File2X\n")
	offsets := make([]int, 6)
	writeObject := func(number int, body string) {
		offsets[number] = document.Len()
		_, _ = fmt.Fprintf(&document, "%d 0 obj\n%s\nendobj\n", number, body)
	}
	writeObject(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObject(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObject(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>")
	content := "BT /F1 18 Tf 72 720 Td (File2X live test) Tj ET\n"
	writeObject(4, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	writeObject(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := document.Len()
	_, _ = fmt.Fprintln(&document, "xref")
	_, _ = fmt.Fprintln(&document, "0 6")
	_, _ = fmt.Fprintln(&document, "0000000000 65535 f ")
	for number := 1; number <= 5; number++ {
		_, _ = fmt.Fprintf(&document, "%010d 00000 n \n", offsets[number])
	}
	_, _ = fmt.Fprintf(&document, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return os.WriteFile(path, document.Bytes(), 0o600)
}

func writeMinimalDOCX(path string) error {
	entries := []zipEntry{
		{name: "[Content_Types].xml", body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{name: "_rels/.rels", body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{name: "word/document.xml", body: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>File2X live document test</w:t></w:r></w:p><w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr></w:body></w:document>`},
	}
	return writeZIP(path, entries)
}

func writeMinimalEPUB(path, externalMetadataURL string) error {
	entries := []zipEntry{
		{name: "mimetype", body: "application/epub+zip", stored: true},
		{name: "META-INF/container.xml", body: `<?xml version="1.0" encoding="UTF-8"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{name: "OEBPS/content.opf", body: `<?xml version="1.0" encoding="UTF-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="book-id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="book-id">file2x-live</dc:identifier><dc:title>File2X Live Test</dc:title><dc:language>en</dc:language><meta property="dcterms:modified">2026-07-28T00:00:00Z</meta><link href="` + externalMetadataURL + `" rel="a11y:certifierReport"/></metadata><manifest><item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="chapter"/></spine></package>`},
		{name: "OEBPS/chapter.xhtml", body: `<?xml version="1.0" encoding="UTF-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>File2X</title></head><body><h1>File2X live EPUB test</h1><p>Local deterministic content.</p></body></html>`},
	}
	return writeZIP(path, entries)
}

type zipEntry struct {
	name   string
	body   string
	stored bool
}

func writeZIP(path string, entries []zipEntry) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(file)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.stored {
			header.Method = zip.Store
		}
		writer, createErr := archive.CreateHeader(header)
		if createErr != nil {
			archive.Close()
			file.Close()
			return createErr
		}
		if _, writeErr := writer.Write([]byte(entry.body)); writeErr != nil {
			archive.Close()
			file.Close()
			return writeErr
		}
	}
	if err := archive.Close(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
