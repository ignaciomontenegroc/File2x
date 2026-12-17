package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
)

const (
	defaultReleaseAPIURL = "https://api.github.com/repos/ignaciomontenegroc/File2x/releases?per_page=100"
	maxReleaseBytes      = 4 << 20
	maxChecksumBytes     = 1 << 20
	maxArchiveBytes      = 256 << 20
	maxCandidateOutput   = 1 << 20
	releasePageSize      = 100
	maxReleasePages      = 10
)

const (
	StatusUpToDate        = "up_to_date"
	StatusUpdateAvailable = "update_available"
	StatusInstalled       = "installed"
	StatusStaged          = "staged"
	// StatusDevelopmentBuild is reported only by a check on a build without a
	// clean stable release version, which cannot be compared with releases.
	StatusDevelopmentBuild = "development_build"
)

const sourceBuildRemediation = "to update a build made from source, rebuild it from an up-to-date checkout with `go install -trimpath -buildvcs=false ./cmd/file2x`; otherwise install a tagged File2X release manually"

var errNoStableRelease = apperr.New(apperr.KindDependency, "GitHub has no valid stable File2X release")

type Result struct {
	Status         string `json:"status"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	Platform       string `json:"platform"`
	Asset          string `json:"asset,omitempty"`
	Executable     string `json:"executable,omitempty"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type releaseSelection struct {
	version       semanticVersion
	tag           string
	archive       githubAsset
	checksums     githubAsset
	archiveSHA256 string
}

type installer interface {
	Install(context.Context, string, string, string) (string, error)
}

type Service struct {
	currentVersion             string
	currentDirty               bool
	goos                       string
	goarch                     string
	releaseAPIURL              string
	client                     *http.Client
	metadataHosts              map[string]bool
	assetHosts                 map[string]bool
	allowNonstandardHTTPSPorts bool
	executable                 func() (string, error)
	evalSymlinks               func(string) (string, error)
	checkWritable              func(string) error
	runCandidate               func(context.Context, string) (string, error)
	installer                  installer
	tempRoot                   string
}

func NewService(currentVersion string, currentDirty bool) *Service {
	client := &http.Client{Timeout: 5 * time.Minute}
	return &Service{
		currentVersion: currentVersion,
		currentDirty:   currentDirty,
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		releaseAPIURL:  defaultReleaseAPIURL,
		client:         client,
		metadataHosts:  hostSet("api.github.com"),
		assetHosts:     hostSet("github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"),
		executable:     os.Executable,
		evalSymlinks:   filepath.EvalSymlinks,
		checkWritable:  checkDirectoryWritable,
		runCandidate:   candidateVersion,
		installer:      platformInstaller{},
	}
}

func (s *Service) Run(ctx context.Context, check bool) (Result, error) {
	current, versionErr := parseStableVersion(s.currentVersion)
	development := s.currentDirty || versionErr != nil
	if development && !check {
		if s.currentDirty {
			return Result{}, apperr.New(apperr.KindInvalidInput, "cannot safely update a dirty development build, because its source differs from any published release; "+sourceBuildRemediation)
		}
		return Result{}, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("cannot safely update development or invalid build version %q, because it cannot be compared with published releases; %s", s.currentVersion, sourceBuildRemediation))
	}
	if _, _, err := assetContract(s.goos, s.goarch, "v0.0.0"); err != nil {
		return Result{}, apperr.Wrap(apperr.KindMissingCapability, "self-update is unsupported on this platform", err)
	}
	if development {
		return s.checkDevelopmentBuild(ctx)
	}

	release, err := s.latestStableRelease(ctx)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Status:         StatusUpToDate,
		CurrentVersion: s.currentVersion,
		LatestVersion:  release.tag,
		Platform:       s.goos + "/" + s.goarch,
		Asset:          release.archive.Name,
	}
	if compareVersions(current, release.version) >= 0 {
		return result, nil
	}
	result.Status = StatusUpdateAvailable
	if check {
		return result, nil
	}

	target, err := s.installTarget()
	if err != nil {
		return Result{}, err
	}
	result.Executable = target
	workspace, err := fsguard.MkdirTemp(s.tempRoot, "file2x-update-")
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "cannot create a private update directory", err)
	}
	defer os.RemoveAll(workspace)

	checksums, err := s.fetchBytes(ctx, release.checksums.BrowserDownloadURL, s.assetHosts, maxChecksumBytes)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindDependency, "cannot download SHA256SUMS", err)
	}
	expected, err := checksumFor(checksums, release.archive.Name)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "release checksums are malformed", err)
	}
	release.archiveSHA256 = expected
	archivePath := filepath.Join(workspace, release.archive.Name)
	actual, err := s.downloadFile(ctx, release.archive.BrowserDownloadURL, s.assetHosts, maxArchiveBytes, archivePath)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindDependency, "cannot download the File2X release archive", err)
	}
	if !strings.EqualFold(expected, actual) {
		return Result{}, apperr.New(apperr.KindOutputValidation, fmt.Sprintf("release archive checksum mismatch: expected %s, got %s", expected, actual))
	}

	candidate := filepath.Join(workspace, executableName(s.goos))
	if err := extractCandidate(archivePath, candidate, s.goos, s.goarch, release.tag); err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "release archive is unsafe or incompatible", err)
	}
	reported, err := s.runCandidate(ctx, candidate)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "downloaded File2X executable failed validation", err)
	}
	expectedPublicVersion := formatPublicVersion(release.version)
	if reported != expectedPublicVersion {
		return Result{}, apperr.New(apperr.KindOutputValidation, fmt.Sprintf("downloaded File2X executable reports public version %q, expected %q for release %q", reported, expectedPublicVersion, release.tag))
	}

	candidateSHA256, err := hashFile(candidate)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "cannot hash the validated File2X executable", err)
	}
	status, err := s.installer.Install(ctx, candidate, target, candidateSHA256)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.KindOutputValidation, "cannot replace File2X safely", err)
	}
	result.Status = status
	return result, nil
}

// checkDevelopmentBuild answers a read-only check for a build that cannot be
// compared with releases. It reports the latest stable release, if any, so the
// user can decide whether to install it manually; it never selects an update.
func (s *Service) checkDevelopmentBuild(ctx context.Context) (Result, error) {
	result := Result{
		Status:         StatusDevelopmentBuild,
		CurrentVersion: s.currentVersion,
		Platform:       s.goos + "/" + s.goarch,
	}
	release, err := s.latestStableRelease(ctx)
	if errors.Is(err, errNoStableRelease) {
		return result, nil
	}
	if err != nil {
		return Result{}, err
	}
	result.LatestVersion = release.tag
	result.Asset = release.archive.Name
	return result, nil
}

func (s *Service) latestStableRelease(ctx context.Context) (releaseSelection, error) {
	releases, err := s.fetchStableReleasePages(ctx)
	if err != nil {
		return releaseSelection{}, err
	}
	var selected *githubRelease
	var selectedVersion semanticVersion
	for index := range releases {
		release := &releases[index]
		if release.Draft || release.Prerelease || !strings.HasPrefix(release.TagName, "v") {
			continue
		}
		version, parseErr := parseStableVersion(release.TagName)
		if parseErr != nil {
			continue
		}
		if selected == nil || compareVersions(version, selectedVersion) > 0 {
			selected = release
			selectedVersion = version
			continue
		}
		if compareVersions(version, selectedVersion) == 0 && release.TagName == selected.TagName {
			return releaseSelection{}, apperr.New(apperr.KindDependency, "GitHub returned an ambiguous duplicate stable File2X release")
		}
	}
	if selected == nil {
		return releaseSelection{}, errNoStableRelease
	}
	archiveName, _, platformErr := assetContract(s.goos, s.goarch, selected.TagName)
	if platformErr != nil {
		return releaseSelection{}, apperr.Wrap(apperr.KindMissingCapability, "self-update is unsupported on this platform", platformErr)
	}
	archive, checksum, assetErr := selectAssets(selected.Assets, archiveName)
	if assetErr != nil {
		return releaseSelection{}, apperr.Wrap(apperr.KindDependency, "latest stable release assets are incomplete or ambiguous", assetErr)
	}
	if err := validateReleaseAssetURL(archive.BrowserDownloadURL, selected.TagName, archive.Name, s.assetHosts, s.allowNonstandardHTTPSPorts); err != nil {
		return releaseSelection{}, apperr.Wrap(apperr.KindDependency, "release archive URL is untrusted", err)
	}
	if err := validateReleaseAssetURL(checksum.BrowserDownloadURL, selected.TagName, checksum.Name, s.assetHosts, s.allowNonstandardHTTPSPorts); err != nil {
		return releaseSelection{}, apperr.Wrap(apperr.KindDependency, "SHA256SUMS URL is untrusted", err)
	}
	if archive.Size < 0 || archive.Size > maxArchiveBytes || checksum.Size < 0 || checksum.Size > maxChecksumBytes {
		return releaseSelection{}, apperr.New(apperr.KindDependency, "latest stable release declares an oversized asset")
	}
	return releaseSelection{version: selectedVersion, tag: selected.TagName, archive: archive, checksums: checksum}, nil
}

func (s *Service) fetchStableReleasePages(ctx context.Context) ([]githubRelease, error) {
	all := []githubRelease{}
	for page := 1; page <= maxReleasePages; page++ {
		pageURL, err := releasePageURL(s.releaseAPIURL, page)
		if err != nil {
			return nil, apperr.Wrap(apperr.KindDependency, "GitHub release API URL is invalid", err)
		}
		data, err := s.fetchBytes(ctx, pageURL, s.metadataHosts, maxReleaseBytes)
		if err != nil {
			return nil, apperr.Wrap(apperr.KindDependency, "cannot query GitHub releases", err)
		}
		var releases []githubRelease
		decoder := json.NewDecoder(bytes.NewReader(data))
		if err := decoder.Decode(&releases); err != nil {
			return nil, apperr.Wrap(apperr.KindDependency, "GitHub release response is malformed", err)
		}
		if err := requireJSONEOF(decoder); err != nil {
			return nil, apperr.Wrap(apperr.KindDependency, "GitHub release response has trailing data", err)
		}
		all = append(all, releases...)
		if len(releases) < releasePageSize {
			return all, nil
		}
	}
	return nil, apperr.New(apperr.KindDependency, fmt.Sprintf("GitHub release history exceeds the safe pagination limit of %d releases", releasePageSize*maxReleasePages))
}

func releasePageURL(rawURL string, page int) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("per_page", strconv.Itoa(releasePageSize))
	query.Set("page", strconv.Itoa(page))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func (s *Service) installTarget() (string, error) {
	target, err := s.executable()
	if err != nil {
		return "", apperr.Wrap(apperr.KindMissingCapability, "cannot locate the running File2X executable", err)
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return "", apperr.Wrap(apperr.KindMissingCapability, "cannot resolve the running File2X executable", err)
	}
	resolved, err := s.evalSymlinks(target)
	if err != nil {
		return "", apperr.Wrap(apperr.KindMissingCapability, "cannot resolve the running File2X executable", err)
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", apperr.Wrap(apperr.KindMissingCapability, "the running File2X executable is not a safe regular file", err)
	}
	if err := s.checkWritable(filepath.Dir(resolved)); err != nil {
		return "", apperr.Wrap(apperr.KindMissingCapability, "the File2X executable directory is not writable; reinstall File2X in a user-writable directory or change its permissions", err)
	}
	return resolved, nil
}

func (s *Service) fetchBytes(ctx context.Context, rawURL string, allowed map[string]bool, limit int64) ([]byte, error) {
	response, err := s.get(ctx, rawURL, allowed)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.ContentLength > limit {
		return nil, fmt.Errorf("download exceeds %d bytes", limit)
	}
	reader := &io.LimitedReader{R: response.Body, N: limit + 1}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download exceeds %d bytes", limit)
	}
	return data, nil
}

func (s *Service) downloadFile(ctx context.Context, rawURL string, allowed map[string]bool, limit int64, destination string) (string, error) {
	response, err := s.get(ctx, rawURL, allowed)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.ContentLength > limit {
		return "", fmt.Errorf("download exceeds %d bytes", limit)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	limited := &io.LimitedReader{R: response.Body, N: limit + 1}
	written, copyErr := io.Copy(io.MultiWriter(file, hash), limited)
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || written > limit {
		_ = os.Remove(destination)
		if copyErr != nil {
			return "", copyErr
		}
		if syncErr != nil {
			return "", syncErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return "", fmt.Errorf("download exceeds %d bytes", limit)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *Service) get(ctx context.Context, rawURL string, allowed map[string]bool) (*http.Response, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("download URL is malformed")
	}
	if err := validateHTTPSURL(parsed, allowed, s.allowNonstandardHTTPSPorts); err != nil {
		return nil, err
	}
	client := *s.client
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if err := validateHTTPSURL(request.URL, allowed, s.allowNonstandardHTTPSPorts); err != nil {
			return fmt.Errorf("redirected to an untrusted URL: %w", err)
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("User-Agent", "file2x-self-update")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.Request == nil || validateHTTPSURL(response.Request.URL, allowed, s.allowNonstandardHTTPSPorts) != nil {
		response.Body.Close()
		return nil, errors.New("download completed on an untrusted URL")
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("download returned HTTP %d", response.StatusCode)
	}
	return response, nil
}

func selectAssets(assets []githubAsset, archiveName string) (githubAsset, githubAsset, error) {
	var archive, checksums githubAsset
	archiveCount, checksumCount := 0, 0
	for _, asset := range assets {
		switch asset.Name {
		case archiveName:
			archive, archiveCount = asset, archiveCount+1
		case "SHA256SUMS":
			checksums, checksumCount = asset, checksumCount+1
		}
	}
	if archiveCount != 1 || checksumCount != 1 {
		return githubAsset{}, githubAsset{}, fmt.Errorf("expected one %s and one SHA256SUMS asset", archiveName)
	}
	return archive, checksums, nil
}

func validateReleaseAssetURL(rawURL, tag, name string, allowed map[string]bool, allowTestPorts bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("asset URL must be a credential-free HTTPS URL without a query or fragment")
	}
	if err := validateHTTPSURL(parsed, allowed, allowTestPorts); err != nil {
		return err
	}
	if strings.EqualFold(parsed.Hostname(), "github.com") {
		expected := "/ignaciomontenegroc/File2x/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name)
		if parsed.EscapedPath() != expected {
			return errors.New("asset URL does not belong to the selected File2X release")
		}
	}
	return nil
}

func validateHTTPSURL(parsed *url.URL, allowed map[string]bool, allowTestPorts bool) error {
	if parsed == nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Hostname() == "" {
		return errors.New("download URL must be an absolute credential-free HTTPS URL")
	}
	if port := parsed.Port(); !allowTestPorts && port != "" && port != "443" {
		return fmt.Errorf("download URL uses unapproved HTTPS port %q", port)
	}
	if !allowed[strings.ToLower(parsed.Hostname())] {
		return fmt.Errorf("unapproved download host %q", parsed.Hostname())
	}
	return nil
}

func checksumFor(data []byte, filename string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	checksums := map[string]string{}
	for _, line := range lines {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return "", fmt.Errorf("invalid checksum line %q", line)
		}
		checksumName := strings.TrimPrefix(fields[1], "*")
		if len(fields[0]) != 64 || strings.ContainsAny(checksumName, "/\\") || checksumName != filepath.Base(checksumName) {
			return "", fmt.Errorf("invalid checksum line %q", line)
		}
		if _, err := hex.DecodeString(fields[0]); err != nil {
			return "", fmt.Errorf("invalid checksum digest: %w", err)
		}
		name := checksumName
		if _, exists := checksums[name]; exists {
			return "", fmt.Errorf("duplicate checksum for %q", name)
		}
		checksums[name] = strings.ToLower(fields[0])
	}
	digest, ok := checksums[filename]
	if !ok {
		return "", fmt.Errorf("SHA256SUMS does not contain %q", filename)
	}
	return digest, nil
}

func candidateVersion(ctx context.Context, candidate string) (string, error) {
	command := exec.CommandContext(ctx, candidate, "version", "--json")
	var stdout, stderr limitedBuffer
	stdout.limit = maxCandidateOutput
	stderr.limit = 64 << 10
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("candidate version command failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var response struct {
		OK      bool   `json:"ok"`
		Command string `json:"command"`
		Data    struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return "", fmt.Errorf("candidate returned malformed JSON: %w", err)
	}
	if err := requireJSONEOF(decoder); err != nil {
		return "", err
	}
	if !response.OK || response.Command != "version" || response.Data.Version == "" {
		return "", errors.New("candidate returned an invalid version envelope")
	}
	return response.Data.Version, nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int64
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if int64(b.Len()+len(data)) > b.limit {
		remaining := int(b.limit) - b.Len()
		if remaining > 0 {
			_, _ = b.Buffer.Write(data[:remaining])
		}
		return remaining, errors.New("process output exceeded limit")
	}
	return b.Buffer.Write(data)
}

func requireJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

func assetContract(goos, goarch, tag string) (string, string, error) {
	extension := "tar.gz"
	switch {
	case goos == "windows" && goarch == "amd64":
		extension = "zip"
	case goos == "darwin" && (goarch == "amd64" || goarch == "arm64"):
	case goos == "linux" && (goarch == "amd64" || goarch == "arm64"):
	default:
		return "", "", fmt.Errorf("unsupported platform %s/%s", goos, goarch)
	}
	base := "file2x_" + tag + "_" + goos + "_" + goarch
	return base + "." + extension, base, nil
}

func executableName(goos string) string {
	if goos == "windows" {
		return "file2x.exe"
	}
	return "file2x"
}

func checkDirectoryWritable(directory string) error {
	probe, err := os.CreateTemp(directory, ".file2x-update-write-test-")
	if err != nil {
		return err
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Remove(name)
}

func hostSet(hosts ...string) map[string]bool {
	result := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		result[strings.ToLower(host)] = true
	}
	return result
}

func deadlineArgument(ctx context.Context) string {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Minute)
	}
	return strconv.FormatInt(deadline.UnixMilli(), 10)
}
