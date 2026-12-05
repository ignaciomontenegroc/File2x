package deps

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type Manager struct {
	root              string
	client            *http.Client
	advisories        advisoryDatabase
	advisoryErr       error
	now               func() time.Time
	runner            processx.SpecRunner
	managedAuditMu    sync.Mutex
	managedAuditCache map[string]AuditReport
}

const (
	maxDownloadBytes       int64 = 1 << 30
	maxExtractedBytes      int64 = 4 << 30
	maxArchiveEntries            = 100_000
	maxInstallerLogBytes         = 64 << 10
	portableInstallTimeout       = 10 * time.Minute
)

type FileReceipt struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type Receipt struct {
	Engine              string        `json:"engine"`
	Version             string        `json:"version"`
	InstalledAt         string        `json:"installed_at"`
	ArtifactURL         string        `json:"artifact_url,omitempty"`
	Source              string        `json:"source"`
	License             string        `json:"license"`
	SHA256              string        `json:"sha256"`
	ManifestTrust       ManifestTrust `json:"manifest_trust,omitempty"`
	Executables         []string      `json:"executables"`
	Files               []FileReceipt `json:"files,omitempty"`
	Signer              string        `json:"signer,omitempty"`
	Verification        string        `json:"verification,omitempty"`
	VerificationReceipt string        `json:"verification_receipt,omitempty"`
	ManifestSHA256      string        `json:"manifest_sha256,omitempty"`
	PayloadSHA256       string        `json:"payload_sha256,omitempty"`
}

type Status struct {
	Root      string        `json:"root"`
	Managed   []Receipt     `json:"managed"`
	BinDirs   []string      `json:"bin_dirs"`
	Platform  string        `json:"platform"`
	Automatic bool          `json:"automatic_install_supported"`
	Guidance  string        `json:"guidance,omitempty"`
	Audits    []AuditReport `json:"audits"`
}

func DefaultRoot() (string, error) {
	if override := os.Getenv("FILE2X_HOME"); override != "" {
		return filepath.Abs(override)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(config, "file2x"), nil
}

func NewManager(root string) *Manager {
	advisories, advisoryErr := loadAdvisories(builtInAdvisories)
	return &Manager{root: root, advisories: advisories, advisoryErr: advisoryErr, now: time.Now, runner: processx.DirectRunner{}, managedAuditCache: map[string]AuditReport{}, client: &http.Client{
		Timeout: 30 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errors.New("redirected to a non-HTTPS URL")
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}}
}

func (m *Manager) Root() string { return m.root }

func (m *Manager) Status() (Status, error) {
	status := Status{
		Root:      m.root,
		Managed:   []Receipt{},
		BinDirs:   []string{},
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		Automatic: runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux",
		Audits:    []AuditReport{},
	}
	if runtime.GOOS == "linux" {
		status.Guidance = linuxGuidance()
	}
	managedRoot := filepath.Join(m.root, "managed")
	engineDirs, err := os.ReadDir(managedRoot)
	if errors.Is(err, os.ErrNotExist) {
		return status, nil
	}
	if err != nil {
		return Status{}, err
	}
	seenDirs := map[string]bool{}
	for _, engineDir := range engineDirs {
		name := engineDir.Name()
		if !engineDir.IsDir() || !validManagedEngine(name) {
			continue
		}
		audit := m.Audit(name, ExternalEngine{Managed: true})
		status.Audits = append(status.Audits, audit)
		if audit.Status == AuditBlocked {
			continue
		}
		receipt, err := m.readReceipt(name)
		if err != nil {
			continue
		}
		status.Managed = append(status.Managed, receipt)
		versionRoot := filepath.Join(managedRoot, receipt.Engine, receipt.Version)
		for _, executable := range receipt.Executables {
			target := filepath.Join(versionRoot, executable)
			if !safeChild(versionRoot, target) {
				continue
			}
			dir := filepath.Dir(target)
			if !seenDirs[dir] {
				status.BinDirs = append(status.BinDirs, dir)
				seenDirs[dir] = true
			}
		}
	}
	sort.Slice(status.Managed, func(i, j int) bool { return status.Managed[i].Engine < status.Managed[j].Engine })
	sort.Slice(status.Audits, func(i, j int) bool { return status.Audits[i].Engine < status.Audits[j].Engine })
	sort.Strings(status.BinDirs)
	return status, nil
}

func linuxGuidance() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "Run file2x deps install to install missing engines with a supported Linux package manager."
	}
	return linuxGuidanceFor(string(data))
}

func linuxGuidanceFor(osRelease string) string {
	values := map[string]string{}
	for _, line := range strings.Split(osRelease, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	family := strings.ToLower(values["ID"] + " " + values["ID_LIKE"])
	switch {
	case strings.Contains(family, "debian") || strings.Contains(family, "ubuntu"):
		return "file2x deps install uses apt-get for missing engines and sudo when available."
	case strings.Contains(family, "fedora") || strings.Contains(family, "rhel") || strings.Contains(family, "centos"):
		return "file2x deps install uses dnf install for missing engines and sudo when available. Fedora's ffmpeg-free build has a limited codec set."
	case strings.Contains(family, "arch"):
		return "file2x deps install uses pacman -S for missing engines and sudo when available."
	case strings.Contains(family, "alpine"):
		return "file2x deps install uses apk add for missing engines and sudo when available."
	case strings.Contains(family, "suse"):
		return "file2x deps install uses zypper install for missing engines and sudo when available. Package availability varies by openSUSE release."
	default:
		return "Run file2x deps install to use apt-get, dnf, pacman, apk, or zypper when available."
	}
}

func (m *Manager) BinDirs() []string {
	status, err := m.Status()
	if err != nil {
		return nil
	}
	return status.BinDirs
}

// BinDirsFor returns only verified managed executable directories for one engine.
// Conversion discovery uses this targeted lookup so unrelated managed payloads are
// not re-audited on every command.
func (m *Manager) BinDirsFor(engine string) []string {
	if !validManagedEngine(engine) {
		return nil
	}
	audit := m.managedAudit(engine)
	if audit.Status == AuditBlocked {
		return nil
	}
	receipt, err := m.readReceipt(engine)
	if err != nil || receipt.Engine != engine || !validVersion(receipt.Version) {
		return nil
	}
	versionRoot := filepath.Join(m.root, "managed", engine, receipt.Version)
	dirs := []string{}
	seen := map[string]bool{}
	for _, executable := range receipt.Executables {
		target := filepath.Join(versionRoot, executable)
		if !safeChild(versionRoot, target) {
			continue
		}
		info, statErr := os.Stat(target)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		dir := filepath.Dir(target)
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func (m *Manager) InvalidateManagedAudit(engines ...string) {
	m.managedAuditMu.Lock()
	defer m.managedAuditMu.Unlock()
	for _, engine := range engines {
		delete(m.managedAuditCache, engine)
	}
}

func (m *Manager) Install(ctx context.Context, engine, manifestPath string) (Receipt, error) {
	if runtime.GOOS == "linux" && engine != "calibre" {
		return Receipt{}, apperr.New(apperr.KindDependency, "reviewed-manifest installation is disabled on Linux; omit --manifest to use the native package manager")
	}
	return m.installReviewedManifest(ctx, engine, manifestPath)
}

func (m *Manager) installReviewedManifest(ctx context.Context, engine, manifestPath string) (Receipt, error) {
	if m.advisoryErr != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "repository-controlled dependency review data is invalid", m.advisoryErr)
	}
	manifest, err := LoadManifest(manifestPath)
	if err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot load dependency manifest", err)
	}
	if engine == "calibre" && manifest.trust != TrustRepository {
		return Receipt{}, apperr.New(apperr.KindCalibreUntrusted, "Calibre installation requires a repository-pinned manifest; a local manifest cannot establish independent publisher verification")
	}
	entry, ok := selectEntry(manifest, engine, runtime.GOOS, runtime.GOARCH)
	if !ok {
		return Receipt{}, apperr.New(apperr.KindDependency, fmt.Sprintf("no pinned %s artifact for %s/%s; install a compatible system engine or provide a reviewed manifest", engine, runtime.GOOS, runtime.GOARCH))
	}
	if err := validateEntry(entry); err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "invalid dependency manifest entry", err)
	}
	for _, advisory := range m.advisories.Entries {
		if advisory.Engine == entry.Engine && advisoryMatchesVersion(advisory, entry.Version) &&
			(advisory.SHA256 == "" || strings.EqualFold(advisory.SHA256, entry.SHA256)) &&
			advisory.Action == "block" {
			return Receipt{}, apperr.New(apperr.KindDependency, fmt.Sprintf("dependency build is blocked by %s: %s", advisory.ID, advisory.Summary))
		}
	}

	managedRoot := filepath.Join(m.root, "managed", entry.Engine)
	if err := os.MkdirAll(managedRoot, 0o700); err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot create managed dependency directory", err)
	}
	staging, err := fsguard.MkdirTemp(managedRoot, ".install-")
	if err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot create install staging directory", err)
	}
	defer os.RemoveAll(staging)
	archivePath := filepath.Join(staging, archiveFilename(entry.Archive))
	if err := m.downloadEntry(ctx, entry, archivePath); err != nil {
		return Receipt{}, err
	}
	payload := filepath.Join(staging, "payload")
	if err := os.Mkdir(payload, 0o700); err != nil {
		return Receipt{}, err
	}
	if err := m.extractEntry(ctx, entry, archivePath, payload, staging); err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot extract verified dependency", err)
	}
	executables, err := locateExecutables(payload, entry.Executables)
	if err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "verified archive is missing required executables", err)
	}

	finalDir := filepath.Join(managedRoot, entry.Version)
	if _, err := os.Stat(finalDir); err == nil {
		return Receipt{}, apperr.New(apperr.KindDependency, "managed version is already installed")
	}
	relative := make([]string, 0, len(executables))
	for _, path := range executables {
		rel, err := filepath.Rel(payload, path)
		if err != nil || !safeChild(payload, path) {
			return Receipt{}, apperr.New(apperr.KindDependency, "resolved executable escapes verified payload")
		}
		relative = append(relative, rel)
	}
	files, err := collectFileReceipts(payload)
	if err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot hash verified dependency payload", err)
	}
	if entry.Engine == "calibre" {
		digest, digestErr := payloadDigest(files)
		if digestErr != nil || !strings.EqualFold(digest, entry.PayloadSHA256) {
			return Receipt{}, apperr.New(apperr.KindDependency, "installed Calibre files do not match the pinned manifest")
		}
	}
	if err := os.Rename(payload, finalDir); err != nil {
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot commit managed dependency", err)
	}
	for _, rel := range relative {
		if runtime.GOOS != "windows" {
			_ = os.Chmod(filepath.Join(finalDir, rel), 0o700)
		}
	}

	receipt := Receipt{
		Engine:              entry.Engine,
		Version:             entry.Version,
		InstalledAt:         m.now().UTC().Format(time.RFC3339),
		ArtifactURL:         entry.URL,
		Source:              entry.Source,
		License:             entry.License,
		SHA256:              strings.ToLower(entry.SHA256),
		ManifestTrust:       manifest.trust,
		Executables:         relative,
		Files:               files,
		Signer:              entry.Signer,
		Verification:        entry.Verification,
		VerificationReceipt: entry.VerificationReceipt,
	}
	if entry.Engine == "calibre" {
		receipt.PayloadSHA256 = strings.ToLower(entry.PayloadSHA256)
		receipt.ManifestSHA256 = pinnedManifestSHA256(builtInManifest)
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		_ = os.RemoveAll(finalDir)
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot encode dependency receipt", err)
	}
	receiptPath := filepath.Join(managedRoot, "current.json")
	previous, previousErr := os.ReadFile(receiptPath)
	if err := os.WriteFile(receiptPath, append(data, byte(10)), 0o600); err != nil {
		_ = os.RemoveAll(finalDir)
		return Receipt{}, apperr.Wrap(apperr.KindDependency, "cannot record managed dependency receipt", err)
	}
	audit := m.Audit(entry.Engine, ExternalEngine{Managed: true})
	if audit.Status == AuditBlocked {
		_ = os.RemoveAll(finalDir)
		if previousErr == nil {
			_ = os.WriteFile(receiptPath, previous, 0o600)
		} else {
			_ = os.Remove(receiptPath)
		}
		return Receipt{}, apperr.New(apperr.KindDependency, "installed dependency failed File2X verification")
	}
	m.InvalidateManagedAudit(entry.Engine)
	return receipt, nil
}

func (m *Manager) Remove(engine string) error {
	if !validManagedEngine(engine) {
		return apperr.New(apperr.KindDependency, "unknown managed engine")
	}
	target := filepath.Join(m.root, "managed", engine)
	if !safeChild(filepath.Join(m.root, "managed"), target) {
		return apperr.New(apperr.KindDependency, "unsafe managed dependency path")
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		m.InvalidateManagedAudit(engine)
		return nil
	}
	if err := os.RemoveAll(target); err != nil {
		return apperr.Wrap(apperr.KindDependency, "cannot remove managed dependency", err)
	}
	m.InvalidateManagedAudit(engine)
	return nil
}

func selectEntry(manifest Manifest, engine, goos, arch string) (Entry, bool) {
	for _, entry := range manifest.Entries {
		if entry.Engine == engine && entry.OS == goos && entry.Arch == arch {
			return entry, true
		}
	}
	return Entry{}, false
}

func validateEntry(entry Entry) error {
	if !validManagedEngine(entry.Engine) {
		return errors.New("unsupported engine")
	}
	if !validVersion(entry.Version) {
		return errors.New("invalid version")
	}
	if entry.Engine == "calibre" {
		if err := validateCalibreEntry(entry); err != nil {
			return err
		}
	}
	if err := validateImmutableSource(entry.URL, entry.Source, entry.Version); err != nil {
		return err
	}
	if !validSHA256(entry.SHA256) {
		return errors.New("SHA-256 must be 64 hexadecimal characters")
	}
	if len(entry.Executables) == 0 || entry.License == "" {
		return errors.New("executables and license are required")
	}
	seenExecutables := map[string]bool{}
	for _, executable := range entry.Executables {
		if executable == "" || filepath.Base(executable) != executable || seenExecutables[strings.ToLower(executable)] {
			return errors.New("executables must be unique base names")
		}
		seenExecutables[strings.ToLower(executable)] = true
	}
	seenRedirects := map[string]bool{}
	for _, host := range entry.RedirectHosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || strings.ContainsAny(host, `/:\`) || seenRedirects[host] {
			return errors.New("redirect hosts must be unique hostnames")
		}
		seenRedirects[host] = true
	}
	switch entry.Archive {
	case "zip", "tar.gz":
	case "calibre-portable":
		if entry.Engine != "calibre" || entry.OS != "windows" || entry.Arch != "amd64" {
			return errors.New("Calibre portable installers are supported only for Calibre on windows/amd64")
		}
	default:
		return errors.New("unsupported archive type")
	}
	return nil
}

func validateImmutableSource(artifactURL, sourceURL, version string) error {
	artifact, err := url.Parse(artifactURL)
	if err != nil || artifact.Scheme != "https" || artifact.Host == "" {
		return errors.New("artifact URL must use HTTPS")
	}
	source, err := url.Parse(sourceURL)
	if err != nil || source.Scheme != "https" || source.Host == "" {
		return errors.New("source must be an exact HTTPS release URL")
	}
	for _, item := range []*url.URL{artifact, source} {
		if item.User != nil || item.RawQuery != "" || item.Fragment != "" {
			return errors.New("artifact and source URLs cannot contain credentials, queries, or fragments")
		}
		if containsLatestSegment(item.Path) {
			return errors.New("artifact and source URLs cannot use a latest path")
		}
	}
	if !strings.EqualFold(artifact.Hostname(), source.Hostname()) {
		return errors.New("artifact and source URLs must use the same publisher host")
	}
	if !pathContainsVersion(artifact.EscapedPath(), version) || !pathContainsVersion(source.EscapedPath(), version) {
		return errors.New("artifact and source URLs must identify the exact pinned version")
	}
	if strings.HasSuffix(artifact.Path, "/") || filepath.Base(artifact.Path) == "." {
		return errors.New("artifact URL must identify an exact file")
	}
	return nil
}

func validVersion(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || strings.ContainsRune("._-+", character) {
			continue
		}
		return false
	}
	return true
}

func validManagedEngine(value string) bool {
	return value == "ffmpeg" || value == "imagemagick" || value == "calibre"
}

func validateCalibreEntry(entry Entry) error {
	if compareNumericVersion(entry.Version, "9.18.0") < 0 || strings.ContainsAny(entry.Version, "-+") {
		return errors.New("Calibre manifest version must be a stable release >= 9.18.0")
	}
	if strings.TrimSpace(entry.Signer) == "" {
		return errors.New("Calibre manifest requires the recorded signer or package publisher")
	}
	if entry.Verification == "official_signature" {
		return errors.New("official_signature is a stored label, not a signature check; use pinned_artifact or verified_package_manifest")
	}
	if entry.Verification != "pinned_artifact" && entry.Verification != "verified_package_manifest" {
		return errors.New("Calibre manifest requires pinned_artifact or verified_package_manifest verification")
	}
	if !validSHA256(entry.PayloadSHA256) {
		return errors.New("Calibre manifest requires the pinned payload SHA-256")
	}
	if err := validateVerificationReceipt(entry.VerificationReceipt, entry.Version); err != nil {
		return err
	}
	parsed, err := url.Parse(entry.URL)
	if err != nil {
		return err
	}
	host := strings.ToLower(parsed.Hostname())
	if entry.Verification == "pinned_artifact" && host != "calibre-ebook.com" && host != "download.calibre-ebook.com" {
		return errors.New("pinned Calibre artifacts must use calibre-ebook.com")
	}
	return nil
}

func validateVerificationReceipt(value, version string) error {
	for _, prefix := range []string{"recorded-certificate-sha256:", "signature-sha256:", "manifest-sha256:"} {
		if strings.HasPrefix(value, prefix) {
			if validSHA256(strings.TrimPrefix(value, prefix)) {
				return nil
			}
			return errors.New("Calibre verification receipt contains an invalid SHA-256")
		}
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || containsLatestSegment(parsed.Path) || !pathContainsVersion(parsed.EscapedPath(), version) {
		return errors.New("Calibre verification receipt must be an immutable HTTPS versioned URL or a pinned verification SHA-256")
	}
	return nil
}

func compareNumericVersion(first, second string) int {
	a, b := strings.Split(first, "."), strings.Split(second, ".")
	if len(a) != 3 || len(b) != 3 {
		return -1
	}
	for index := 0; index < 3; index++ {
		left, leftErr := strconv.Atoi(a[index])
		right, rightErr := strconv.Atoi(b[index])
		if leftErr != nil || rightErr != nil {
			return -1
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}

func pathContainsVersion(path, version string) bool {
	version = strings.ToLower(version)
	for _, escapedSegment := range strings.Split(path, "/") {
		segment, err := url.PathUnescape(strings.ToLower(escapedSegment))
		if err != nil {
			continue
		}
		for offset := 0; offset <= len(segment)-len(version); {
			index := strings.Index(segment[offset:], version)
			if index < 0 {
				break
			}
			index += offset
			beforeOK := index == 0 || !isASCIIAlphanumeric(segment[index-1])
			after := index + len(version)
			afterOK := after == len(segment) || !isASCIIAlphanumeric(segment[after])
			if beforeOK && afterOK {
				return true
			}
			offset = index + 1
		}
	}
	return false
}

func isASCIIAlphanumeric(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= '0' && value <= '9')
}

func containsLatestSegment(path string) bool {
	for _, segment := range strings.Split(strings.ToLower(path), "/") {
		if segment == "latest" || strings.HasPrefix(segment, "latest.") {
			return true
		}
	}
	return false
}

func (m *Manager) downloadEntry(ctx context.Context, entry Entry, destination string) error {
	allowed := map[string]bool{}
	parsed, _ := url.Parse(entry.URL)
	allowed[strings.ToLower(parsed.Hostname())] = true
	for _, host := range entry.RedirectHosts {
		allowed[strings.ToLower(host)] = true
	}
	return m.downloadAllowed(ctx, entry.URL, destination, entry.SHA256, allowed)
}

func (m *Manager) download(ctx context.Context, artifactURL, destination, expected string) error {
	return m.downloadAllowed(ctx, artifactURL, destination, expected, nil)
}

func (m *Manager) downloadAllowed(ctx context.Context, artifactURL, destination, expected string, allowedHosts map[string]bool) error {
	original, err := url.Parse(artifactURL)
	if err != nil {
		return apperr.Wrap(apperr.KindDependency, "cannot parse dependency URL", err)
	}
	if allowedHosts == nil {
		allowedHosts = map[string]bool{strings.ToLower(original.Hostname()): true}
	}
	client := *m.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return errors.New("redirected to a non-HTTPS URL")
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if !allowedHosts[strings.ToLower(req.URL.Hostname())] {
			return errors.New("redirected to an unapproved host")
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, artifactURL, nil)
	if err != nil {
		return apperr.Wrap(apperr.KindDependency, "cannot create download request", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return apperr.Wrap(apperr.KindDependency, "dependency download failed", err)
	}
	defer response.Body.Close()
	finalHost := strings.ToLower(response.Request.URL.Hostname())
	if !allowedHosts[finalHost] {
		return apperr.New(apperr.KindDependency, "dependency download redirected to an unapproved host")
	}
	if response.StatusCode != http.StatusOK {
		return apperr.New(apperr.KindDependency, fmt.Sprintf("dependency download returned HTTP %d", response.StatusCode))
	}
	if response.ContentLength > maxDownloadBytes {
		return apperr.New(apperr.KindDependency, fmt.Sprintf("dependency download exceeds %d bytes", maxDownloadBytes))
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	limited := &io.LimitedReader{R: response.Body, N: maxDownloadBytes + 1}
	written, copyErr := io.Copy(io.MultiWriter(file, hash), limited)
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(destination)
		return apperr.Wrap(apperr.KindDependency, "dependency download could not be saved", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	if written > maxDownloadBytes {
		_ = os.Remove(destination)
		return apperr.New(apperr.KindDependency, fmt.Sprintf("dependency download exceeds %d bytes", maxDownloadBytes))
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, expected) {
		_ = os.Remove(destination)
		return apperr.New(apperr.KindDependency, fmt.Sprintf("checksum mismatch: expected %s, got %s", strings.ToLower(expected), actual))
	}
	return nil
}

func archiveFilename(kind string) string {
	if kind == "calibre-portable" {
		return "download.exe"
	}
	return "download"
}

func (m *Manager) extractEntry(ctx context.Context, entry Entry, archivePath, destination, staging string) error {
	if entry.Archive != "calibre-portable" {
		return extract(archivePath, destination, entry.Archive)
	}
	if entry.Engine != "calibre" || runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return errors.New("Calibre portable extraction is unavailable on this platform")
	}
	installerStaging, err := makeShortInstallerStaging()
	if err != nil {
		return err
	}
	defer os.RemoveAll(installerStaging)
	environment, err := portableInstallerEnvironment(installerStaging)
	if err != nil {
		return err
	}
	installContext, cancel := context.WithTimeout(ctx, portableInstallTimeout)
	defer cancel()
	_, err = m.runner.RunSpec(installContext, processx.Spec{
		Dir:            installerStaging,
		Env:            environment,
		ReplaceEnv:     true,
		MaxOutputBytes: maxInstallerLogBytes,
		WatchDir:       installerStaging,
		MaxDiskBytes:   maxExtractedBytes,
		Redact:         []string{staging, installerStaging, m.root},
	}, archivePath, installerStaging)
	if err != nil {
		return fmt.Errorf("run verified Calibre portable installer: %w", err)
	}
	if err := validateManagedPayload(installerStaging); err != nil {
		return err
	}
	portableRoot := filepath.Join(installerStaging, "Calibre Portable")
	managedPortableRoot := filepath.Join(destination, "Calibre Portable")
	if err := os.Mkdir(managedPortableRoot, 0o700); err != nil {
		return fmt.Errorf("create managed Calibre portable directory: %w", err)
	}
	if err := copyManagedPayload(portableRoot, managedPortableRoot); err != nil {
		return err
	}
	return validateManagedPayload(destination)
}

func makeShortInstallerStaging() (string, error) {
	base := filepath.Clean(os.TempDir())
	if !filepath.IsAbs(base) {
		return "", errors.New("Windows temporary directory is not absolute")
	}
	info, err := os.Lstat(base)
	if err != nil {
		return "", fmt.Errorf("inspect Windows temporary directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
		return "", errors.New("Windows temporary directory is not a regular directory")
	}
	const portableFolderLength = 18 // two path separators plus "Calibre Portable"
	maxName := 58 - len(base) - portableFolderLength
	if maxName < 4 {
		return "", errors.New("Windows temporary directory is too long for the Calibre portable installer")
	}
	if maxName > 13 {
		maxName = 13
	}
	for attempt := 0; attempt < 128; attempt++ {
		random := make([]byte, 6)
		if _, err := cryptorand.Read(random); err != nil {
			return "", fmt.Errorf("generate installer transaction name: %w", err)
		}
		name := "f" + hex.EncodeToString(random)
		if len(name) > maxName {
			name = name[:maxName]
		}
		candidate := filepath.Join(base, name)
		if err := os.Mkdir(candidate, 0o700); err == nil {
			if restrictErr := fsguard.Restrict(candidate); restrictErr != nil {
				_ = os.RemoveAll(candidate)
				return "", restrictErr
			}
			return candidate, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("create short installer transaction: %w", err)
		}
	}
	return "", errors.New("cannot allocate a unique short installer transaction")
}

func portableInstallerEnvironment(staging string) ([]string, error) {
	systemRoot := filepath.Clean(os.Getenv("SystemRoot"))
	if systemRoot == "." || !filepath.IsAbs(systemRoot) {
		return nil, errors.New("SystemRoot is unavailable for Calibre portable extraction")
	}
	directories := map[string]string{
		"ALLUSERSPROFILE": filepath.Join(staging, "programdata"),
		"APPDATA":         filepath.Join(staging, "appdata"),
		"HOME":            filepath.Join(staging, "home"),
		"LOCALAPPDATA":    filepath.Join(staging, "localappdata"),
		"PATH":            filepath.Join(staging, "empty-path"),
		"ProgramData":     filepath.Join(staging, "programdata"),
		"TEMP":            filepath.Join(staging, "temp"),
		"TMP":             filepath.Join(staging, "temp"),
		"USERPROFILE":     filepath.Join(staging, "home"),
	}
	for _, path := range directories {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	directories["PATH"] = strings.Join([]string{
		filepath.Join(systemRoot, "System32"),
		systemRoot,
		directories["PATH"],
	}, string(os.PathListSeparator))
	environment := []string{"SystemDrive=" + staging, "SystemRoot=" + systemRoot, "WINDIR=" + systemRoot}
	for _, key := range []string{"ALLUSERSPROFILE", "APPDATA", "HOME", "LOCALAPPDATA", "PATH", "ProgramData", "TEMP", "TMP", "USERPROFILE"} {
		environment = append(environment, key+"="+directories[key])
	}
	return environment, nil
}

func validateManagedPayload(root string) error {
	entries := 0
	var bytes int64
	err := filepath.WalkDir(root, func(path string, item os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveEntries {
			return errors.New("extracted payload contains too many entries")
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
			return errors.New("extracted payload contains a link or reparse point")
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("extracted payload contains a special file")
		}
		bytes += info.Size()
		if bytes > maxExtractedBytes {
			return errors.New("extracted payload exceeds size limit")
		}
		return nil
	})
	return err
}

func copyManagedPayload(source, destination string) error {
	budget := newExtractionBudget()
	return filepath.WalkDir(source, func(path string, item os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := budget.nextEntry(); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
			return errors.New("extracted payload contains a link or reparse point")
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		target := filepath.Join(destination, relative)
		if !safeChild(destination, target) {
			return errors.New("extracted payload path escapes destination")
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !info.Mode().IsRegular() {
			return errors.New("extracted payload contains a special file")
		}
		if info.Size() > budget.remaining() {
			return errors.New("extracted payload exceeds size limit")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			input.Close()
			return err
		}
		copyErr := budget.copy(output, input)
		closeOutputErr := output.Close()
		closeInputErr := input.Close()
		if copyErr != nil {
			_ = os.Remove(target)
			return copyErr
		}
		if closeOutputErr != nil {
			_ = os.Remove(target)
			return closeOutputErr
		}
		return closeInputErr
	})
}

func extract(archivePath, destination, kind string) error {
	switch kind {
	case "zip":
		return extractZIP(archivePath, destination)
	case "tar.gz":
		return extractTarGZ(archivePath, destination)
	default:
		return errors.New("unsupported archive type")
	}
}

func extractZIP(path, destination string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer reader.Close()
	budget := newExtractionBudget()
	for _, item := range reader.File {
		if err := budget.nextEntry(); err != nil {
			return err
		}
		target, err := archiveTarget(destination, item.Name)
		if err != nil {
			return err
		}
		if item.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if item.Mode()&os.ModeSymlink != 0 {
			return errors.New("archive contains a symbolic link")
		}
		if item.UncompressedSize64 > uint64(budget.remaining()) {
			return errors.New("archive exceeds extracted-size limit")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		source, err := item.Open()
		if err != nil {
			return err
		}
		dest, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			source.Close()
			return err
		}
		copyErr := budget.copy(dest, source)
		closeErr := dest.Close()
		source.Close()
		if copyErr != nil {
			_ = os.Remove(target)
			return copyErr
		}
		if closeErr != nil {
			_ = os.Remove(target)
			return closeErr
		}
	}
	return nil
}

func extractTarGZ(path, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	budget := newExtractionBudget()
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := budget.nextEntry(); err != nil {
			return err
		}
		target, err := archiveTarget(destination, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if header.Size < 0 || header.Size > budget.remaining() {
				return errors.New("archive exceeds extracted-size limit")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			copyErr := budget.copy(file, reader)
			closeErr := file.Close()
			if copyErr != nil {
				_ = os.Remove(target)
				return copyErr
			}
			if closeErr != nil {
				_ = os.Remove(target)
				return closeErr
			}
		default:
			return errors.New("archive contains a link or unsupported entry")
		}
	}
}

type extractionBudget struct {
	entries    int
	bytes      int64
	maxEntries int
	maxBytes   int64
}

func newExtractionBudget() *extractionBudget {
	return &extractionBudget{maxEntries: maxArchiveEntries, maxBytes: maxExtractedBytes}
}

func (b *extractionBudget) nextEntry() error {
	b.entries++
	if b.entries > b.maxEntries {
		return errors.New("archive contains too many entries")
	}
	return nil
}

func (b *extractionBudget) remaining() int64 {
	return b.maxBytes - b.bytes
}

func (b *extractionBudget) copy(destination io.Writer, source io.Reader) error {
	remaining := b.remaining()
	if remaining < 0 {
		return errors.New("archive exceeds extracted-size limit")
	}
	written, err := io.Copy(destination, io.LimitReader(source, remaining+1))
	b.bytes += written
	if err != nil {
		return err
	}
	if written > remaining {
		return errors.New("archive exceeds extracted-size limit")
	}
	return nil
}

func archiveTarget(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("archive path escapes destination")
	}
	target := filepath.Join(root, clean)
	if !safeChild(root, target) {
		return "", errors.New("archive path escapes destination")
	}
	return target, nil
}

func safeChild(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func locateExecutables(root string, names []string) ([]string, error) {
	found := make([]string, 0, len(names))
	for _, name := range names {
		var match string
		err := filepath.WalkDir(root, func(path string, item os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
				return errors.New("verified payload contains a link or reparse point")
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return errors.New("verified payload contains a special file")
			}
			if !info.IsDir() && strings.EqualFold(item.Name(), name) {
				if match != "" {
					return fmt.Errorf("multiple copies of %s", name)
				}
				match = path
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if match == "" {
			return nil, fmt.Errorf("missing %s", name)
		}
		found = append(found, match)
	}
	return found, nil
}
