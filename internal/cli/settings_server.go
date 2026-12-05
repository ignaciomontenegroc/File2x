package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/spf13/cobra"
)

//go:embed settings_page.html
var settingsPage string

const settingsIdleTimeout = 15 * time.Minute

type settingsServer struct {
	store                          *settingsStore
	host, origin, capability, csrf string
	mu                             sync.Mutex
	lastActivity                   time.Time
}

type settingsServerOptions struct {
	noOpen      bool
	openBrowser func(string) error
	idleTimeout time.Duration
}

type settingsPageReport struct {
	Path     string       `json:"path"`
	Settings userSettings `json:"settings"`
	Revision string       `json:"revision"`
	CSRF     string       `json:"csrf"`
}

func (a *App) settingsCommand() *cobra.Command {
	var noOpen bool
	command := &cobra.Command{
		Use: "settings", Short: "Open persistent settings in a local browser page", Args: exactArgs(0),
		Long: "Open persistent settings in a local browser page. Keep this command running while editing. Press Ctrl+C to stop; the page expires after 15 minutes without requests. Use --no-open to copy the printed URL into a browser yourself.",
		RunE: func(command *cobra.Command, _ []string) error {
			if a.initErr != nil {
				return fmt.Errorf("cannot resolve File2X user directory: %w", a.initErr)
			}
			return a.runSettingsServer(command.Context(), settingsServerOptions{noOpen: noOpen, openBrowser: openSettingsBrowser, idleTimeout: settingsIdleTimeout})
		},
	}
	command.Flags().BoolVar(&noOpen, "no-open", false, "Print the local URL without opening a browser")
	return command
}

func (a *App) runSettingsServer(ctx context.Context, options settingsServerOptions) error {
	if _, err := a.settings.load(); err != nil {
		return fmt.Errorf("cannot load File2X settings: %w", err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("start local settings server: %w", err)
	}
	defer listener.Close()
	page, err := newSettingsServer(a.settings, listener.Addr().String())
	if err != nil {
		return err
	}
	url := page.origin + "/" + page.capability + "/"
	if a.json {
		err = a.writeJSON(envelope{OK: true, Command: "settings", Data: map[string]any{"url": url, "path": a.settings.path(), "idle_timeout_seconds": int(options.idleTimeout.Seconds()), "shutdown": "Press Ctrl+C to stop the settings server."}})
	} else {
		_, err = fmt.Fprintf(a.out, "Settings: %s\nKeep this command running while editing. Press Ctrl+C to stop. The page expires after %s without requests.\n", url, options.idleTimeout)
	}
	if err != nil {
		return err
	}
	server := &http.Server{Handler: page, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	defer server.Close()
	if !options.noOpen && options.openBrowser != nil {
		if err := options.openBrowser(url); err != nil {
			_, _ = fmt.Fprintf(a.errOut, "Could not open the browser: %v. Open the printed URL manually.\n", err)
		}
	}
	interval := time.Second
	if options.idleTimeout > 0 && options.idleTimeout < interval {
		interval = options.idleTimeout
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-finished:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			page.mu.Lock()
			idle := time.Since(page.lastActivity)
			page.mu.Unlock()
			if options.idleTimeout > 0 && idle >= options.idleTimeout {
				return nil
			}
		}
	}
}

func newSettingsServer(store *settingsStore, host string) (*settingsServer, error) {
	hostIP, _, err := net.SplitHostPort(host)
	if err != nil || hostIP != "127.0.0.1" {
		return nil, errors.New("settings server requires a 127.0.0.1 loopback address")
	}
	secret := make([]byte, 64)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("create settings session: %w", err)
	}
	return &settingsServer{store: store, host: host, origin: "http://" + host, capability: hex.EncodeToString(secret[:32]), csrf: hex.EncodeToString(secret[32:]), lastActivity: time.Now()}, nil
}

func (s *settingsServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", settingsPageCSP())
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(ip).IsLoopback() || r.Host != s.host {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.origin {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
	if len(parts) != 2 || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(s.capability)) != 1 || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if parts[1] != "" && parts[1] != "api" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastActivity = time.Now()
	if parts[1] == "" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, settingsPage)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodGet {
		value, err := s.store.load()
		if err != nil {
			settingsAPIError(w, http.StatusInternalServerError, "Cannot load settings: "+err.Error())
			return
		}
		s.writeSettings(w, value)
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		settingsAPIError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if r.Header.Get("Origin") != s.origin || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-File2X-CSRF")), []byte(s.csrf)) != 1 {
		settingsAPIError(w, http.StatusForbidden, "Invalid settings session")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		settingsAPIError(w, http.StatusUnsupportedMediaType, "Use application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSettingsFileBytes))
	if err != nil {
		settingsAPIError(w, http.StatusRequestEntityTooLarge, "Settings request is too large or unreadable")
		return
	}
	value, revision, err := decodeSettingsSave(body)
	if err != nil {
		settingsAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	current, err := s.store.load()
	if err != nil {
		settingsAPIError(w, http.StatusConflict, "Cannot safely update settings: "+err.Error())
		return
	}
	if subtle.ConstantTimeCompare([]byte(revision), []byte(settingsRevision(current))) != 1 {
		settingsAPIError(w, http.StatusConflict, "Settings changed elsewhere. Reload the page before saving.")
		return
	}
	if err := s.store.save(value); err != nil {
		settingsAPIError(w, http.StatusInternalServerError, "Cannot save settings: "+err.Error())
		return
	}
	saved, err := s.store.load()
	if err != nil {
		settingsAPIError(w, http.StatusInternalServerError, "Settings were written, but read-back failed: "+err.Error())
		return
	}
	if saved != value {
		settingsAPIError(w, http.StatusConflict, "Settings changed during saving. Reload the page to inspect current values.")
		return
	}
	s.writeSettings(w, saved)
}

func settingsAPIError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
func (s *settingsServer) writeSettings(w http.ResponseWriter, value userSettings) {
	_ = json.NewEncoder(w).Encode(settingsPageReport{Path: s.store.path(), Settings: value, Revision: settingsRevision(value), CSRF: s.csrf})
}
func settingsRevision(value userSettings) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type settingsPolicyInput struct {
	HTTP   *bool `json:"allow_http"`
	HTTPS  *bool `json:"allow_https"`
	Mailto *bool `json:"allow_mailto"`
}

func (p *settingsPolicyInput) value() (media.OfficeLinkPolicy, error) {
	if p == nil || p.HTTP == nil || p.HTTPS == nil || p.Mailto == nil {
		return media.OfficeLinkPolicy{}, errors.New("Every format requires explicit true or false for HTTP, HTTPS, and mailto")
	}
	return media.OfficeLinkPolicy{AllowHTTP: *p.HTTP, AllowHTTPS: *p.HTTPS, AllowMailto: *p.Mailto}, nil
}
func decodeSettingsSave(data []byte) (userSettings, string, error) {
	var request struct {
		Revision *string `json:"revision"`
		Settings *struct {
			SchemaVersion *int                 `json:"schema_version"`
			Office        *settingsPolicyInput `json:"office"`
			SVG           *settingsPolicyInput `json:"svg"`
			EPUB          *struct {
				Legacy     *bool                `json:"allow_external_hyperlinks"`
				Hyperlinks *settingsPolicyInput `json:"hyperlinks"`
			} `json:"epub"`
		} `json:"settings"`
	}
	if err := rejectDuplicateSettingsKeys(data); err != nil {
		return userSettings{}, "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return userSettings{}, "", fmt.Errorf("Invalid settings JSON: %w", err)
	}
	if request.Revision == nil || len(*request.Revision) != 64 || request.Settings == nil || request.Settings.SchemaVersion == nil || *request.Settings.SchemaVersion != settingsSchemaVersion || request.Settings.EPUB == nil || request.Settings.EPUB.Legacy == nil {
		return userSettings{}, "", errors.New("A current revision and complete settings schema are required")
	}
	value := defaultSettings()
	var err error
	if value.Office, err = request.Settings.Office.value(); err != nil {
		return userSettings{}, "", err
	}
	if value.SVG, err = request.Settings.SVG.value(); err != nil {
		return userSettings{}, "", err
	}
	if value.EPUB.Hyperlinks, err = request.Settings.EPUB.Hyperlinks.value(); err != nil {
		return userSettings{}, "", err
	}
	value.EPUB.AllowExternalHyperlinks = value.EPUB.Hyperlinks.AllowHTTP && value.EPUB.Hyperlinks.AllowHTTPS && value.EPUB.Hyperlinks.AllowMailto
	if *request.Settings.EPUB.Legacy != value.EPUB.AllowExternalHyperlinks {
		return userSettings{}, "", errors.New("EPUB legacy setting must match the three hyperlink choices")
	}
	return value, *request.Revision, validateSettings(value)
}

// encoding/json accepts duplicate object keys and null booleans. Reject duplicates
// before decoding pointer fields, which then distinguish false from missing/null.
func rejectDuplicateSettingsKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var value func(int) error
	value = func(depth int) error {
		if depth > 12 {
			return errors.New("Settings JSON is too deeply nested")
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] || name != strings.ToLower(name) {
					return errors.New("Settings JSON contains a duplicate or incorrectly cased field")
				}
				seen[name] = true
				if err := value(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := value(depth + 1); err != nil {
					return err
				}
			}
		default:
			return errors.New("Invalid settings JSON")
		}
		_, err = decoder.Token()
		return err
	}
	if err := value(0); err != nil {
		return fmt.Errorf("Invalid settings JSON: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("Settings JSON must contain one object")
	}
	return nil
}

func settingsPageCSP() string {
	hashes := make([]string, 0, 2)
	for _, tag := range []string{"script", "style"} {
		start := "<" + tag + ">"
		end := "</" + tag + ">"
		_, rest, found := strings.Cut(settingsPage, start)
		if !found {
			continue
		}
		content, _, found := strings.Cut(rest, end)
		if !found {
			continue
		}
		sum := sha256.Sum256([]byte(content))
		hashes = append(hashes, tag+"-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return "default-src 'none'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; " + strings.Join(hashes, "; ")
}
