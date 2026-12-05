package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func testSettingsServer(t *testing.T) *settingsServer {
	t.Helper()
	server, err := newSettingsServer(newSettingsStore(t.TempDir()), "127.0.0.1:43210")
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func settingsRequest(server *settingsServer, method, route, body string) *http.Request {
	request := httptest.NewRequest(method, server.origin+"/"+server.capability+"/"+route, strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:50000"
	if method == http.MethodPut {
		request.Header.Set("Origin", server.origin)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-File2X-CSRF", server.csrf)
	}
	return request
}

func settingsSaveBody(t *testing.T, value userSettings, revision string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"settings": value, "revision": revision})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSettingsServerProtectsSession(t *testing.T) {
	server := testSettingsServer(t)
	for name, mutate := range map[string]func(*http.Request){
		"non-loopback peer":     func(r *http.Request) { r.RemoteAddr = "192.0.2.1:50000" },
		"DNS rebinding host":    func(r *http.Request) { r.Host = "attacker.example:43210" },
		"different port":        func(r *http.Request) { r.Host = "127.0.0.1:43211" },
		"foreign origin":        func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") },
		"cross-site navigation": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		t.Run(name, func(t *testing.T) {
			r := settingsRequest(server, http.MethodGet, "api", "")
			mutate(r)
			w := httptest.NewRecorder()
			server.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), server.csrf) {
				t.Fatal("CSRF leaked")
			}
		})
	}
	r := settingsRequest(server, http.MethodGet, "api", "")
	r.URL.Path = "/wrong/api"
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("wrong capability status=%d", w.Code)
	}
	if _, err := newSettingsServer(server.store, "0.0.0.0:43210"); err == nil {
		t.Fatal("non-loopback binding accepted")
	}
}

func TestSettingsServerPageAndAPI(t *testing.T) {
	server := testSettingsServer(t)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodGet, "", ""))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<title>Settings") {
		t.Fatalf("page status=%d", w.Code)
	}
	for header, want := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY"} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s=%q", header, got)
		}
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'sha256-") || !strings.Contains(csp, "style-src 'sha256-") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("weak CSP: %s", csp)
	}
	w = httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodGet, "api", ""))
	var report settingsPageReport
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.CSRF != server.csrf || report.Path != server.store.path() || report.Revision != settingsRevision(defaultSettings()) {
		t.Fatalf("unexpected report: %+v", report)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS must not be enabled")
	}
}

func TestSettingsServerSaveAndConflict(t *testing.T) {
	server := testSettingsServer(t)
	value := defaultSettings()
	value.Office.AllowHTTPS = true
	value.EPUB.Hyperlinks.AllowMailto = true
	value.SVG.AllowHTTP = true
	body := settingsSaveBody(t, value, settingsRevision(defaultSettings()))
	w := httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", body))
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	loaded, err := server.store.load()
	if err != nil || loaded != value {
		t.Fatalf("saved=%+v err=%v", loaded, err)
	}
	var report settingsPageReport
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Settings != value || report.Revision != settingsRevision(value) {
		t.Fatalf("save did not read back: %+v", report)
	}
	w = httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", body))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale revision status=%d", w.Code)
	}
}

func TestSettingsServerRejectsUnsafeWrites(t *testing.T) {
	server := testSettingsServer(t)
	body := settingsSaveBody(t, defaultSettings(), settingsRevision(defaultSettings()))
	for name, mutate := range map[string]func(*http.Request){
		"missing origin": func(r *http.Request) { r.Header.Del("Origin") },
		"foreign origin": func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") },
		"missing CSRF":   func(r *http.Request) { r.Header.Del("X-File2X-CSRF") },
		"wrong CSRF":     func(r *http.Request) { r.Header.Set("X-File2X-CSRF", strings.Repeat("a", 64)) },
	} {
		t.Run(name, func(t *testing.T) {
			r := settingsRequest(server, http.MethodPut, "api", body)
			mutate(r)
			w := httptest.NewRecorder()
			server.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("status=%d", w.Code)
			}
		})
	}
	for name, bad := range map[string]string{
		"unknown field":        strings.Replace(body, `"office":{`, `"office":{"extra":false,`, 1),
		"null boolean":         strings.Replace(body, `"allow_http":false`, `"allow_http":null`, 1),
		"omitted boolean":      strings.Replace(body, `"allow_http":false,`, "", 1),
		"string boolean":       strings.Replace(body, `"allow_http":false`, `"allow_http":"false"`, 1),
		"duplicate field":      strings.Replace(body, `"allow_http":false`, `"allow_http":false,"allow_http":true`, 1),
		"trailing JSON":        body + " {}",
		"missing settings":     `{"revision":"` + settingsRevision(defaultSettings()) + `"}`,
		"legacy inconsistency": strings.Replace(body, `"allow_external_hyperlinks":false`, `"allow_external_hyperlinks":true`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", bad))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
	r := settingsRequest(server, http.MethodPut, "api", body)
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("content type status=%d", w.Code)
	}
	w = httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", strings.Repeat("x", maxSettingsFileBytes+1)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status=%d", w.Code)
	}
	if _, err := os.Stat(server.store.path()); !os.IsNotExist(err) {
		t.Fatalf("rejected request wrote settings: %v", err)
	}
}

func TestSettingsServerRefusesMalformedCurrentSettings(t *testing.T) {
	server := testSettingsServer(t)
	bad := []byte(`{`)
	if err := os.WriteFile(server.store.path(), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, settingsRequest(server, http.MethodPut, "api", settingsSaveBody(t, defaultSettings(), settingsRevision(defaultSettings()))))
	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	still, err := os.ReadFile(server.store.path())
	if err != nil || !bytes.Equal(still, bad) {
		t.Fatalf("malformed settings overwritten: %s %v", still, err)
	}
}

func TestSettingsServerNoOpenAndIdleExpiry(t *testing.T) {
	var output bytes.Buffer
	app := &App{out: &output, errOut: io.Discard, settings: newSettingsStore(t.TempDir())}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := app.runSettingsServer(ctx, settingsServerOptions{noOpen: true, idleTimeout: 20 * time.Millisecond, openBrowser: func(string) error { t.Fatal("browser launched despite no-open"); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("idle expiry did not stop the server")
	}
	if !strings.Contains(output.String(), "http://127.0.0.1:") || !strings.Contains(output.String(), "Ctrl+C") {
		t.Fatalf("missing startup instructions: %s", output.String())
	}
}

func TestSettingsServerInjectedOpenerAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app := &App{out: io.Discard, errOut: io.Discard, settings: newSettingsStore(t.TempDir())}
	called := false
	err := app.runSettingsServer(ctx, settingsServerOptions{idleTimeout: time.Minute, openBrowser: func(url string) error {
		called = true
		if !strings.HasPrefix(url, "http://127.0.0.1:") {
			t.Fatalf("unexpected URL: %s", url)
		}
		cancel()
		return nil
	}})
	if err != nil || !called {
		t.Fatalf("opener called=%t err=%v", called, err)
	}
}
