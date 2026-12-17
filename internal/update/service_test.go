package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSemanticVersionOrderingAndValidation(t *testing.T) {
	tests := []struct {
		first  string
		second string
		want   int
	}{
		{first: "v1.9.0", second: "v1.10.0", want: -1},
		{first: "v10.0.0", second: "v2.99.99", want: 1},
		{first: "1.2.3", second: "v1.2.3", want: 0},
	}
	for _, test := range tests {
		first, err := parseStableVersion(test.first)
		if err != nil {
			t.Fatalf("parse %s: %v", test.first, err)
		}
		second, err := parseStableVersion(test.second)
		if err != nil {
			t.Fatalf("parse %s: %v", test.second, err)
		}
		if got := compareVersions(first, second); got != test.want {
			t.Fatalf("compare %s to %s = %d, want %d", test.first, test.second, got, test.want)
		}
	}
	for _, invalid := range []string{"", "dev", "(devel)", "v1.2", "v1.2.3-beta.1", "v01.2.3", "v1.2.3+meta"} {
		if _, err := parseStableVersion(invalid); err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
}

func TestPublicVersionFormatting(t *testing.T) {
	for release, want := range map[string]string{
		"v1.0.0": "1.0",
		"v1.0.1": "1.0.1",
		"v2.3.0": "2.3",
	} {
		got, err := PublicVersionForRelease(release)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("public version for %s = %q, want %q", release, got, want)
		}
	}
	if _, err := PublicVersionForRelease("v1.0.1-rc.1"); err == nil {
		t.Fatal("expected prerelease version to be rejected")
	}
}

func TestRunReportsUpToDateAvailableAndInstalled(t *testing.T) {
	t.Run("up to date", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.0.0")
		result, err := fixture.service.Run(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusUpToDate || fixture.installer.calls != 0 || fixture.archiveRequests != 0 {
			t.Fatalf("unexpected result or mutation: %+v calls=%d downloads=%d", result, fixture.installer.calls, fixture.archiveRequests)
		}
	})

	t.Run("check is non mutating", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		result, err := fixture.service.Run(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusUpdateAvailable || fixture.installer.calls != 0 || fixture.archiveRequests != 0 || fixture.checksumRequests != 0 {
			t.Fatalf("check mutated state: %+v calls=%d archive=%d checksum=%d", result, fixture.installer.calls, fixture.archiveRequests, fixture.checksumRequests)
		}
	})

	t.Run("install", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		result, err := fixture.service.Run(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusInstalled || fixture.installer.calls != 1 || fixture.installer.target != fixture.target {
			t.Fatalf("unexpected install: %+v installer=%+v", result, fixture.installer)
		}
		entries, err := os.ReadDir(fixture.workspaceRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("private update directory was not cleaned: %v", entries)
		}
	})
}

func TestRunIgnoresDraftsAndPrereleases(t *testing.T) {
	fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
	fixture.extraReleases = []githubRelease{
		{TagName: "v9.0.0", Draft: true},
		{TagName: "v8.0.0", Prerelease: true},
		{TagName: "not-semver"},
	}
	result, err := fixture.service.Run(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if result.LatestVersion != "v1.1.0" || result.Status != StatusUpdateAvailable {
		t.Fatalf("unexpected stable selection: %+v", result)
	}
}

func TestRunSelectsHighestStableVersionAcrossReleasePages(t *testing.T) {
	fixture := newServiceFixture(t, "v1.0.0", "v2.0.0")
	firstPage := make([]githubRelease, releasePageSize)
	firstPage[0] = fixture.releaseWithAssets("v1.9.0")
	for index := 1; index < len(firstPage); index++ {
		firstPage[index] = githubRelease{TagName: fmt.Sprintf("invalid-%d", index)}
	}
	fixture.releasePages = map[int][]githubRelease{
		1: firstPage,
		2: {fixture.releaseWithAssets("v2.0.0")},
	}
	result, err := fixture.service.Run(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if result.LatestVersion != "v2.0.0" || result.Status != StatusUpdateAvailable || fixture.releaseRequests != 2 {
		t.Fatalf("unexpected paginated stable selection: result=%+v requests=%d", result, fixture.releaseRequests)
	}
}

func TestCandidateVersionAcceptsTheProductionVersionEnvelope(t *testing.T) {
	candidate := buildCandidateProgram(t, "{\"ok\":true,\"command\":\"version\",\"data\":{\"version\":\"1.2.3\"}}")
	got, err := candidateVersion(context.Background(), candidate)
	if err != nil {
		t.Fatal(err)
	}
	if got != "1.2.3" {
		t.Fatalf("candidate version = %q", got)
	}
}

func TestCandidateVersionRejectsPublicProvenanceFields(t *testing.T) {
	candidate := buildCandidateProgram(t, "{\"ok\":true,\"command\":\"version\",\"data\":{\"version\":\"1.2.3\",\"commit\":\"abc123\"}}")
	if _, err := candidateVersion(context.Background(), candidate); err == nil || !strings.Contains(err.Error(), "malformed JSON") {
		t.Fatalf("expected provenance field rejection, got %v", err)
	}
}

func TestRunRejectsUnsupportedAndDevelopmentBuildsBeforeNetwork(t *testing.T) {
	fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
	fixture.service.goos = "freebsd"
	if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported platform error, got %v", err)
	}
	if fixture.releaseRequests != 0 {
		t.Fatal("unsupported platform unexpectedly performed network I/O")
	}

	for _, current := range []string{"dev", "", "v1.1.0-beta.1"} {
		fixture := newServiceFixture(t, current, "v1.1.0")
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "cannot safely update") {
			t.Fatalf("expected development build error for %q, got %v", current, err)
		}
		if fixture.releaseRequests != 0 {
			t.Fatalf("invalid version %q unexpectedly performed network I/O", current)
		}
	}

	dirty := newServiceFixture(t, "v1.0.0", "v1.1.0")
	dirty.service.currentDirty = true
	if _, err := dirty.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "dirty development build") {
		t.Fatalf("expected dirty build rejection, got %v", err)
	}
	if dirty.releaseRequests != 0 {
		t.Fatal("dirty build unexpectedly performed network I/O")
	}

	unsupported := newServiceFixture(t, "dev", "v1.1.0")
	unsupported.service.goos = "freebsd"
	if _, err := unsupported.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported platform error for a development build check, got %v", err)
	}
	if unsupported.releaseRequests != 0 {
		t.Fatal("unsupported platform unexpectedly performed network I/O for a development build check")
	}
}

func TestCheckReportsDevelopmentBuildsWithoutSelectingAnUpdate(t *testing.T) {
	cases := []struct {
		name    string
		current string
		dirty   bool
	}{
		{name: "development", current: "dev"},
		{name: "unversioned", current: ""},
		{name: "prerelease", current: "v1.1.0-beta.1"},
		{name: "dirty", current: "v1.0.0", dirty: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServiceFixture(t, test.current, "v1.1.0")
			fixture.service.currentDirty = test.dirty
			result, err := fixture.service.Run(context.Background(), true)
			if err != nil {
				t.Fatal(err)
			}
			want := Result{Status: StatusDevelopmentBuild, CurrentVersion: test.current, LatestVersion: "v1.1.0", Platform: "windows/amd64", Asset: fixture.archiveName}
			if result != want {
				t.Fatalf("result = %+v, want %+v", result, want)
			}
			if fixture.releaseRequests != 1 || fixture.archiveRequests != 0 || fixture.checksumRequests != 0 || fixture.installer.calls != 0 {
				t.Fatalf("check mutated state: releases=%d archive=%d checksum=%d calls=%d", fixture.releaseRequests, fixture.archiveRequests, fixture.checksumRequests, fixture.installer.calls)
			}
		})
	}

	t.Run("no stable release", func(t *testing.T) {
		fixture := newServiceFixture(t, "dev", "v1.1.0")
		fixture.releasePages = map[int][]githubRelease{1: {{TagName: "v1.2.0-rc.1"}}}
		result, err := fixture.service.Run(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusDevelopmentBuild || result.LatestVersion != "" || result.Asset != "" {
			t.Fatalf("unexpected result without a stable release: %+v", result)
		}
	})

	t.Run("release query failure", func(t *testing.T) {
		fixture := newServiceFixture(t, "dev", "v1.1.0")
		fixture.releaseStatus = http.StatusInternalServerError
		if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "cannot query GitHub releases") {
			t.Fatalf("expected release query failure, got %v", err)
		}
	})
}

func TestStableBuildStillFailsWithoutStableRelease(t *testing.T) {
	fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
	fixture.releasePages = map[int][]githubRelease{1: {}}
	if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "no valid stable File2X release") {
		t.Fatalf("expected missing release error, got %v", err)
	}
}

func TestRunHandlesHTTPTimeoutAndUntrustedRedirect(t *testing.T) {
	t.Run("HTTP failure", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.releaseStatus = http.StatusBadGateway
		if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Fatalf("expected HTTP failure, got %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		// Closed only after Run returns. The handler must not finish the
		// response before then: a normal return writes an empty 200, and that
		// body can win the race against the client deadline and decode as EOF.
		hold := make(chan struct{})
		fixture.blockRelease = true
		fixture.releaseHold = hold
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		defer close(hold)
		if _, err := fixture.service.Run(ctx, true); err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline failure, got %v", err)
		}
	})

	t.Run("redirect", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.redirectRelease = true
		if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "untrusted URL") {
			t.Fatalf("expected untrusted redirect rejection, got %v", err)
		}
	})

	t.Run("credentialed redirect", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.redirectReleaseURL = strings.Replace(fixture.server.URL, "https://", "https://user:secret@", 1) + "/releases"
		if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "credential-free") {
			t.Fatalf("expected credentialed redirect rejection, got %v", err)
		}
	})
}

func TestValidateReleaseAssetURLRejectsCredentialsAndNonstandardPorts(t *testing.T) {
	const assetName = "file2x_v1.2.3_windows_amd64.zip"
	allowed := hostSet("github.com")
	for _, rawURL := range []string{
		"https://user:secret@github.com/ignaciomontenegroc/File2x/releases/download/v1.2.3/" + assetName,
		"https://github.com:444/ignaciomontenegroc/File2x/releases/download/v1.2.3/" + assetName,
	} {
		if err := validateReleaseAssetURL(rawURL, "v1.2.3", assetName, allowed, false); err == nil {
			t.Fatalf("expected production URL rejection for %q", rawURL)
		}
	}
}

func TestRunRejectsAssetChecksumCandidateAndPermissionFailures(t *testing.T) {
	t.Run("missing asset", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.omitChecksums = true
		if _, err := fixture.service.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "incomplete or ambiguous") {
			t.Fatalf("expected missing asset failure, got %v", err)
		}
	})

	t.Run("malformed checksum", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.checksums = []byte("not-a-checksum\n")
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Fatalf("expected malformed checksum failure, got %v", err)
		}
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.checksums = []byte(strings.Repeat("0", 64) + "  " + fixture.archiveName + "\n")
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("expected checksum mismatch, got %v", err)
		}
		if fixture.installer.calls != 0 {
			t.Fatal("installer ran after checksum mismatch")
		}
	})

	t.Run("candidate mismatch", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.service.runCandidate = func(context.Context, string) (string, error) { return "9.9.9", nil }
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "reports public version") {
			t.Fatalf("expected candidate mismatch, got %v", err)
		}
		if fixture.installer.calls != 0 {
			t.Fatal("installer ran after candidate mismatch")
		}
	})

	t.Run("unwritable directory", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.service.checkWritable = func(string) error { return errors.New("access denied") }
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "not writable") {
			t.Fatalf("expected writable-directory failure, got %v", err)
		}
		if fixture.archiveRequests != 0 {
			t.Fatal("archive downloaded despite unwritable installation")
		}
	})

	t.Run("replacement failure", func(t *testing.T) {
		fixture := newServiceFixture(t, "v1.0.0", "v1.1.0")
		fixture.installer.err = errors.New("replace failed")
		before, _ := os.ReadFile(fixture.target)
		if _, err := fixture.service.Run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "cannot replace File2X safely") {
			t.Fatalf("expected replacement failure, got %v", err)
		}
		after, _ := os.ReadFile(fixture.target)
		if !bytes.Equal(before, after) {
			t.Fatal("replacement failure changed the original target")
		}
	})
}

type fakeInstaller struct {
	calls     int
	target    string
	candidate string
	status    string
	err       error
}

func (f *fakeInstaller) Install(_ context.Context, candidate, target, _ string) (string, error) {
	f.calls++
	f.target = target
	f.candidate = candidate
	if f.err != nil {
		return "", f.err
	}
	return f.status, nil
}

type serviceFixture struct {
	t                  *testing.T
	service            *Service
	installer          *fakeInstaller
	server             *httptest.Server
	target             string
	workspaceRoot      string
	currentVersion     string
	releaseTag         string
	archiveName        string
	archive            []byte
	checksums          []byte
	extraReleases      []githubRelease
	omitChecksums      bool
	releaseStatus      int
	blockRelease       bool
	releaseHold        chan struct{}
	redirectRelease    bool
	redirectReleaseURL string
	releasePages       map[int][]githubRelease
	mu                 sync.Mutex
	releaseRequests    int
	archiveRequests    int
	checksumRequests   int
}

func newServiceFixture(t *testing.T, currentVersion, releaseTag string) *serviceFixture {
	t.Helper()
	archiveName, root, err := assetContract("windows", "amd64", releaseTag)
	if err != nil {
		t.Fatal(err)
	}
	archive := testZip(t, map[string]zipTestEntry{
		root + "/":                          {directory: true},
		root + "/file2x.exe":                {content: []byte("candidate executable")},
		root + "/LICENSE":                   {content: []byte("license")},
		root + "/README.md":                 {content: []byte("readme")},
		root + "/THIRD_PARTY_NOTICES.md":    {content: []byte("notices")},
		root + "/LICENSES/":                 {directory: true},
		root + "/LICENSES/Apache-2.0.txt":   {content: []byte("apache")},
		root + "/LICENSES/BSD-3-Clause.txt": {content: []byte("bsd")},
		root + "/LICENSES/Go.txt":           {content: []byte("go")},
	})
	digest := sha256.Sum256(archive)
	rootDir := t.TempDir()
	target := filepath.Join(rootDir, "file2x.exe")
	if err := os.WriteFile(target, []byte("original executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	workspaceRoot := filepath.Join(rootDir, "workspaces")
	if err := os.Mkdir(workspaceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	fixture := &serviceFixture{
		t:              t,
		target:         target,
		workspaceRoot:  workspaceRoot,
		currentVersion: currentVersion,
		releaseTag:     releaseTag,
		archiveName:    archiveName,
		archive:        archive,
		checksums:      []byte(hex.EncodeToString(digest[:]) + "  " + archiveName + "\n"),
		releaseStatus:  http.StatusOK,
	}
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(fixture.serveHTTP))
	t.Cleanup(fixture.server.Close)
	parsed, err := url.Parse(fixture.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	installer := &fakeInstaller{status: StatusInstalled}
	service := NewService(currentVersion, false)
	service.goos = "windows"
	service.goarch = "amd64"
	service.releaseAPIURL = fixture.server.URL + "/releases"
	service.client = fixture.server.Client()
	service.metadataHosts = hostSet(parsed.Hostname())
	service.assetHosts = hostSet(parsed.Hostname())
	service.allowNonstandardHTTPSPorts = true
	service.executable = func() (string, error) { return target, nil }
	service.evalSymlinks = func(path string) (string, error) { return path, nil }
	releaseVersion, err := parseStableVersion(releaseTag)
	if err != nil {
		t.Fatal(err)
	}
	service.runCandidate = func(context.Context, string) (string, error) { return formatPublicVersion(releaseVersion), nil }
	service.installer = installer
	service.tempRoot = workspaceRoot
	fixture.service = service
	fixture.installer = installer
	return fixture
}

func (f *serviceFixture) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch request.URL.Path {
	case "/releases":
		f.releaseRequests++
		if f.redirectReleaseURL != "" {
			http.Redirect(writer, request, f.redirectReleaseURL, http.StatusFound)
			return
		}
		if f.redirectRelease {
			http.Redirect(writer, request, "https://example.invalid/releases", http.StatusFound)
			return
		}
		if f.blockRelease {
			hold := f.releaseHold
			f.mu.Unlock()
			// Park until the caller releases the handler. Returning here would
			// write an implicit empty 200 while the client is still racing its
			// deadline, and that body decodes as EOF.
			<-hold
			f.mu.Lock()
			panic(http.ErrAbortHandler)
		}
		if f.releaseStatus != http.StatusOK {
			writer.WriteHeader(f.releaseStatus)
			return
		}
		if f.releasePages != nil {
			page, _ := strconv.Atoi(request.URL.Query().Get("page"))
			_ = json.NewEncoder(writer).Encode(f.releasePages[page])
			return
		}
		release := githubRelease{TagName: f.releaseTag}
		release.Assets = []githubAsset{{Name: f.archiveName, BrowserDownloadURL: f.server.URL + "/archive", Size: int64(len(f.archive))}}
		if !f.omitChecksums {
			release.Assets = append(release.Assets, githubAsset{Name: "SHA256SUMS", BrowserDownloadURL: f.server.URL + "/checksums", Size: int64(len(f.checksums))})
		}
		releases := append(append([]githubRelease{}, f.extraReleases...), release)
		_ = json.NewEncoder(writer).Encode(releases)
	case "/archive":
		f.archiveRequests++
		_, _ = writer.Write(f.archive)
	case "/checksums":
		f.checksumRequests++
		_, _ = writer.Write(f.checksums)
	default:
		http.NotFound(writer, request)
	}
}

func (f *serviceFixture) releaseWithAssets(tag string) githubRelease {
	archiveName, _, err := assetContract("windows", "amd64", tag)
	if err != nil {
		f.t.Fatal(err)
	}
	return githubRelease{
		TagName: tag,
		Assets: []githubAsset{
			{Name: archiveName, BrowserDownloadURL: f.server.URL + "/archive", Size: int64(len(f.archive))},
			{Name: "SHA256SUMS", BrowserDownloadURL: f.server.URL + "/checksums", Size: int64(len(f.checksums))},
		},
	}
}

func buildCandidateProgram(t *testing.T, envelope string) string {
	t.Helper()
	directory := t.TempDir()
	source := filepath.Join(directory, "candidate.go")
	program := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Print(" + strconv.Quote(envelope) + ")\n}\n"
	if err := os.WriteFile(source, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(directory, executableName(runtime.GOOS))
	command := exec.Command("go", "build", "-trimpath", "-o", candidate, source)
	command.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build candidate: %v\n%s", err, output)
	}
	return candidate
}

type zipTestEntry struct {
	content   []byte
	directory bool
	mode      os.FileMode
}

func testZip(t *testing.T, entries map[string]zipTestEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, entry := range entries {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if entry.directory {
			header.Method = zip.Store
			header.SetMode(os.ModeDir | 0o755)
		} else if entry.mode != 0 {
			header.SetMode(entry.mode)
		} else {
			header.SetMode(0o644)
		}
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestChecksumForRejectsMalformedAndDuplicateEntries(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, value := range []string{
		"bad\n",
		digest + "  ../archive.zip\n",
		digest + "  archive.zip\n" + digest + "  archive.zip\n",
	} {
		if _, err := checksumFor([]byte(value), "archive.zip"); err == nil {
			t.Fatalf("expected malformed checksums to fail: %q", value)
		}
	}
	if got, err := checksumFor([]byte(fmt.Sprintf("%s  archive.zip\n", digest)), "archive.zip"); err != nil || got != digest {
		t.Fatalf("valid checksum failed: %q, %v", got, err)
	}
}
