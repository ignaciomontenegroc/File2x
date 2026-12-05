package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	convertx "github.com/ignaciomontenegroc/file2x/internal/convert"
	"github.com/ignaciomontenegroc/file2x/internal/engine"
	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func writeCLIOffice(t *testing.T, filePath, mainPart, target string) {
	t.Helper()
	f, err := os.Create(filePath)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		mainPart:              `<root/>`,
		filepath.ToSlash(filepath.Join(filepath.Dir(mainPart), "_rels", filepath.Base(mainPart)+".rels")): `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" TargetMode="External" Target="` + target + `"/></Relationships>`,
	}
	switch filepath.Ext(filePath) {
	case ".docx":
		parts[mainPart] = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body><w:p><w:hyperlink r:id="rId1"><w:r><w:t>Link</w:t></w:r></w:hyperlink></w:p></w:body></w:document>`
	case ".xlsx":
		parts[mainPart] = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheetData/><hyperlinks><hyperlink ref="A1" r:id="rId1"/></hyperlinks></worksheet>`
	case ".pptx":
		parts[mainPart] = `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:cSld><a:hlinkClick r:id="rId1"/></p:cSld></p:sld>`
	}
	for name, content := range parts {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsMigrationAndGranularConfigPreservePreferences(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FILE2X_HOME", root)
	old := []byte(`{"schema_version":1,"epub":{"allow_external_hyperlinks":true}}`)
	filePath := filepath.Join(root, settingsFileName)
	if err := os.WriteFile(filePath, old, 0600); err != nil {
		t.Fatal(err)
	}
	store := newSettingsStore(root)
	loaded, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SchemaVersion != 2 || !allHyperlinks(loaded.EPUB.Hyperlinks) || anyHyperlinks(loaded.Office) || anyHyperlinks(loaded.SVG) {
		t.Fatalf("wrong migration: %+v", loaded)
	}
	after, _ := os.ReadFile(filePath)
	if !bytes.Equal(old, after) {
		t.Fatal("read-only migration rewrote file")
	}
	for _, key := range []string{"office.allow-https-hyperlinks", "svg.allow-mailto-hyperlinks"} {
		if err := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{}).Execute(context.Background(), []string{"config", "set", key, "true"}); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err = store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !allHyperlinks(loaded.EPUB.Hyperlinks) || !loaded.Office.AllowHTTPS || !loaded.SVG.AllowMailto || loaded.Office.AllowHTTP {
		t.Fatalf("config lost preferences: %+v", loaded)
	}
	for name, data := range map[string]string{
		"null format":         `{"schema_version":2,"office":null}`,
		"duplicate version":   `{"schema_version":1,"schema_version":1,"epub":{"allow_external_hyperlinks":false}}`,
		"case alias":          `{"schema_version":1,"EPUB":{"allow_external_hyperlinks":true}}`,
		"ambiguous migration": `{"schema_version":1,"office":{"allow_https":true},"epub":{"allow_external_hyperlinks":false}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeSettings([]byte(data)); err == nil {
				t.Fatal("ambiguous settings accepted")
			}
		})
	}
}

func TestGranularPolicyPrecedenceAcrossFormats(t *testing.T) {
	t.Setenv("FILE2X_HOME", t.TempDir())
	app := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
	saved := defaultSettings()
	saved.Office.AllowHTTPS, saved.EPUB.Hyperlinks.AllowHTTPS, saved.SVG.AllowMailto = true, true, true
	if err := app.settings.save(saved); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--allow-external-hyperlinks=true", "--epub-allow-http-hyperlinks=false", "--office-allow-https-hyperlinks=false"},
		{"--epub-allow-http-hyperlinks=false", "--office-allow-https-hyperlinks=false", "--allow-external-hyperlinks=true"},
	} {
		var output bytes.Buffer
		book := filepath.Join(t.TempDir(), "book.epub")
		writeCLIEPUBWithChapter(t, book, `<html xmlns="http://www.w3.org/1999/xhtml"><body><a href="https://example.test">link</a></body></html>`)
		current := New(&output, &bytes.Buffer{}, BuildInfo{})
		current.registry = engine.NewRegistry(cliUnavailableRunner{}, engine.Options{})
		fullArgs := append([]string{"info", book, "--json"}, args...)
		if err := current.Execute(context.Background(), fullArgs); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Data struct {
				Policy    linkPolicies    `json:"effective_policy"`
				Detection media.Detection `json:"detection"`
			} `json:"data"`
		}
		if err := json.Unmarshal(output.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		p := response.Data.Policy
		if p.EPUB.AllowHTTP || !p.EPUB.AllowHTTPS || !p.EPUB.AllowMailto || p.Office.AllowHTTPS || !p.SVG.AllowMailto || len(response.Data.Detection.SecurityRisks) > 0 {
			t.Fatalf("wrong precedence: %s", output.String())
		}
	}
}

// Uses the actual HTTP save handler, settings store, CLI resolver, service plan,
// and publication path. Only external conversion engines are substituted.
func TestSettingsPageSaveControlsSubsequentOfficeConversions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FILE2X_HOME", root)
	server, err := newSettingsServer(newSettingsStore(root), "127.0.0.1:43210")
	if err != nil {
		t.Fatal(err)
	}
	value := defaultSettings()
	value.Office.AllowHTTPS = true
	w := httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", settingsSaveBody(t, value, settingsRevision(defaultSettings()))))
	if w.Code != http.StatusOK {
		t.Fatalf("save failed: %d %s", w.Code, w.Body.String())
	}
	for _, format := range []struct {
		extension, part string
		strict          bool
	}{
		{"docx", "word/document.xml", false}, {"xlsx", "xl/worksheets/sheet1.xml", false}, {"pptx", "ppt/slides/slide1.xml", false},
		{"docx", "word/document.xml", true}, {"xlsx", "xl/worksheets/sheet1.xml", true}, {"pptx", "ppt/slides/slide1.xml", true},
	} {
		name := format.extension
		if format.strict {
			name = "strict/" + name
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "linked."+format.extension)
			if format.strict {
				fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "strict", "hyperlink."+format.extension))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(input, fixture, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				writeCLIOffice(t, input, format.part, "https://example.test/report")
			}
			before, _ := os.ReadFile(input)
			adapter := &policyCLIAdapter{}
			newApp := func() *App {
				a := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
				a.converter = convertx.NewService(policyCLIRegistry{adapter})
				return a
			}
			output := filepath.Join(dir, "allowed.pdf")
			if err := newApp().Execute(context.Background(), []string{"pdf", input, "--output", output, "--json"}); err != nil {
				t.Fatal(err)
			}
			if adapter.calls != 1 {
				t.Fatalf("engine calls=%d", adapter.calls)
			}
			if info, err := os.Stat(output); err != nil || info.Size() == 0 {
				t.Fatalf("output missing: %v", err)
			}
			denied := filepath.Join(dir, "denied.pdf")
			err := newApp().Execute(context.Background(), []string{"pdf", input, "--output", denied, "--office-allow-https-hyperlinks=false", "--json"})
			if err == nil || !strings.Contains(err.Error(), "office.allow-https-hyperlinks") || adapter.calls != 1 {
				t.Fatalf("override failed: calls=%d err=%v", adapter.calls, err)
			}
			if _, err := os.Stat(denied); !os.IsNotExist(err) {
				t.Fatal("denied conversion published output")
			}
			after, _ := os.ReadFile(input)
			if !bytes.Equal(before, after) {
				t.Fatal("source changed")
			}
		})
	}
}

type policyCLIRegistry struct{ adapter *policyCLIAdapter }

func (r policyCLIRegistry) DiscoverEngineForRoute(_ context.Context, name string, _ engine.Route) engine.EngineInfo {
	return engine.EngineInfo{Name: name, Available: true, Capabilities: map[media.Format]engine.Capability{media.DOCX: {Read: true}, media.XLSX: {Read: true}, media.PPTX: {Read: true}, media.PDF: {Read: true, Write: true}}}
}
func (r policyCLIRegistry) Adapter(engine.EngineInfo) engine.Adapter { return r.adapter }
func (r policyCLIRegistry) AdapterForRoute(engine.Route, map[string]engine.EngineInfo) engine.Adapter {
	return r.adapter
}

type policyCLIAdapter struct{ calls int }

func (a *policyCLIAdapter) Name() string { return engine.LibreOffice }
func (a *policyCLIAdapter) Probe(_ context.Context, filePath string, format media.Format, _ engine.ProbeOptions) (engine.ProbeInfo, error) {
	s, err := os.Stat(filePath)
	if err != nil {
		return engine.ProbeInfo{}, err
	}
	return engine.ProbeInfo{Format: format, Kind: format.Kind(), Size: s.Size(), Items: 1, Pages: 1}, nil
}
func (a *policyCLIAdapter) Convert(_ context.Context, _, output string, _, _ media.Format, _ engine.ConversionOptions) error {
	a.calls++
	return os.WriteFile(output, []byte("%PDF-1.7\n1 0 obj\n<< /Author (Ignacio Montenegro) >>\nendobj\n"), 0600)
}
