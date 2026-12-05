package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/fsguard"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type Registry struct {
	runner        processx.Runner
	opts          Options
	mu            sync.Mutex
	cache         map[string]EngineInfo
	inflight      map[string]*discoveryCall
	searchDirsMu  sync.Mutex
	searchDirs    map[string][]string
	diskCacheOnce sync.Once
	diskCacheMu   sync.Mutex
	diskCache     capabilityCacheFile
}

type discoveryCall struct {
	done chan struct{}
	info EngineInfo
}

const capabilityCacheSchema = 5
const imageMagickRasterCacheKey = ImageMagick + ":raster"

type capabilityCacheFile struct {
	SchemaVersion int                             `json:"schema_version"`
	Entries       map[string]capabilityCacheEntry `json:"entries"`
}

type capabilityCacheEntry struct {
	CachedAt     time.Time                   `json:"cached_at"`
	Files        []cacheFileIdentity         `json:"files"`
	Name         string                      `json:"name"`
	Path         string                      `json:"path"`
	ProbePath    string                      `json:"probe_path,omitempty"`
	Version      string                      `json:"version"`
	Managed      bool                        `json:"managed"`
	Capabilities map[media.Format]Capability `json:"capabilities"`
	Muxers       map[media.Format]bool       `json:"copy_targets,omitempty"`
	Codecs       map[media.Format]string     `json:"codecs"`
}

type cacheFileIdentity struct {
	Path             string `json:"path"`
	Size             int64  `json:"size"`
	ModifiedUnixNano int64  `json:"modified_unix_nano"`
}

func NewRegistry(runner processx.Runner, opts Options) *Registry {
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = 24 * time.Hour
	}
	return &Registry{
		runner:     runner,
		opts:       opts,
		cache:      map[string]EngineInfo{},
		inflight:   map[string]*discoveryCall{},
		searchDirs: map[string][]string{},
		diskCache:  capabilityCacheFile{SchemaVersion: capabilityCacheSchema, Entries: map[string]capabilityCacheEntry{}},
	}
}

func (r *Registry) Invalidate(names ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range names {
		delete(r.cache, name)
		if name == ImageMagick {
			delete(r.cache, imageMagickRasterCacheKey)
		}
	}
	r.searchDirsMu.Lock()
	r.searchDirs = map[string][]string{}
	r.searchDirsMu.Unlock()
}
func (r *Registry) Discover(ctx context.Context) Inventory {
	names := []string{ImageMagick, FFmpeg, MuPDF, LibreOffice, Calibre}
	infos := make([]EngineInfo, len(names))
	var wait sync.WaitGroup
	wait.Add(len(names))
	for index, name := range names {
		go func() {
			defer wait.Done()
			infos[index] = r.DiscoverEngine(ctx, name)
		}()
	}
	wait.Wait()
	return Inventory{Engines: infos}
}

func (r *Registry) DiscoverEngine(ctx context.Context, name string) EngineInfo {
	return r.discoverEngine(ctx, name, name, func(ctx context.Context) EngineInfo {
		return r.probeEngine(ctx, name)
	})
}

func (r *Registry) DiscoverEngineForRoute(ctx context.Context, name string, route Route) EngineInfo {
	if name != ImageMagick || runtime.GOOS != "darwin" {
		return r.DiscoverEngine(ctx, name)
	}
	return r.discoverImageMagickForRoute(ctx, route, func() []binaryCandidate {
		return r.binaryCandidates(ImageMagick, "magick")
	})
}

func (r *Registry) discoverImageMagickForRoute(ctx context.Context, route Route, candidates func() []binaryCandidate) EngineInfo {
	mode, key := discoverImageMagickRaster, imageMagickRasterCacheKey
	for _, step := range route.Steps {
		if step.Engine == ImageMagick && step.From == media.SVG {
			mode, key = discoverImageMagickSVG, ImageMagick
			break
		}
	}
	return r.discoverEngine(ctx, ImageMagick, key, func(ctx context.Context) EngineInfo {
		return r.discoverImageMagickCandidates(ctx, candidates(), mode)
	})
}

func (r *Registry) discoverEngine(ctx context.Context, name, key string, probe func(context.Context) EngineInfo) EngineInfo {
	r.mu.Lock()
	if info, ok := r.cache[key]; ok {
		r.mu.Unlock()
		return info
	}
	if call, ok := r.inflight[key]; ok {
		r.mu.Unlock()
		select {
		case <-call.done:
			return call.info
		case <-ctx.Done():
			return EngineInfo{Name: name, Error: ctx.Err().Error(), ErrorKind: FailureTimeout, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}}
		}
	}
	call := &discoveryCall{done: make(chan struct{})}
	r.inflight[key] = call
	r.mu.Unlock()

	info := probe(ctx)

	r.mu.Lock()
	call.info = info
	if info.ErrorKind != FailureTimeout && !info.retryDiscovery {
		r.cache[key] = info
	}
	delete(r.inflight, key)
	close(call.done)
	r.mu.Unlock()
	return info
}

func (r *Registry) probeEngine(ctx context.Context, name string) EngineInfo {
	switch name {
	case ImageMagick:
		return r.discoverImageMagick(ctx)
	case FFmpeg:
		return r.discoverFFmpeg(ctx)
	case MuPDF:
		return r.discoverMuPDF(ctx)
	case LibreOffice:
		return r.discoverLibreOffice(ctx)
	case Calibre:
		return r.discoverCalibre(ctx)
	default:
		return EngineInfo{Name: name, Error: "unknown engine", ErrorKind: FailureProbe, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}}
	}
}

func (r *Registry) Adapter(info EngineInfo) Adapter {
	switch info.Name {
	case ImageMagick:
		return &imageMagickAdapter{runner: r.runner, info: info}
	case FFmpeg:
		return &ffmpegAdapter{runner: r.runner, info: info}
	case MuPDF:
		return &muPDFAdapter{runner: r.runner, info: info}
	case LibreOffice:
		return &libreOfficeAdapter{runner: r.runner, info: info}
	case Calibre:
		return &calibreAdapter{runner: r.runner, info: info}
	default:
		return nil
	}
}

func (r *Registry) AdapterForRoute(route Route, infos map[string]EngineInfo) Adapter {
	return &routeAdapter{runner: r.runner, route: route, infos: infos}
}

func (r *Registry) commandContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, r.opts.Timeout)
}

func (r *Registry) run(parent context.Context, executable string, args ...string) (processx.Result, error) {
	ctx, cancel := r.commandContext(parent)
	defer cancel()
	return r.runner.Run(ctx, nil, executable, args...)
}

type binaryCandidate struct {
	path    string
	managed bool
}

type ffmpegCandidate struct {
	path      string
	probePath string
	managed   bool
}

func (r *Registry) binaryCandidates(engineName string, names ...string) []binaryCandidate {
	var candidates []binaryCandidate
	seen := map[string]bool{}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			candidates = appendCandidate(candidates, seen, path, false)
		}
	}
	for _, path := range systemBinaryPaths(names...) {
		candidates = appendCandidate(candidates, seen, path, false)
	}
	for _, dir := range r.extraSearchDirs(engineName) {
		for _, name := range names {
			candidate := filepath.Join(dir, executableName(name))
			if stat, err := os.Stat(candidate); err == nil && !stat.IsDir() {
				candidates = appendCandidate(candidates, seen, candidate, true)
			}
		}
	}
	return candidates
}

func systemBinaryPaths(names ...string) []string {
	wanted := map[string]bool{}
	for _, name := range names {
		base := strings.ToLower(name)
		base = strings.TrimSuffix(base, ".exe")
		base = strings.TrimSuffix(base, ".com")
		wanted[base] = true
	}
	paths := []string{}
	if runtime.GOOS == "darwin" {
		if wanted["magick"] {
			brew, _ := exec.LookPath("brew")
			for _, path := range darwinHomebrewImageMagickPaths(runtime.GOARCH, brew) {
				if _, err := exec.LookPath(path); err == nil {
					paths = append(paths, path)
				}
			}
		}
		if wanted["soffice"] || wanted["libreoffice"] {
			userHome, _ := os.UserHomeDir()
			candidates := darwinLibreOfficePaths(userHome)
			for _, path := range candidates {
				if stat, err := os.Stat(path); err == nil && !stat.IsDir() {
					paths = append(paths, path)
				}
			}
		}
		return paths
	}
	if runtime.GOOS != "windows" {
		return nil
	}
	programFiles := os.Getenv("ProgramFiles")
	if wanted["magick"] && programFiles != "" {
		matches, _ := filepath.Glob(filepath.Join(programFiles, "ImageMagick-*", "magick.exe"))
		paths = append(paths, matches...)
	}
	if wanted["soffice"] || wanted["libreoffice"] {
		if programFiles != "" {
			path := preferredWindowsLibreOfficeLauncher(filepath.Join(programFiles, "LibreOffice", "program"))
			if path != "" {
				paths = append(paths, path)
			}
		}
		scoopRoots := []string{os.Getenv("SCOOP")}
		if userHome, err := os.UserHomeDir(); err == nil {
			scoopRoots = append(scoopRoots, filepath.Join(userHome, "scoop"))
		}
		for _, root := range scoopRoots {
			if root == "" {
				continue
			}
			path := preferredWindowsLibreOfficeLauncher(filepath.Join(root, "apps", "libreoffice", "current", "LibreOffice", "program"))
			if path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

func darwinHomebrewImageMagickPaths(arch, brewPath string) []string {
	const keg = "opt/imagemagick-full/bin/magick"
	paths := []string{"/opt/homebrew/" + keg, "/usr/local/" + keg}
	if arch == "amd64" {
		paths[0], paths[1] = paths[1], paths[0]
	}
	if bin := filepath.Dir(brewPath); filepath.IsAbs(bin) && filepath.Base(bin) == "bin" {
		candidate := filepath.Join(filepath.Dir(bin), keg)
		if !samePathString(candidate, paths[0]) && !samePathString(candidate, paths[1]) {
			paths = append([]string{candidate}, paths...)
		}
	}
	return paths
}

func preferredWindowsLibreOfficeLauncher(programDir string) string {
	for _, name := range []string{"soffice.com", "soffice.exe"} {
		path := filepath.Join(programDir, name)
		if stat, err := os.Stat(path); err == nil && !stat.IsDir() {
			return path
		}
	}
	return ""
}

func darwinLibreOfficePaths(userHome string) []string {
	paths := []string{"/Applications/LibreOffice.app/Contents/MacOS/soffice"}
	if userHome != "" {
		paths = append(paths, filepath.Join(userHome, "Applications", "LibreOffice.app", "Contents", "MacOS", "soffice"))
	}
	return paths
}

func appendCandidate(candidates []binaryCandidate, seen map[string]bool, path string, managed bool) []binaryCandidate {
	key := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	if seen[key] {
		return candidates
	}
	seen[key] = true
	return append(candidates, binaryCandidate{path: path, managed: managed})
}

func (r *Registry) ffmpegCandidates() []ffmpegCandidate {
	var candidates []ffmpegCandidate
	seen := map[string]bool{}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		if probePath, probeErr := exec.LookPath("ffprobe"); probeErr == nil {
			candidates = appendFFmpegCandidate(candidates, seen, path, probePath, false)
		}
	}
	for _, dir := range r.extraSearchDirs(FFmpeg) {
		path := filepath.Join(dir, executableName("ffmpeg"))
		probePath := filepath.Join(dir, executableName("ffprobe"))
		pathStat, pathErr := os.Stat(path)
		probeStat, probeErr := os.Stat(probePath)
		if pathErr == nil && probeErr == nil && !pathStat.IsDir() && !probeStat.IsDir() {
			candidates = appendFFmpegCandidate(candidates, seen, path, probePath, true)
		}
	}
	return candidates
}

func (r *Registry) extraSearchDirs(engineName string) []string {
	r.searchDirsMu.Lock()
	defer r.searchDirsMu.Unlock()
	if dirs, ok := r.searchDirs[engineName]; ok {
		return append([]string(nil), dirs...)
	}
	dirs := append([]string(nil), r.opts.ExtraSearchDirs...)
	if r.opts.ExtraSearchDirsProvider != nil {
		dirs = append(dirs, r.opts.ExtraSearchDirsProvider()...)
	}
	if r.opts.ManagedSearchDirsProvider != nil {
		dirs = append(dirs, r.opts.ManagedSearchDirsProvider(engineName)...)
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		key := filepath.Clean(dir)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if dir != "" && !seen[key] {
			seen[key] = true
			r.searchDirs[engineName] = append(r.searchDirs[engineName], dir)
		}
	}
	return append([]string(nil), r.searchDirs[engineName]...)
}

func (r *Registry) cachedEngine(name, path, probePath string, managed bool) (EngineInfo, bool) {
	if r.opts.CachePath == "" {
		return EngineInfo{}, false
	}
	files, ok := executableIdentities(path, probePath)
	if !ok {
		return EngineInfo{}, false
	}
	r.diskCacheMu.Lock()
	defer r.diskCacheMu.Unlock()
	r.loadDiskCache()
	entry, ok := r.diskCache.Entries[capabilityCacheKey(name, path, probePath)]
	if !ok || time.Since(entry.CachedAt) > r.opts.CacheTTL || entry.CachedAt.After(time.Now().Add(5*time.Minute)) || !sameIdentities(entry.Files, files) {
		return EngineInfo{}, false
	}
	return EngineInfo{
		Name: name, Available: true, Path: path, ProbePath: probePath, Version: entry.Version,
		Managed: managed, Capabilities: entry.Capabilities, Muxers: entry.Muxers, Codecs: entry.Codecs,
	}, true
}

func (r *Registry) storeCachedEngine(info EngineInfo) {
	if r.opts.CachePath == "" || !info.Available {
		return
	}
	files, ok := executableIdentities(info.Path, info.ProbePath)
	if !ok {
		return
	}
	r.diskCacheMu.Lock()
	defer r.diskCacheMu.Unlock()
	r.loadDiskCache()
	r.diskCache.Entries[capabilityCacheKey(info.Name, info.Path, info.ProbePath)] = capabilityCacheEntry{
		CachedAt: time.Now().UTC(), Files: files, Name: info.Name, Path: info.Path, ProbePath: info.ProbePath,
		Version: info.Version, Managed: info.Managed, Capabilities: info.Capabilities, Muxers: info.Muxers, Codecs: info.Codecs,
	}
	data, err := json.MarshalIndent(r.diskCache, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(r.opts.CachePath)
	if err := fsguard.MkdirAll(dir); err != nil {
		return
	}
	temporary, err := os.CreateTemp(dir, ".capabilities-*.json")
	if err != nil {
		return
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return
	}
	if _, err := temporary.Write(append(data, byte('\n'))); err != nil {
		_ = temporary.Close()
		return
	}
	if err := temporary.Close(); err != nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(r.opts.CachePath)
	}
	_ = os.Rename(temporaryPath, r.opts.CachePath)
}

func (r *Registry) loadDiskCache() {
	r.diskCacheOnce.Do(func() {
		data, err := os.ReadFile(r.opts.CachePath)
		if err != nil {
			return
		}
		var cached capabilityCacheFile
		if json.Unmarshal(data, &cached) == nil && cached.SchemaVersion == capabilityCacheSchema && cached.Entries != nil {
			r.diskCache = cached
		}
	})
}

func capabilityCacheKey(name, path, probePath string) string {
	key := name + "\x00" + filepath.Clean(path) + "\x00" + filepath.Clean(probePath)
	if runtime.GOOS == "windows" {
		return strings.ToLower(key)
	}
	return key
}

func executableIdentities(paths ...string) ([]cacheFileIdentity, bool) {
	seen := map[string]bool{}
	identities := []cacheFileIdentity{}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if !appendIdentity(&identities, seen, path, true) {
			return nil, false
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil && !samePathString(path, resolved) {
			if !appendIdentity(&identities, seen, resolved, true) {
				return nil, false
			}
		}
		for _, shim := range []string{strings.TrimSuffix(path, filepath.Ext(path)) + ".shim", path + ".shim"} {
			_ = appendIdentity(&identities, seen, shim, false)
		}
	}
	sort.Slice(identities, func(i, j int) bool { return identities[i].Path < identities[j].Path })
	return identities, true
}

func appendIdentity(identities *[]cacheFileIdentity, seen map[string]bool, path string, required bool) bool {
	clean := filepath.Clean(path)
	key := clean
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	if seen[key] {
		return true
	}
	info, err := os.Stat(clean)
	if err != nil || !info.Mode().IsRegular() {
		return !required && errors.Is(err, os.ErrNotExist)
	}
	seen[key] = true
	*identities = append(*identities, cacheFileIdentity{Path: key, Size: info.Size(), ModifiedUnixNano: info.ModTime().UnixNano()})
	return true
}

func samePathString(first, second string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(first), filepath.Clean(second))
	}
	return filepath.Clean(first) == filepath.Clean(second)
}

func sameIdentities(first, second []cacheFileIdentity) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

func appendFFmpegCandidate(candidates []ffmpegCandidate, seen map[string]bool, path, probePath string, managed bool) []ffmpegCandidate {
	key := filepath.Clean(path) + "\x00" + filepath.Clean(probePath)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	if seen[key] {
		return candidates
	}
	seen[key] = true
	return append(candidates, ffmpegCandidate{path: path, probePath: probePath, managed: managed})
}

func executableName(name string) string {
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		return name + ".exe"
	}
	return name
}

type imageMagickDiscoveryMode int

const (
	discoverImageMagickFirst imageMagickDiscoveryMode = iota
	discoverImageMagickSVG
	discoverImageMagickRaster
)

func (r *Registry) discoverImageMagick(ctx context.Context) EngineInfo {
	mode := discoverImageMagickFirst
	if runtime.GOOS == "darwin" {
		mode = discoverImageMagickSVG
	}
	return r.discoverImageMagickCandidates(ctx, r.binaryCandidates(ImageMagick, "magick"), mode)
}

func (r *Registry) discoverImageMagickCandidates(ctx context.Context, candidates []binaryCandidate, mode imageMagickDiscoveryMode) EngineInfo {
	if len(candidates) == 0 {
		info := EngineInfo{Name: ImageMagick, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}}
		info.Error = "magick executable not found"
		info.ErrorKind = FailureMissing
		return info
	}
	var failures []string
	timedOut := false
	var svgPNG, svgFallback, rasterFallback EngineInfo
	var usable []EngineInfo
	for _, candidate := range candidates {
		info, err := r.imageMagickCapabilities(ctx, candidate)
		if err == nil {
			if mode == discoverImageMagickFirst {
				return info
			}
			svgSupported := false
			if mode == discoverImageMagickSVG && info.SupportsRead(media.SVG) {
				probeErr := r.probeImageMagickSVG(ctx, info)
				svgSupported = probeErr == nil
				if isDiscoveryTimeout(probeErr) {
					timedOut = true
					failures = append(failures, fmt.Sprintf("%s: SVG compatibility probe: %v", candidate.path, probeErr))
				}
			}
			if svgSupported {
				usable = append(usable, info)
				if info.SupportsWrite(media.PNG) && !svgPNG.Available {
					svgPNG = info
				}
				if !svgFallback.Available {
					svgFallback = info
				}
			} else {
				info.Capabilities = maps.Clone(info.Capabilities)
				delete(info.Capabilities, media.SVG)
				if hasDeclaredPath(ImageMagick, info.Capabilities) {
					if mode == discoverImageMagickSVG {
						info.Recommendation = "SVG requires an ImageMagick build compatible with File2X policy; run file2x deps install imagemagick"
					}
					usable = append(usable, info)
					if !rasterFallback.Available {
						rasterFallback = info
					}
				} else if mode == discoverImageMagickSVG {
					failures = append(failures, fmt.Sprintf("%s: SVG rendering failed under File2X policy", candidate.path))
				} else {
					failures = append(failures, fmt.Sprintf("%s: no supported raster conversion path detected", candidate.path))
				}
			}
		} else {
			failures = append(failures, fmt.Sprintf("%s: %v", candidate.path, err))
			timedOut = timedOut || isDiscoveryTimeout(err)
		}
		if ctx.Err() != nil {
			timedOut = true
			break
		}
	}
	if ctx.Err() == nil {
		for _, info := range []EngineInfo{svgPNG, svgFallback, rasterFallback} {
			if info.Available {
				info.imageMagickCandidates = usable
				info.retryDiscovery = timedOut
				if timedOut && mode == discoverImageMagickSVG && !info.SupportsRead(media.SVG) {
					info.Recommendation = "ImageMagick SVG compatibility probe did not complete; retry the operation"
				}
				return info
			}
		}
	}
	errorKind := FailureProbe
	if timedOut {
		errorKind = FailureTimeout
	}
	return EngineInfo{Name: ImageMagick, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}, Error: strings.Join(failures, "; "), ErrorKind: errorKind}
}

func isDiscoveryTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (r *Registry) imageMagickCapabilities(ctx context.Context, candidate binaryCandidate) (EngineInfo, error) {
	if cached, ok := r.cachedEngine(ImageMagick, candidate.path, "", candidate.managed); ok {
		return cached, nil
	}
	version, err := r.run(ctx, candidate.path, "-version")
	if err != nil {
		return EngineInfo{}, err
	}
	formats, err := r.run(ctx, candidate.path, "-list", "format")
	if err != nil {
		return EngineInfo{}, err
	}
	capabilities := parseImageMagickFormats(formats.Stdout)
	if !hasDeclaredPath(ImageMagick, capabilities) {
		return EngineInfo{}, fmt.Errorf("no supported direct image path detected")
	}
	info := EngineInfo{
		Name: ImageMagick, Available: true, Path: candidate.path, Managed: candidate.managed,
		Version: firstLine(version.Stdout), Capabilities: capabilities, Codecs: map[media.Format]string{},
	}
	r.storeCachedEngine(info)
	return info, nil
}

func (r *Registry) probeImageMagickSVG(ctx context.Context, info EngineInfo) error {
	dir, err := fsguard.MkdirTemp("", ".file2x-svg-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "probe.svg")
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="2" height="2"><rect width="1" height="1" fill="blue"/></svg>`
	if err := os.WriteFile(input, []byte(svg), 0o600); err != nil {
		return err
	}
	env, cleanup, err := imageMagickPolicyEnv(dir)
	if err != nil {
		return err
	}
	defer cleanup()
	ctx, cancel := r.commandContext(ctx)
	defer cancel()
	result, err := r.runner.Run(ctx, env, info.Path, "-background", "none", input, "-format", "%wx%h", "info:")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && strings.TrimSpace(result.Stdout) == "2x2" {
		return nil
	}
	// A local policy can deny INFO writes but still allow SVG rendering to PNG.
	if isDiscoveryTimeout(err) || !info.SupportsWrite(media.PNG) {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected SVG probe dimensions: %q", strings.TrimSpace(result.Stdout))
	}
	output := filepath.Join(dir, "probe.png")
	_, err = r.runner.Run(ctx, env, info.Path, "-background", "none", input, output)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	probe, _, err := nativeOutputImageProbe(output, media.PNG)
	if err != nil {
		return err
	}
	if probe.Width != 2 || probe.Height != 2 {
		return fmt.Errorf("unexpected SVG probe dimensions: %dx%d", probe.Width, probe.Height)
	}
	return nil
}

var modePattern = regexp.MustCompile(`^[r-][w-][+-]$`)

func parseImageMagickFormats(output string) map[media.Format]Capability {
	result := map[media.Format]Capability{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name := strings.ToUpper(strings.TrimSuffix(fields[0], "*"))
		mode := ""
		for _, field := range fields[1:] {
			if modePattern.MatchString(field) {
				mode = field
				break
			}
		}
		if mode == "" {
			continue
		}
		formats := imageFormatsForCoder(name)
		for _, format := range formats {
			result[format] = Capability{Format: format, Read: mode[0] == 'r', Write: mode[1] == 'w'}
		}
	}
	return result
}

func imageFormatsForCoder(name string) []media.Format {
	switch name {
	case "HEIC":
		return []media.Format{media.HEIC, media.HEIF}
	case "HEIF":
		return []media.Format{media.HEIF, media.HEIC}
	case "JPEG", "JPG":
		return []media.Format{media.JPG}
	case "PNG":
		return []media.Format{media.PNG}
	case "WEBP":
		return []media.Format{media.WebP}
	case "AVIF":
		return []media.Format{media.AVIF}
	case "GIF":
		return []media.Format{media.GIF}
	case "TIFF", "TIF":
		return []media.Format{media.TIFF}
	case "BMP":
		return []media.Format{media.BMP}
	case "ICO", "ICON":
		return []media.Format{media.ICO}
	case "PSD":
		return []media.Format{media.PSD}
	case "SVG", "MSVG":
		return []media.Format{media.SVG}
	case "PDF":
		return []media.Format{media.PDF}
	default:
		return nil
	}
}

func (r *Registry) discoverFFmpeg(ctx context.Context) EngineInfo {
	candidates := r.ffmpegCandidates()
	if len(candidates) == 0 {
		return EngineInfo{Name: FFmpeg, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}, Error: "compatible ffmpeg and ffprobe executables not found", ErrorKind: FailureMissing}
	}
	var failures []string
	var copyFallback EngineInfo
	timedOut := false
	for _, candidate := range candidates {
		if cached, ok := r.cachedEngine(FFmpeg, candidate.path, candidate.probePath, candidate.managed); ok {
			if hasDeclaredPath(FFmpeg, cached.Capabilities) {
				return cached
			}
			if hasDeclaredWebMCopyPath(cached) {
				if !copyFallback.Available {
					copyFallback = cached
				}
				continue
			}
		}
		info := EngineInfo{Name: FFmpeg, Path: candidate.path, ProbePath: candidate.probePath, Managed: candidate.managed, Capabilities: map[media.Format]Capability{}, Muxers: map[media.Format]bool{}, Codecs: map[media.Format]string{}}
		versionResult, err := r.run(ctx, candidate.path, "-hide_banner", "-version")
		if err == nil {
			info.Version = firstLine(versionResult.Stdout)
			var formatsResult processx.Result
			formatsResult, err = r.run(ctx, candidate.path, "-hide_banner", "-formats")
			if err == nil {
				var encodersResult processx.Result
				encodersResult, err = r.run(ctx, candidate.path, "-hide_banner", "-encoders")
				if err == nil {
					info.Capabilities, info.Codecs, info.Muxers = parseFFmpegCapabilities(formatsResult.Stdout, encodersResult.Stdout)
					cacheable := true
					if info.SupportsMux(media.WebM) {
						canValidate, probeErr := r.ffprobeHasMatroskaDemuxer(ctx, candidate.probePath)
						cacheable = probeErr == nil
						info.retryDiscovery = !cacheable
						if !canValidate {
							delete(info.Muxers, media.WebM)
							capability := info.Capabilities[media.WebM]
							capability.Write = false
							info.Capabilities[media.WebM] = capability
							if probeErr != nil {
								err = probeErr
							} else {
								err = fmt.Errorf("ffprobe cannot validate WebM output without the Matroska demuxer")
							}
						}
					}
					transcodes := hasDeclaredPath(FFmpeg, info.Capabilities)
					if transcodes || hasDeclaredWebMCopyPath(info) {
						info.Available = true
						if cacheable {
							r.storeCachedEngine(info)
						}
						if transcodes {
							return info
						}
						if !copyFallback.Available {
							copyFallback = info
						}
						continue
					}
					if err == nil {
						err = fmt.Errorf("no supported direct audio or video path detected")
					}
				}
			}
		}
		failures = append(failures, fmt.Sprintf("%s: %v", candidate.path, err))
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			timedOut = true
		}
		if ctx.Err() != nil {
			break
		}
	}
	if copyFallback.Available {
		return copyFallback
	}
	errorKind := FailureProbe
	if timedOut {
		errorKind = FailureTimeout
	}
	return EngineInfo{Name: FFmpeg, Capabilities: map[media.Format]Capability{}, Codecs: map[media.Format]string{}, Error: strings.Join(failures, "; "), ErrorKind: errorKind}
}

func (r *Registry) ffprobeHasMatroskaDemuxer(ctx context.Context, probePath string) (bool, error) {
	result, err := r.run(ctx, probePath, "-hide_banner", "-demuxers")
	if err != nil {
		return false, fmt.Errorf("checking FFprobe WebM support: %w", err)
	}
	demuxers, _ := parseFFmpegFormats(result.Stdout)
	return demuxers["matroska"], nil
}

func hasDeclaredWebMCopyPath(info EngineInfo) bool {
	for _, route := range Routes() {
		for _, step := range route.Steps {
			if step.supportsWebMMuxOnly(info) && info.SupportsRead(step.From) {
				return true
			}
		}
	}
	return false
}

func hasDeclaredPath(engineName string, capabilities map[media.Format]Capability) bool {
	for _, route := range Routes() {
		for _, step := range route.Steps {
			if step.Engine == engineName && capabilities[step.From].Read && capabilities[step.To].Write {
				return true
			}
		}
	}
	return false
}

func parseFFmpegCapabilities(formatsOutput, encodersOutput string) (map[media.Format]Capability, map[media.Format]string, map[media.Format]bool) {
	demuxers, muxers := parseFFmpegFormats(formatsOutput)
	encoders := parseFFmpegEncoders(encodersOutput)
	result := map[media.Format]Capability{}
	codecs := map[media.Format]string{}
	copyTargets := map[media.Format]bool{}
	definitions := []struct {
		format   media.Format
		names    []string
		encoders []string
	}{
		{media.MP3, []string{"mp3"}, []string{"libmp3lame", "mp3"}},
		{media.WAV, []string{"wav"}, []string{"pcm_s16le"}},
		{media.FLAC, []string{"flac"}, []string{"flac"}},
		{media.AAC, []string{"aac", "adts"}, []string{"aac"}},
		{media.OGG, []string{"ogg"}, []string{"libvorbis", "vorbis"}},
		{media.M4A, []string{"mov", "mp4", "m4a"}, []string{"aac"}},
		{media.AIFF, []string{"aiff"}, []string{"pcm_s16be", "pcm_s24be"}},
		{media.Opus, []string{"ogg", "opus"}, []string{"libopus", "opus"}},
		{media.MP4, []string{"mov", "mp4"}, []string{"libx264", "h264", "libopenh264"}},
		{media.MOV, []string{"mov"}, []string{"libx264", "h264", "libopenh264"}},
		{media.MKV, []string{"matroska"}, []string{"libx264", "h264", "libopenh264", "libvpx-vp9", "vp9"}},
		{media.WebM, []string{"webm"}, []string{"libvpx-vp9", "libvpx", "vp9", "vp8"}},
		{media.AVI, []string{"avi"}, []string{"mpeg4", "mjpeg", "libx264", "h264"}},
		{media.MPG, []string{"mpeg", "mpegvideo"}, []string{"mpeg2video", "mpeg1video"}},
	}
	for _, def := range definitions {
		read := containsAny(demuxers, def.names)
		mux := containsAny(muxers, def.names)
		codec := firstAvailable(encoders, def.encoders)
		write := mux && codec != ""
		copyTargets[def.format] = mux
		if def.format.Kind() == media.KindVideo {
			switch def.format {
			case media.WebM:
				write = write && ffmpegWebMAudioCodec(codecs) != ""
			case media.AVI:
				write = write && codecs[media.MP3] != ""
			case media.MPG:
				mp2 := firstAvailable(encoders, []string{"mp2", "mp2fixed"})
				if mp2 != "" {
					codecs[media.Format("_mpg_audio")] = mp2
				}
				write = write && mp2 != ""
			default:
				write = write && codecs[media.AAC] != ""
			}
		}
		result[def.format] = Capability{Format: def.format, Read: read, Write: write}
		if codec != "" {
			codecs[def.format] = codec
		}
	}
	return result, codecs, copyTargets
}

func ffmpegWebMAudioCodec(codecs map[media.Format]string) string {
	if codec := codecs[media.OGG]; codec != "" {
		return codec
	}
	return codecs[media.Opus]
}

func parseFFmpegFormats(output string) (map[string]bool, map[string]bool) {
	demuxers, muxers := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimPrefix(line, "\t")
		line = strings.TrimPrefix(line, " ")
		if len(line) < 4 {
			continue
		}
		if (line[0] != 'D' && line[0] != ' ') || (line[1] != 'E' && line[1] != ' ') {
			continue
		}
		fields := strings.Fields(line[2:])
		if len(fields) == 0 {
			continue
		}
		for _, name := range strings.Split(fields[0], ",") {
			if line[0] == 'D' {
				demuxers[name] = true
			}
			if line[1] == 'E' {
				muxers[name] = true
			}
		}
	}
	return demuxers, muxers
}

func parseFFmpegEncoders(output string) map[string]bool {
	result := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && len(fields[0]) == 6 && strings.ContainsAny(fields[0][:1], "AVS") && fields[0][3] != 'X' {
			result[fields[1]] = true
		}
	}
	return result
}

func containsAny(values map[string]bool, candidates []string) bool {
	for _, value := range candidates {
		if values[value] {
			return true
		}
	}
	return false
}

func firstAvailable(values map[string]bool, candidates []string) string {
	for _, value := range candidates {
		if values[value] {
			return value
		}
	}
	return ""
}

func firstLine(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[0])
}

func (r *Registry) discoverMuPDF(ctx context.Context) EngineInfo {
	capabilities := map[media.Format]Capability{
		media.PDF: {Format: media.PDF, Read: true},
		media.PNG: {Format: media.PNG, Write: true},
		media.SVG: {Format: media.SVG, Write: true},
	}
	return r.discoverSimpleEngine(ctx, MuPDF, []string{"mutool"}, []string{"-v"}, capabilities)
}

func (r *Registry) discoverLibreOffice(ctx context.Context) EngineInfo {
	capabilities := map[media.Format]Capability{
		media.DOCX: {Format: media.DOCX, Read: true},
		media.DOC:  {Format: media.DOC, Read: true},
		media.XLSX: {Format: media.XLSX, Read: true},
		media.XLS:  {Format: media.XLS, Read: true},
		media.PPTX: {Format: media.PPTX, Read: true},
		media.PPT:  {Format: media.PPT, Read: true},
		media.PDF:  {Format: media.PDF, Write: true},
	}
	candidates := r.binaryCandidates(LibreOffice, "soffice.com", "soffice", "libreoffice")
	if len(candidates) == 0 {
		return EngineInfo{Name: LibreOffice, Capabilities: capabilities, Codecs: map[media.Format]string{}, Error: "soffice.com, soffice, or libreoffice executable not found", ErrorKind: FailureMissing}
	}
	var failures []string
	timedOut := false
	for _, candidate := range candidates {
		if cached, ok := r.cachedEngine(LibreOffice, candidate.path, "", candidate.managed); ok {
			return cached
		}
		// Mode 0700 on Unix. On Windows, MkdirTemp applies an owner-only inheritable DACL.
		profile, err := fsguard.MkdirTemp("", ".file2x-libreoffice-probe-")
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: create isolated probe profile: %v", candidate.path, err))
			continue
		}
		probeTimeout := r.opts.Timeout
		if probeTimeout < time.Minute {
			probeTimeout = time.Minute
		}
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		result, runErr := r.runner.Run(probeCtx, nil, candidate.path, "-env:UserInstallation="+fileURI(profile), "--headless", "--version")
		cancel()
		_ = os.RemoveAll(profile)
		if runErr == nil {
			versionText := result.Stdout
			if strings.TrimSpace(versionText) == "" {
				versionText = result.Stderr
			}
			info := EngineInfo{Name: LibreOffice, Available: true, Path: candidate.path, Version: firstLine(versionText), Managed: candidate.managed, Capabilities: capabilities, Codecs: map[media.Format]string{}}
			r.storeCachedEngine(info)
			return info
		}
		failures = append(failures, fmt.Sprintf("%s: %v", candidate.path, runErr))
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
			timedOut = true
		}
		if ctx.Err() != nil {
			break
		}
	}
	errorKind := FailureProbe
	if timedOut {
		errorKind = FailureTimeout
	}
	return EngineInfo{Name: LibreOffice, Capabilities: capabilities, Codecs: map[media.Format]string{}, Error: strings.Join(failures, "; "), ErrorKind: errorKind}
}

const (
	CalibreMinimumVersion     = "9.18.0"
	CalibreRecommendedVersion = "9.18.0"
)

var calibreVersionPattern = regexp.MustCompile(`(?i)(?:calibre\s+)?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][0-9A-Za-z.-]+)?`)

func (r *Registry) discoverCalibre(ctx context.Context) EngineInfo {
	capabilities := map[media.Format]Capability{
		media.EPUB: {Format: media.EPUB, Read: true},
		media.PDF:  {Format: media.PDF, Write: true},
	}
	candidates := r.binaryCandidates(Calibre, "ebook-convert")
	if len(candidates) == 0 {
		return EngineInfo{Name: Calibre, Capabilities: capabilities, Codecs: map[media.Format]string{}, Error: "canonical ebook-convert executable not found", ErrorKind: FailureMissing, Trust: "unknown"}
	}
	var rejected []string
	var untrusted EngineInfo
	for _, candidate := range candidates {
		if !candidate.managed {
			if untrusted.Path == "" {
				untrusted = EngineInfo{Name: Calibre, Path: candidate.path, Managed: false, Capabilities: capabilities, Codecs: map[media.Format]string{}, Trust: "unknown", ErrorKind: FailureTrust, Error: "PATH or system Calibre is not independently attested and is rejected"}
			}
			continue
		}
		trust := TrustInfo{Status: "untrusted", Error: "managed Calibre has no trust provider"}
		if r.opts.TrustProvider != nil {
			trust = r.opts.TrustProvider(Calibre, candidate.path)
		}
		base := EngineInfo{
			Name: Calibre, Path: candidate.path, Managed: true, Capabilities: capabilities, Codecs: map[media.Format]string{},
			Trust: trust.Status, Receipt: trust.Receipt, Source: trust.Source, Signer: trust.Signer,
			Verification: trust.Verification, VerificationReceipt: trust.VerificationReceipt,
			ArtifactSHA256: trust.ArtifactSHA256,
		}
		if trust.Status != "verified" {
			message := trust.Error
			if message == "" {
				message = "managed Calibre receipt is not fully verified"
			}
			rejected = append(rejected, fmt.Sprintf("%s: %s", candidate.path, message))
			continue
		}
		result, err := r.runCalibreVersion(ctx, candidate.path)
		if err != nil {
			rejected = append(rejected, fmt.Sprintf("%s: %v", candidate.path, err))
			continue
		}
		version, prerelease, parseErr := parseCalibreVersion(result.Stdout + "\n" + result.Stderr)
		base.Version = version
		if parseErr != nil {
			base.ErrorKind, base.Error = FailureTrust, parseErr.Error()
			return base
		}
		if prerelease || compareVersion(version, CalibreMinimumVersion) < 0 {
			base.ErrorKind = FailureOld
			base.Error = fmt.Sprintf("Calibre %s is rejected; require stable >= %s", version, CalibreMinimumVersion)
			return base
		}
		base.Available = true
		if compareVersion(version, CalibreRecommendedVersion) < 0 {
			base.Recommendation = "upgrade to the latest stable Calibre release (currently " + CalibreRecommendedVersion + ")"
		}
		return base
	}
	if len(rejected) > 0 {
		return EngineInfo{Name: Calibre, Managed: true, Capabilities: capabilities, Codecs: map[media.Format]string{}, Trust: "untrusted", ErrorKind: FailureTrust, Error: strings.Join(rejected, "; ")}
	}
	return untrusted
}

func (r *Registry) runCalibreVersion(parent context.Context, executable string) (processx.Result, error) {
	specRunner, ok := r.runner.(processx.SpecRunner)
	if !ok {
		return processx.Result{}, errors.New("process runner cannot isolate the Calibre version probe")
	}
	// Mode 0700 on Unix. On Windows, MkdirTemp applies an owner-only inheritable DACL.
	transaction, err := fsguard.MkdirTemp("", "file2x-calibre-probe-")
	if err != nil {
		return processx.Result{}, fmt.Errorf("create Calibre version probe transaction: %w", err)
	}
	defer os.RemoveAll(transaction)
	directories := map[string]string{}
	for _, name := range []string{"config", "cache", "temp", "home"} {
		directories[name] = filepath.Join(transaction, name)
		if err := os.Mkdir(directories[name], 0o700); err != nil {
			return processx.Result{}, fmt.Errorf("create isolated Calibre probe %s directory: %w", name, err)
		}
	}
	ctx, cancel := r.commandContext(parent)
	defer cancel()
	return specRunner.RunSpec(ctx, processx.Spec{
		Dir: transaction, Env: calibreEnvironment(transaction, directories), ReplaceEnv: true,
		MaxOutputBytes: maxCalibreLogBytes, WatchDir: transaction, MaxDiskBytes: 64 << 20,
		Redact: []string{transaction},
	}, executable, "--version")
}

func parseCalibreVersion(output string) (string, bool, error) {
	match := calibreVersionPattern.FindStringSubmatch(strings.TrimSpace(output))
	if len(match) != 4 {
		return "", false, fmt.Errorf("Calibre returned an unparseable version")
	}
	full := match[0]
	version := strings.Join(match[1:4], ".")
	prerelease := strings.ContainsAny(strings.TrimPrefix(full, "calibre "+version), "-+") || strings.Contains(strings.ToLower(output), "alpha") || strings.Contains(strings.ToLower(output), "beta") || strings.Contains(strings.ToLower(output), "rc")
	return version, prerelease, nil
}

func compareVersion(first, second string) int {
	a, b := strings.Split(first, "."), strings.Split(second, ".")
	for index := 0; index < 3; index++ {
		left, _ := strconv.Atoi(a[index])
		right, _ := strconv.Atoi(b[index])
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}

func (r *Registry) discoverSimpleEngine(ctx context.Context, name string, names, versionArgs []string, capabilities map[media.Format]Capability) EngineInfo {
	candidates := r.binaryCandidates(name, names...)
	if len(candidates) == 0 {
		return EngineInfo{Name: name, Capabilities: capabilities, Codecs: map[media.Format]string{}, Error: strings.Join(names, " or ") + " executable not found", ErrorKind: FailureMissing}
	}
	var failures []string
	timedOut := false
	for _, candidate := range candidates {
		if cached, ok := r.cachedEngine(name, candidate.path, "", candidate.managed); ok {
			return cached
		}
		result, err := r.run(ctx, candidate.path, versionArgs...)
		if err == nil {
			versionText := result.Stdout
			if strings.TrimSpace(versionText) == "" {
				versionText = result.Stderr
			}
			info := EngineInfo{Name: name, Available: true, Path: candidate.path, Version: firstLine(versionText), Managed: candidate.managed, Capabilities: capabilities, Codecs: map[media.Format]string{}}
			r.storeCachedEngine(info)
			return info
		}
		failures = append(failures, fmt.Sprintf("%s: %v", candidate.path, err))
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			timedOut = true
		}
		if ctx.Err() != nil {
			break
		}
	}
	errorKind := FailureProbe
	if timedOut {
		errorKind = FailureTimeout
	}
	return EngineInfo{Name: name, Capabilities: capabilities, Codecs: map[media.Format]string{}, Error: strings.Join(failures, "; "), ErrorKind: errorKind}
}

func SortedFormats(capabilities map[media.Format]Capability) []Capability {
	values := make([]Capability, 0, len(capabilities))
	for _, value := range capabilities {
		values = append(values, value)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Format < values[j].Format })
	return values
}
