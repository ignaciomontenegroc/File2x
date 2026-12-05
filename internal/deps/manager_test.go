package deps

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type recordingSpecRunner struct {
	called     int
	deadline   bool
	spec       processx.Spec
	executable string
	args       []string
}

func (r *recordingSpecRunner) RunSpec(ctx context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	r.called++
	_, r.deadline = ctx.Deadline()
	r.spec = spec
	r.executable = executable
	r.args = append([]string(nil), args...)
	output := filepath.Join(args[0], "Calibre Portable", "Calibre", "ebook-convert.exe")
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		return processx.Result{}, err
	}
	if err := os.WriteFile(output, []byte("verified test executable"), 0o600); err != nil {
		return processx.Result{}, err
	}
	return processx.Result{}, nil
}

func TestDownloadRejectsInvalidChecksumAndRemovesArtifact(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("artifact")) }))
	defer server.Close()
	manager := NewManager(t.TempDir())
	manager.client = server.Client()
	destination := filepath.Join(t.TempDir(), "download")
	err := manager.download(context.Background(), server.URL, destination, string(make([]byte, 64)))
	if err == nil {
		t.Fatal("expected checksum mismatch")
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatal("invalid download was retained")
	}
}

func TestCalibreInstallRejectsUserManifestBeforeDownload(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	manifest := Manifest{SchemaVersion: 1, Entries: []Entry{{
		Engine: "calibre", Version: "9.18.0", OS: runtime.GOOS, Arch: runtime.GOARCH,
		URL: server.URL + "/9.18.0/calibre-9.18.0.zip", SHA256: strings.Repeat("a", 64), Archive: "zip",
		Executables: []string{"ebook-convert"}, Source: server.URL + "/9.18.0/release", License: "GPL-3.0-only",
		Signer: "claimed signer", Verification: "verified_package_manifest", VerificationReceipt: "manifest-sha256:" + strings.Repeat("c", 64),
	}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(t.TempDir(), "calibre.json")
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(t.TempDir())
	manager.client = server.Client()
	err = func() error {
		_, installErr := manager.Install(context.Background(), "calibre", manifestPath)
		return installErr
	}()
	if apperr.KindOf(err) != apperr.KindCalibreUntrusted {
		t.Fatalf("expected untrusted Calibre error, got %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("untrusted manifest triggered %d download requests", requests.Load())
	}
}

func TestBuiltInCalibreManifestPinsOfficialSignedArtifact(t *testing.T) {
	manifest, err := LoadManifest("")
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := selectEntry(manifest, "calibre", "windows", "amd64")
	if !ok {
		t.Fatal("built-in manifest is missing Calibre for windows/amd64")
	}
	if err := validateEntry(entry); err != nil {
		t.Fatalf("built-in Calibre entry is invalid: %v", err)
	}
	if entry.Version != "9.18.0" || entry.Archive != "calibre-portable" || entry.Verification != "pinned_artifact" {
		t.Fatalf("unexpected Calibre manifest entry: %+v", entry)
	}
	if strings.Contains(entry.Verification, "official_signature") || strings.Contains(entry.Signer, "Authenticode") || strings.Contains(entry.VerificationReceipt, "authenticode-sha256:") {
		t.Fatalf("built-in Calibre pin still claims an Authenticode check: %+v", entry)
	}
	if entry.SHA256 != "bb3b5423e1d64a735322a006edce15c6fb012980c2c5e55c1c45eaeba21a28dc" {
		t.Fatalf("unexpected Calibre artifact identity: %s", entry.SHA256)
	}
	if entry.VerificationReceipt != "recorded-certificate-sha256:fb00bd64af9d346ec285b4de138161048493e5881c422b0f73ebd59f2a6c2be1" {
		t.Fatalf("unexpected Calibre verification receipt: %s", entry.VerificationReceipt)
	}
	if entry.PayloadSHA256 != "fb092c2546c3d4a90f5f0618c9081d432d4c695efc62814bf24762ade4f6d213" {
		t.Fatalf("unexpected Calibre payload digest: %s", entry.PayloadSHA256)
	}
}

func TestCalibrePortableExtractionUsesFixedDirectInvocation(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("Calibre portable extraction is Windows amd64 only")
	}
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	payload := filepath.Join(staging, "payload")
	if err := os.MkdirAll(payload, 0o700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(staging, "download.exe")
	runner := &recordingSpecRunner{}
	manager := NewManager(filepath.Join(root, "file2x-home"))
	manager.runner = runner
	entry := Entry{Engine: "calibre", OS: "windows", Arch: "amd64", Archive: "calibre-portable"}
	if err := manager.extractEntry(context.Background(), entry, archive, payload, staging); err != nil {
		t.Fatal(err)
	}
	if runner.called != 1 || !runner.deadline {
		t.Fatalf("expected one time-bounded direct invocation, got calls=%d deadline=%v", runner.called, runner.deadline)
	}
	if runner.executable != archive || len(runner.args) != 1 || runner.args[0] == payload {
		t.Fatalf("unexpected invocation: %q %#v", runner.executable, runner.args)
	}
	installerStaging := runner.args[0]
	if runner.spec.Dir != installerStaging || !runner.spec.ReplaceEnv || runner.spec.WatchDir != installerStaging {
		t.Fatalf("unexpected process specification: %+v", runner.spec)
	}
	if runner.spec.MaxOutputBytes != maxInstallerLogBytes || runner.spec.MaxDiskBytes != maxExtractedBytes {
		t.Fatalf("unexpected installer limits: %+v", runner.spec)
	}
	environment := map[string]string{}
	for _, assignment := range runner.spec.Env {
		key, value, ok := strings.Cut(assignment, "=")
		if !ok || environment[key] != "" {
			t.Fatalf("invalid or duplicate environment assignment %q", assignment)
		}
		environment[key] = value
	}
	expectedKeys := []string{"ALLUSERSPROFILE", "APPDATA", "HOME", "LOCALAPPDATA", "PATH", "ProgramData", "SystemDrive", "SystemRoot", "TEMP", "TMP", "USERPROFILE", "WINDIR"}
	actualKeys := make([]string, 0, len(environment))
	for key := range environment {
		actualKeys = append(actualKeys, key)
	}
	sort.Strings(actualKeys)
	sort.Strings(expectedKeys)
	if !reflect.DeepEqual(actualKeys, expectedKeys) {
		t.Fatalf("unexpected replacement environment keys: %v", actualKeys)
	}
	for _, key := range []string{"ALLUSERSPROFILE", "APPDATA", "HOME", "LOCALAPPDATA", "ProgramData", "TEMP", "TMP", "USERPROFILE"} {
		if !safeChild(installerStaging, environment[key]) {
			t.Fatalf("%s escaped installer staging: %s", key, environment[key])
		}
	}
	if environment["SystemDrive"] != installerStaging {
		t.Fatalf("SystemDrive was not redirected into installer staging: %s", environment["SystemDrive"])
	}
	expectedPath := []string{filepath.Join(environment["SystemRoot"], "System32"), environment["SystemRoot"], filepath.Join(installerStaging, "empty-path")}
	if actualPath := filepath.SplitList(environment["PATH"]); !reflect.DeepEqual(actualPath, expectedPath) {
		t.Fatalf("unexpected installer PATH: %v", actualPath)
	}
	if len(filepath.Join(installerStaging, "Calibre Portable")) > 58 {
		t.Fatalf("installer transaction exceeds upstream path limit: %s", installerStaging)
	}
	if _, err := os.Stat(filepath.Join(payload, "Calibre Portable", "Calibre", "ebook-convert.exe")); err != nil {
		t.Fatalf("verified payload was not copied into managed staging: %v", err)
	}
}

func TestDownloadAcceptsMatchingChecksum(t *testing.T) {
	payload := []byte("artifact")
	digest := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) }))
	defer server.Close()
	manager := NewManager(t.TempDir())
	manager.client = server.Client()
	destination := filepath.Join(t.TempDir(), "download")
	if err := manager.download(context.Background(), server.URL, destination, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadBlocksUnapprovedRedirectBeforeRequest(t *testing.T) {
	var finalHits atomic.Int32
	final := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		finalHits.Add(1)
		_, _ = w.Write([]byte("artifact"))
	}))
	defer final.Close()
	unapproved := strings.Replace(final.URL, "127.0.0.1", "localhost", 1)

	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, unapproved, http.StatusFound)
	}))
	defer redirect.Close()

	manager := NewManager(t.TempDir())
	manager.client = redirect.Client()
	destination := filepath.Join(t.TempDir(), "download")
	err := manager.download(context.Background(), redirect.URL, destination, strings.Repeat("0", 64))
	if err == nil || !strings.Contains(err.Error(), "unapproved host") {
		t.Fatalf("expected unapproved redirect rejection, got %v", err)
	}
	if finalHits.Load() != 0 {
		t.Fatal("request reached the unapproved redirect host")
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatal("blocked redirect created an artifact")
	}
}

func TestDownloadRejectsOversizedContentLengthBeforeWriting(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(maxDownloadBytes+1, 10))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	manager := NewManager(t.TempDir())
	manager.client = server.Client()
	destination := filepath.Join(t.TempDir(), "download")
	err := manager.download(context.Background(), server.URL, destination, strings.Repeat("0", 64))
	if err == nil {
		t.Fatal("expected oversized download rejection")
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatal("oversized download created an artifact")
	}
}

func TestExtractZIPRejectsTraversal(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "bad.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create("../escape.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte("bad"))
	_ = writer.Close()
	_ = file.Close()
	if err := extractZIP(archive, t.TempDir()); err == nil {
		t.Fatal("expected traversal rejection")
	}
}

func TestExtractionBudgetRejectsExpansionAndEntryFloods(t *testing.T) {
	budget := &extractionBudget{maxEntries: 1, maxBytes: 4}
	if err := budget.nextEntry(); err != nil {
		t.Fatal(err)
	}
	if err := budget.copy(io.Discard, strings.NewReader("12345")); err == nil {
		t.Fatal("expected extracted-size rejection")
	}
	if err := budget.nextEntry(); err == nil {
		t.Fatal("expected entry-count rejection")
	}
}

func TestValidateEntryRequiresHTTPSAndDigest(t *testing.T) {
	entry := Entry{Engine: "ffmpeg", Version: "1", OS: "windows", Arch: "amd64", URL: "http://example.com/file.zip", SHA256: string(make([]byte, 64)), Archive: "zip", Executables: []string{"ffmpeg.exe"}, Source: "source", License: "license"}
	if err := validateEntry(entry); err == nil {
		t.Fatal("expected invalid URL or digest")
	}
}

func TestInstallStatusAndRemoveManagedDependency(t *testing.T) {
	ffmpegName, ffprobeName := "ffmpeg", "ffprobe"
	if runtime.GOOS == "windows" {
		ffmpegName, ffprobeName = "ffmpeg.exe", "ffprobe.exe"
	}
	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	for _, name := range []string{ffmpegName, ffprobeName} {
		entry, err := zipWriter.Create("package/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte("test executable")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive.Bytes())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive.Bytes())
	}))
	defer server.Close()
	manifest := Manifest{SchemaVersion: 1, Entries: []Entry{{
		Engine: "ffmpeg", Version: "test-1", OS: runtime.GOOS, Arch: runtime.GOARCH,
		URL: server.URL + "/releases/test-1/artifact.zip", SHA256: hex.EncodeToString(digest[:]), Archive: "zip",
		Executables: []string{ffmpegName, ffprobeName}, Source: server.URL + "/releases/test-1", License: "test only",
	}}}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(manifestPath, manifestData, 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	manager := NewManager(root)
	manager.client = server.Client()
	install := manager.Install
	if runtime.GOOS == "linux" {
		install = manager.installReviewedManifest
	}
	receipt, err := install(context.Background(), "ffmpeg", manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Engine != "ffmpeg" || len(receipt.Executables) != 2 || receipt.ManifestTrust != TrustUserReviewed || len(receipt.Files) != 2 {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	status, err := manager.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Managed) != 1 || len(status.BinDirs) != 1 || filepath.Base(status.BinDirs[0]) != "bin" || len(status.Audits) != 1 || status.Audits[0].Status != AuditWarning {
		t.Fatalf("unexpected status: %+v", status)
	}
	unrelatedPath := filepath.Join(root, "managed", "unrelated", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(unrelatedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unrelatedPath, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Remove("ffmpeg"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "managed", "ffmpeg")); !os.IsNotExist(err) {
		t.Fatal("managed engine was not removed")
	}
	if data, err := os.ReadFile(unrelatedPath); err != nil || string(data) != "keep" {
		t.Fatalf("unrelated managed data changed: %q, %v", data, err)
	}
}

func TestLinuxManagedInstallPolicyRequiresNativePackageManager(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-specific managed installation policy")
	}
	manager := NewManager(t.TempDir())
	_, err := manager.Install(context.Background(), "ffmpeg", filepath.Join(t.TempDir(), "manifest.json"))
	if apperr.KindOf(err) != apperr.KindDependency || !strings.Contains(err.Error(), "native package manager") {
		t.Fatalf("error = %v, want native package manager dependency error", err)
	}
}

func TestLinuxGuidanceIsDistributionAppropriate(t *testing.T) {
	cases := map[string]string{
		"ID=ubuntu\nID_LIKE=debian\n": "apt-get",
		"ID=fedora\n":                 "dnf install",
		"ID=arch\n":                   "pacman -S",
		"ID=alpine\n":                 "apk add",
		"ID=opensuse\nID_LIKE=suse\n": "zypper install",
	}
	for osRelease, expected := range cases {
		if guidance := linuxGuidanceFor(osRelease); !strings.Contains(guidance, expected) {
			t.Errorf("expected %q in %q", expected, guidance)
		}
	}
}
