package engine

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

func TestParseFFmpegCapabilitiesPreservesMuxerColumns(t *testing.T) {
	formats := "Formats:\n D   aac\n  E  adts\n DE  flac\n DE  mp3\n DE  ogg\n DE  wav\n DE  matroska\n  E  mov,mp4\n  E  webm\n"
	encoders := "Encoders:\n A....D aac native\n A....D flac native\n A....D libmp3lame mp3\n A....D libvorbis vorbis\n A....D pcm_s16le pcm\n V....D libx264 h264\n V....D libvpx-vp9 vp9\n"
	capabilities, codecs, muxers := parseFFmpegCapabilities(formats, encoders)
	for _, format := range []media.Format{media.AAC, media.FLAC, media.MP3, media.OGG, media.WAV, media.MP4, media.MOV, media.MKV, media.WebM} {
		if !capabilities[format].Write {
			t.Errorf("expected %s write support", format)
		}
	}
	if codecs[media.MP4] != "libx264" || codecs[media.WebM] != "libvpx-vp9" {
		t.Fatalf("unexpected codecs: %+v", codecs)
	}
	if !muxers[media.MP4] || !muxers[media.MKV] || !muxers[media.WebM] {
		t.Fatalf("unexpected muxer capabilities: %+v", muxers)
	}
}

func TestFFmpegVorbisAndOpusCapabilities(t *testing.T) {
	formats := "Formats:\n D   aac\n DE  ogg\n DE  matroska,webm\n"
	encoders := "Encoders:\n A..X.D vorbis experimental\n A..X.D opus experimental\n V....D libvpx-vp9 vp9\n"
	for _, tc := range []struct {
		name, externalEncoders, oggCodec, opusCodec string
	}{
		{name: "experimental only"},
		{name: "stock Homebrew", externalEncoders: " A....D libopus opus\n", opusCodec: "libopus"},
		{name: "full Homebrew", externalEncoders: " A....D libopus opus\n A....D libvorbis vorbis\n", oggCodec: "libvorbis", opusCodec: "libopus"},
		{name: "Vorbis without Opus", externalEncoders: " A....D libvorbis vorbis\n", oggCodec: "libvorbis"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps, codecs, muxers := parseFFmpegCapabilities(formats, encoders+tc.externalEncoders)
			for format, wantCodec := range map[media.Format]string{media.OGG: tc.oggCodec, media.Opus: tc.opusCodec} {
				if !caps[format].Read || !muxers[format] || caps[format].Write != (wantCodec != "") || codecs[format] != wantCodec {
					t.Errorf("%s: capability=%+v, muxer=%t, codec=%q; want read and mux support, codec %q", format, caps[format], muxers[format], codecs[format], wantCodec)
				}
			}
			if want := tc.oggCodec != "" || tc.opusCodec != ""; caps[media.WebM].Write != want {
				t.Errorf("WebM write=%t, want %t", caps[media.WebM].Write, want)
			}
		})
	}
}

func TestVideoTargetsRequireCompatibleAudioEncoder(t *testing.T) {
	formats := "Formats:\n D   matroska,webm\n  E  matroska\n  E  mov,mp4\n  E  webm\n"
	encoders := "Encoders:\n V....D libx264 h264\n V....D libvpx-vp9 vp9\n"
	capabilities, _, muxers := parseFFmpegCapabilities(formats, encoders)
	for _, format := range []media.Format{media.MP4, media.MOV, media.MKV, media.WebM} {
		if capabilities[format].Write {
			t.Errorf("advertised %s without a compatible audio encoder", format)
		}
	}
	if !muxers[media.MP4] || !muxers[media.MKV] || !muxers[media.WebM] {
		t.Fatalf("muxers should remain available without encoders: %+v", muxers)
	}
}

func TestFFmpegDiscoversWebMCopyFallback(t *testing.T) {
	systemDir, managedDir := t.TempDir(), t.TempDir()
	systemPath := createTestExecutable(t, systemDir, "ffmpeg")
	managedPath := createTestExecutable(t, managedDir, "ffmpeg")
	systemProbe := createTestExecutable(t, systemDir, "ffprobe")
	createTestExecutable(t, managedDir, "ffprobe")
	t.Setenv("PATH", systemDir)
	opts := Options{CachePath: filepath.Join(t.TempDir(), "capabilities.json")}
	ctx := context.Background()

	runner := &ffmpegDiscoveryRunner{}
	info := NewRegistry(runner, opts).DiscoverEngine(ctx, FFmpeg)
	if !info.Available || !sameExecutable(info.Path, systemPath) || !info.SupportsMux(media.WebM) || info.SupportsWrite(media.WebM) {
		t.Fatalf("expected a WebM copy fallback, got %+v", info)
	}

	runner = &ffmpegDiscoveryRunner{}
	info = NewRegistry(runner, opts).DiscoverEngine(ctx, FFmpeg)
	if !info.Available || !sameExecutable(info.Path, systemPath) || runner.calls != 0 {
		t.Fatalf("expected a cached WebM copy fallback, got %+v after %d probes", info, runner.calls)
	}

	opts.ExtraSearchDirs = []string{managedDir}
	runner = &ffmpegDiscoveryRunner{fullPath: managedPath}
	info = NewRegistry(runner, opts).DiscoverEngine(ctx, FFmpeg)
	if !info.Available || !info.Managed || !sameExecutable(info.Path, managedPath) || !info.SupportsWrite(media.WebM) || runner.calls != 4 {
		t.Fatalf("cached fallback must not mask a full build: %+v after %d probes", info, runner.calls)
	}

	runner = &ffmpegDiscoveryRunner{noMatroskaProbe: systemProbe}
	info = NewRegistry(runner, Options{}).DiscoverEngine(ctx, FFmpeg)
	if !info.Available || !info.SupportsWrite(media.MP4) || info.SupportsMux(media.WebM) || info.SupportsWrite(media.WebM) {
		t.Fatalf("FFprobe without Matroska must disable WebM output without affecting MP4: %+v", info)
	}
}

func TestFFmpegRetriesWebMDiscoveryAfterProbeTimeout(t *testing.T) {
	systemDir := t.TempDir()
	systemPath := createTestExecutable(t, systemDir, "ffmpeg")
	createTestExecutable(t, systemDir, "ffprobe")
	t.Setenv("PATH", systemDir)
	opts := Options{CachePath: filepath.Join(t.TempDir(), "capabilities.json")}
	runner := &ffmpegDiscoveryRunner{fullPath: systemPath, mp4: true, timeoutDemuxers: true}
	ctx := context.Background()
	registry := NewRegistry(runner, opts)
	info := registry.DiscoverEngine(ctx, FFmpeg)
	if !info.Available || !info.SupportsWrite(media.MP4) || info.SupportsMux(media.WebM) {
		t.Fatalf("expected MP4 but not WebM while FFprobe is timing out: %+v", info)
	}
	runner.timeoutDemuxers = false
	info = registry.DiscoverEngine(ctx, FFmpeg)
	if !info.SupportsMux(media.WebM) || !info.SupportsWrite(media.WebM) {
		t.Fatalf("expected WebM after FFprobe recovered: %+v", info)
	}
	calls := runner.calls
	if cached := NewRegistry(runner, opts).DiscoverEngine(ctx, FFmpeg); !cached.SupportsWrite(media.WebM) || runner.calls != calls {
		t.Fatalf("expected recovered WebM capabilities to be cached: %+v", cached)
	}
}

type ffmpegDiscoveryRunner struct {
	fullPath, noMatroskaProbe string
	mp4, timeoutDemuxers      bool
	calls                     int
}

func (r *ffmpegDiscoveryRunner) Run(_ context.Context, _ []string, executable string, args ...string) (processx.Result, error) {
	r.calls++
	switch {
	case slices.Equal(args, []string{"-hide_banner", "-version"}):
		return processx.Result{Stdout: "ffmpeg version 9.0.2"}, nil
	case slices.Equal(args, []string{"-hide_banner", "-formats"}):
		if r.mp4 || r.noMatroskaProbe != "" {
			return processx.Result{Stdout: "Formats:\n D  mov,mp4\n  E mp4\n  E webm\n"}, nil
		}
		return processx.Result{Stdout: "Formats:\n D  matroska,webm\n  E webm\n"}, nil
	case slices.Equal(args, []string{"-hide_banner", "-encoders"}):
		encoders := "Encoders:\n A..X.. opus Opus\n A..X.. vorbis Vorbis\n"
		if r.mp4 || r.noMatroskaProbe != "" {
			encoders += " V..... libx264 H.264\n A..... aac AAC\n"
		}
		if sameExecutable(executable, r.fullPath) || r.noMatroskaProbe != "" {
			encoders += " V..... libvpx-vp9 VP9\n A..... libopus Opus\n"
		}
		return processx.Result{Stdout: encoders}, nil
	case slices.Equal(args, []string{"-hide_banner", "-demuxers"}):
		if r.timeoutDemuxers {
			return processx.Result{}, context.DeadlineExceeded
		}
		if sameExecutable(executable, r.noMatroskaProbe) {
			return processx.Result{Stdout: " D  mov,mp4\n"}, nil
		}
		return processx.Result{Stdout: " D  matroska,webm\n"}, nil
	default:
		return processx.Result{}, errors.New("unexpected FFmpeg probe")
	}
}

func TestBuildArgumentsKeepsPathsAsSingleArguments(t *testing.T) {
	info := EngineInfo{Name: FFmpeg, Codecs: map[media.Format]string{media.MP3: "libmp3lame"}}
	input := `C:\media folder\$(not-shell).wav`
	output := `C:\output folder\result.mp3`
	args, err := BuildArguments(info, input, output, media.WAV, media.MP3)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, "file:"+filepath.ToSlash(input)) || !slices.Contains(args, "file:"+filepath.ToSlash(output)) {
		t.Fatalf("paths were not preserved as arguments: %#v", args)
	}
	if !containsAdjacent(args, "-protocol_whitelist", "file") || !containsAdjacent(args, "-f", "wav") {
		t.Fatalf("local demuxer contract missing: %#v", args)
	}
	if slices.Contains(args, "cmd") || slices.Contains(args, "sh") || slices.Contains(args, "-c") {
		t.Fatalf("unexpected shell argument: %#v", args)
	}
}

func TestParseImageMagickFormats(t *testing.T) {
	capabilities := parseImageMagickFormats("      AVIF* HEIC      rw+   AV1 Image File Format\n      HEIC* HEIC      rw+   High Efficiency Image Format\n      JPEG* JPEG      rw-   Joint Photographic Experts Group\n")
	for _, format := range []media.Format{media.AVIF, media.HEIC, media.HEIF, media.JPG} {
		if !capabilities[format].Read || !capabilities[format].Write {
			t.Errorf("expected read/write for %s: %+v", format, capabilities[format])
		}
	}
}

func TestBinaryCandidatesPreferSystemInstallation(t *testing.T) {
	systemDir, managedDir := t.TempDir(), t.TempDir()
	name := "file2x-discovery-test"
	createTestExecutable(t, systemDir, name)
	createTestExecutable(t, managedDir, name)
	t.Setenv("PATH", systemDir)
	registry := NewRegistry(&scriptedRunner{}, Options{ExtraSearchDirs: []string{managedDir}})
	candidates := registry.binaryCandidates(name, name)
	if len(candidates) != 2 {
		t.Fatalf("expected system and managed candidates, got %+v", candidates)
	}
	if candidates[0].managed || !candidates[1].managed {
		t.Fatalf("unexpected preference order: %+v", candidates)
	}
}

func TestDiscoveryFallsBackWhenSystemEngineIsIncompatible(t *testing.T) {
	systemDir, managedDir := t.TempDir(), t.TempDir()
	systemPath := createTestExecutable(t, systemDir, "magick")
	managedPath := createTestExecutable(t, managedDir, "magick")
	t.Setenv("PATH", systemDir)
	t.Setenv("ProgramFiles", t.TempDir())
	t.Setenv("SCOOP", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	runner := &scriptedRunner{failPath: systemPath, path: managedPath}
	registry := NewRegistry(runner, Options{ExtraSearchDirs: []string{managedDir}})
	info := registry.discoverImageMagick(context.Background())
	if !info.Available || !info.Managed || !sameExecutable(info.Path, managedPath) {
		t.Fatalf("expected compatible managed fallback, got %+v", info)
	}
}

func TestDiscoverCachesStableInventoryWithinProcess(t *testing.T) {
	systemDir := t.TempDir()
	path := createTestExecutable(t, systemDir, "magick")
	t.Setenv("PATH", systemDir)
	t.Setenv("ProgramFiles", t.TempDir())
	t.Setenv("SCOOP", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	runner := &scriptedRunner{path: path}
	registry := NewRegistry(runner, Options{})
	first := registry.Discover(context.Background())
	second := registry.Discover(context.Background())
	if len(first.Engines) != 5 || len(second.Engines) != 5 {
		t.Fatal("unexpected inventory")
	}
	if runner.calls != 2 {
		t.Fatalf("expected one version and one format probe, got %d calls", runner.calls)
	}
}

func TestDiscoverEngineIsLazyAndDefersManagedDirectoryResolution(t *testing.T) {
	systemDir := t.TempDir()
	path := createTestExecutable(t, systemDir, "magick")
	t.Setenv("PATH", systemDir)
	var providerCalls atomic.Int32
	runner := &scriptedRunner{path: path}
	registry := NewRegistry(runner, Options{ExtraSearchDirsProvider: func() []string {
		providerCalls.Add(1)
		return nil
	}})
	if providerCalls.Load() != 0 {
		t.Fatal("managed directories were resolved during registry construction")
	}
	info := registry.DiscoverEngine(context.Background(), ImageMagick)
	if !info.Available || providerCalls.Load() != 1 || runner.calls != 2 {
		t.Fatalf("unexpected lazy discovery result: info=%+v provider_calls=%d runner_calls=%d", info, providerCalls.Load(), runner.calls)
	}
}

func TestDiscoverRequestsManagedDirectoriesOnlyForSelectedEngine(t *testing.T) {
	systemDir := t.TempDir()
	path := createTestExecutable(t, systemDir, "magick")
	t.Setenv("PATH", systemDir)
	var requested []string
	registry := NewRegistry(&scriptedRunner{path: path}, Options{ManagedSearchDirsProvider: func(engineName string) []string {
		requested = append(requested, engineName)
		return nil
	}})
	if info := registry.DiscoverEngine(context.Background(), ImageMagick); !info.Available {
		t.Fatalf("ImageMagick discovery failed: %+v", info)
	}
	if !slices.Equal(requested, []string{ImageMagick}) {
		t.Fatalf("managed lookup requested unrelated engines: %#v", requested)
	}
}

func TestPersistentCapabilityCacheReusesAndInvalidatesEngineProbe(t *testing.T) {
	systemDir := t.TempDir()
	enginePath := createTestExecutable(t, systemDir, "magick")
	t.Setenv("PATH", systemDir)
	cachePath := filepath.Join(t.TempDir(), "capabilities.json")
	firstRunner := &scriptedRunner{path: enginePath}
	first := NewRegistry(firstRunner, Options{CachePath: cachePath})
	if info := first.DiscoverEngine(context.Background(), ImageMagick); !info.Available || firstRunner.calls != 2 {
		t.Fatalf("initial discovery failed: info=%+v calls=%d", info, firstRunner.calls)
	}
	secondRunner := &scriptedRunner{path: enginePath}
	second := NewRegistry(secondRunner, Options{CachePath: cachePath})
	if info := second.DiscoverEngine(context.Background(), ImageMagick); !info.Available || secondRunner.calls != 0 {
		t.Fatalf("disk cache was not reused: info=%+v calls=%d", info, secondRunner.calls)
	}
	file, err := os.OpenFile(enginePath, os.O_APPEND|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("changed")); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	thirdRunner := &scriptedRunner{path: enginePath}
	third := NewRegistry(thirdRunner, Options{CachePath: cachePath})
	if info := third.DiscoverEngine(context.Background(), ImageMagick); !info.Available || thirdRunner.calls != 2 {
		t.Fatalf("changed executable did not invalidate cache: info=%+v calls=%d", info, thirdRunner.calls)
	}
}

func TestDiscoveryClassifiesProbeTimeout(t *testing.T) {
	systemDir := t.TempDir()
	createTestExecutable(t, systemDir, "magick")
	t.Setenv("PATH", systemDir)
	registry := NewRegistry(timeoutRunner{}, Options{})
	info := registry.discoverImageMagick(context.Background())
	if info.ErrorKind != FailureTimeout {
		t.Fatalf("expected timeout failure, got %+v", info)
	}
}

func TestCalibreDiscoveryRequiresVerifiedManagedStableVersion(t *testing.T) {
	for _, test := range []struct {
		name      string
		version   string
		trust     TrustInfo
		available bool
		errorKind string
		wantCalls int
	}{
		{name: "minimum", version: "ebook-convert (calibre 9.18.0)", trust: TrustInfo{Status: "verified", Receipt: "receipt.json"}, available: true, wantCalls: 1},
		{name: "current", version: "calibre 9.18.0", trust: TrustInfo{Status: "verified"}, available: true, wantCalls: 1},
		{name: "previous", version: "calibre 9.17.0", trust: TrustInfo{Status: "verified"}, errorKind: FailureOld, wantCalls: 1},
		{name: "old", version: "calibre 9.16.0", trust: TrustInfo{Status: "verified"}, errorKind: FailureOld, wantCalls: 1},
		{name: "prerelease", version: "calibre 9.18.0-rc1", trust: TrustInfo{Status: "verified"}, errorKind: FailureOld, wantCalls: 1},
		{name: "unparseable", version: "calibre unknown", trust: TrustInfo{Status: "verified"}, errorKind: FailureTrust, wantCalls: 1},
		{name: "untrusted", version: "calibre 9.18.0", trust: TrustInfo{Status: "warning", Error: "receipt warning"}, errorKind: FailureTrust, wantCalls: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			t.Setenv("ProgramFiles", t.TempDir())
			managedDir := t.TempDir()
			createTestExecutable(t, managedDir, "ebook-convert")
			runner := &calibreDiscoveryRunner{version: test.version}
			registry := NewRegistry(runner, Options{ExtraSearchDirs: []string{managedDir}, TrustProvider: func(name, path string) TrustInfo {
				if name != Calibre || path == "" {
					t.Fatal("invalid trust query")
				}
				return test.trust
			}})
			info := registry.DiscoverEngine(context.Background(), Calibre)
			if info.Available != test.available || info.ErrorKind != test.errorKind || runner.calls != test.wantCalls {
				t.Fatalf("unexpected discovery: info=%+v calls=%d", info, runner.calls)
			}
			if test.wantCalls > 0 {
				if !runner.usedSpec || !runner.spec.ReplaceEnv || runner.executable == "" || !reflect.DeepEqual(runner.args, []string{"--version"}) {
					t.Fatalf("Calibre probe was not an exact isolated invocation: runner=%+v", runner)
				}
				environment := map[string]string{}
				for _, assignment := range runner.spec.Env {
					key, value, ok := strings.Cut(assignment, "=")
					if !ok {
						t.Fatalf("invalid environment assignment %q", assignment)
					}
					environment[key] = value
				}
				for _, key := range []string{"CALIBRE_CONFIG_DIRECTORY", "CALIBRE_CACHE_DIRECTORY", "CALIBRE_TEMP_DIR", "HOME", "USERPROFILE"} {
					if environment[key] == "" || !strings.HasPrefix(environment[key], runner.spec.Dir) {
						t.Fatalf("Calibre probe %s was not isolated: %q", key, environment[key])
					}
				}
				if environment["CALIBRE_ALLOW_PYTHON_TEMPLATES"] != "0" || !strings.HasPrefix(environment["PATH"], runner.spec.Dir) {
					t.Fatalf("unsafe Calibre probe environment: %+v", environment)
				}
				if _, err := os.Stat(runner.spec.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("Calibre probe transaction was not cleaned up: %v", err)
				}
			}
		})
	}
}

func TestCalibrePATHInstallIsReportedButNeverExecuted(t *testing.T) {
	systemDir := t.TempDir()
	systemPath := createTestExecutable(t, systemDir, "ebook-convert")
	t.Setenv("PATH", systemDir)
	t.Setenv("ProgramFiles", t.TempDir())
	runner := &calibreDiscoveryRunner{version: "calibre 9.18.0"}
	info := NewRegistry(runner, Options{}).DiscoverEngine(context.Background(), Calibre)
	if info.Available || info.ErrorKind != FailureTrust || info.Path == "" || !sameExecutable(info.Path, systemPath) || runner.calls != 0 {
		t.Fatalf("system Calibre trust was overstated: info=%+v calls=%d", info, runner.calls)
	}
}

func TestParseCalibreVersionRejectsPrereleaseMarkers(t *testing.T) {
	for _, test := range []struct {
		value      string
		version    string
		prerelease bool
		valid      bool
	}{
		{value: "ebook-convert (calibre 9.10.0)", version: "9.10.0", valid: true},
		{value: "calibre 10.0.1", version: "10.0.1", valid: true},
		{value: "calibre 9.12.0-beta1", version: "9.12.0", prerelease: true, valid: true},
		{value: "unknown"},
	} {
		version, prerelease, err := parseCalibreVersion(test.value)
		if (err == nil) != test.valid || version != test.version || prerelease != test.prerelease {
			t.Fatalf("parse %q = %q prerelease=%v err=%v", test.value, version, prerelease, err)
		}
	}
}

type calibreDiscoveryRunner struct {
	version    string
	calls      int
	usedSpec   bool
	spec       processx.Spec
	executable string
	args       []string
}

func (r *calibreDiscoveryRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	r.calls++
	return processx.Result{Stdout: r.version}, nil
}

func (r *calibreDiscoveryRunner) RunSpec(_ context.Context, spec processx.Spec, executable string, args ...string) (processx.Result, error) {
	r.calls++
	r.usedSpec = true
	r.spec = spec
	r.executable = executable
	r.args = append([]string(nil), args...)
	return processx.Result{Stdout: r.version}, nil
}

type timeoutRunner struct{}

func (timeoutRunner) Run(context.Context, []string, string, ...string) (processx.Result, error) {
	return processx.Result{}, context.DeadlineExceeded
}

func TestInvalidateRefreshesManagedSearchDirectories(t *testing.T) {
	calls := 0
	registry := NewRegistry(&scriptedRunner{}, Options{ExtraSearchDirsProvider: func() []string {
		calls++
		return []string{t.TempDir()}
	}})
	_ = registry.extraSearchDirs(ImageMagick)
	registry.Invalidate(ImageMagick)
	_ = registry.extraSearchDirs(ImageMagick)
	if calls != 2 {
		t.Fatalf("search directory provider called %d times, want 2", calls)
	}
}

func TestDarwinLibreOfficePathsIncludeSystemAndUserApplications(t *testing.T) {
	paths := darwinLibreOfficePaths("/Users/tester")
	want := []string{
		"/Applications/LibreOffice.app/Contents/MacOS/soffice",
		filepath.Join("/Users/tester", "Applications", "LibreOffice.app", "Contents", "MacOS", "soffice"),
	}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %#v, want %#v", paths, want)
	}
}

func TestWindowsLibreOfficePathsPreferConsoleLauncher(t *testing.T) {
	programDir := t.TempDir()
	exe := filepath.Join(programDir, "soffice.exe")
	console := filepath.Join(programDir, "soffice.com")
	if err := os.WriteFile(exe, []byte("exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := preferredWindowsLibreOfficeLauncher(programDir); got != exe {
		t.Fatalf("launcher with only exe = %q, want %q", got, exe)
	}
	if err := os.WriteFile(console, []byte("console"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := preferredWindowsLibreOfficeLauncher(programDir); got != console {
		t.Fatalf("launcher with console = %q, want %q", got, console)
	}
}

func TestLibreOfficeDiscoveryUsesIsolatedProfile(t *testing.T) {
	programDir := t.TempDir()
	launcher := filepath.Join(programDir, "soffice.com")
	if err := os.WriteFile(launcher, []byte("console"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", programDir)
	t.Setenv("ProgramFiles", t.TempDir())
	t.Setenv("SCOOP", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	runner := &scriptedRunner{path: launcher}
	registry := NewRegistry(runner, Options{Timeout: time.Second})
	info := registry.discoverLibreOffice(context.Background())
	if !info.Available || !sameExecutable(info.Path, launcher) {
		t.Fatalf("LibreOffice discovery failed: %+v", info)
	}
	if len(runner.lastArgs) != 3 || !strings.HasPrefix(runner.lastArgs[0], "-env:UserInstallation=file:") || runner.lastArgs[1] != "--headless" || runner.lastArgs[2] != "--version" {
		t.Fatalf("unexpected LibreOffice probe arguments: %#v", runner.lastArgs)
	}
}

type scriptedRunner struct {
	path     string
	failPath string
	calls    int
	lastArgs []string
}

func (r *scriptedRunner) Run(_ context.Context, _ []string, executable string, args ...string) (processx.Result, error) {
	if r.failPath != "" && sameExecutable(executable, r.failPath) {
		return processx.Result{}, errors.New("incompatible test engine")
	}
	if r.path == "" || !sameExecutable(executable, r.path) {
		return processx.Result{}, errors.New("not a test executable")
	}
	r.calls++
	r.lastArgs = append([]string(nil), args...)
	if len(args) >= 2 && args[0] == "-list" {
		return processx.Result{Stdout: "PNG* PNG rw- Portable Network Graphics\nJPEG* JPEG rw- Joint Photographic Experts Group\n"}, nil
	}
	return processx.Result{Stdout: "ImageMagick test version\n"}, nil
}

func TestDarwinHomebrewImageMagickPaths(t *testing.T) {
	const arm = "/opt/homebrew/opt/imagemagick-full/bin/magick"
	const intel = "/usr/local/opt/imagemagick-full/bin/magick"
	if paths := darwinHomebrewImageMagickPaths("arm64", ""); !slices.Equal(paths, []string{arm, intel}) {
		t.Fatalf("unexpected Apple Silicon paths: %v", paths)
	}
	if paths := darwinHomebrewImageMagickPaths("amd64", ""); !slices.Equal(paths, []string{intel, arm}) {
		t.Fatalf("unexpected Intel paths: %v", paths)
	}
	prefix := filepath.Join(t.TempDir(), "custom Homebrew")
	brew := filepath.Join(prefix, "bin", "brew")
	keg := filepath.Join(prefix, "opt", "imagemagick-full", "bin", "magick")
	if paths := darwinHomebrewImageMagickPaths("arm64", brew); !slices.Equal(paths, []string{keg, arm, intel}) {
		t.Fatalf("unexpected custom Homebrew paths: %v", paths)
	}
}

func TestImageMagickDiscoveryChecksSVGUnderPolicy(t *testing.T) {
	stock := createTestExecutable(t, t.TempDir(), "magick")
	full := createTestExecutable(t, t.TempDir(), "magick")
	for _, tt := range []struct {
		name             string
		stockRendersSVG  bool
		fullInstalled    bool
		stockNoPNGWrite  bool
		stockNoINFOWrite bool
		wantPath         string
		wantSVG          bool
		wantPNG          bool
	}{
		{name: "stock only", wantPath: stock},
		{name: "keg-only fallback", fullInstalled: true, wantPath: full, wantSVG: true, wantPNG: true},
		{name: "compatible PATH stays preferred", stockRendersSVG: true, fullInstalled: true, wantPath: stock, wantSVG: true, wantPNG: true},
		{name: "PNG probe works without INFO writes", stockRendersSVG: true, stockNoINFOWrite: true, wantPath: stock, wantSVG: true, wantPNG: true},
		{name: "SVG rendering without a PNG encoder", stockRendersSVG: true, stockNoPNGWrite: true, wantPath: stock, wantSVG: true},
		{name: "keg-only fallback provides PNG encoding", stockRendersSVG: true, fullInstalled: true, stockNoPNGWrite: true, wantPath: full, wantSVG: true, wantPNG: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &svgDiscoveryRunner{t: t}
			if !tt.stockRendersSVG {
				runner.incompatiblePath = stock
			}
			if tt.stockNoPNGWrite {
				runner.noPNGWritePath = stock
			}
			if tt.stockNoINFOWrite {
				runner.noINFOWritePath = stock
			}
			registry := NewRegistry(runner, Options{CachePath: filepath.Join(t.TempDir(), "capabilities.json")})
			candidates := []binaryCandidate{{path: stock}}
			if tt.fullInstalled {
				candidates = append(candidates, binaryCandidate{path: full})
			}
			for range 2 {
				info := registry.discoverImageMagickCandidates(t.Context(), candidates, discoverImageMagickSVG)
				if !info.Available || info.Path != tt.wantPath || !info.SupportsRead(media.PNG) || info.SupportsRead(media.SVG) != tt.wantSVG {
					t.Fatalf("unexpected ImageMagick capabilities: %+v", info)
				}
				for _, target := range []media.Format{media.JPG, media.PNG} {
					route, _ := FindRoute(media.SVG, target)
					available, reason := route.Available(Inventory{Engines: []EngineInfo{info}})
					want := tt.wantSVG
					if target == media.PNG {
						want = tt.wantPNG
					}
					if available != want || !tt.wantSVG && !strings.Contains(reason, "file2x deps install imagemagick") {
						t.Fatalf("unexpected SVG to %s availability %v: %s", target, available, reason)
					}
				}
			}
		})
	}
}

func TestImageMagickRoutesSelectTheBuildThatSupportsEachStep(t *testing.T) {
	stock := createTestExecutable(t, t.TempDir(), "magick")
	full := createTestExecutable(t, t.TempDir(), "magick")
	for _, candidates := range [][]binaryCandidate{
		{{path: stock}, {path: full}},
		{{path: full}, {path: stock}},
	} {
		registry := NewRegistry(&svgDiscoveryRunner{t: t, incompatiblePath: stock, extraCodecPath: stock}, Options{})
		info := registry.discoverImageMagickCandidates(t.Context(), candidates, discoverImageMagickSVG)
		infos := map[string]EngineInfo{ImageMagick: info, MuPDF: {Name: MuPDF, Available: true, Capabilities: map[media.Format]Capability{
			media.PDF: {Read: true}, media.PNG: {Write: true},
		}}}
		inventory := Inventory{Engines: []EngineInfo{info, infos[MuPDF]}}
		for _, tc := range []struct {
			from, to media.Format
			path     string
		}{
			{media.SVG, media.PNG, full},
			{media.TIFF, media.PNG, stock},
			{media.PDF, media.WebP, stock},
			{media.SVG, media.WebP, ""},
		} {
			route, _ := FindRoute(tc.from, tc.to)
			wantAvailable := tc.path != ""
			if available, reason := route.Available(inventory); available != wantAvailable {
				t.Fatalf("%s to %s availability = %t: %s", tc.from, tc.to, available, reason)
			}
			if wantAvailable {
				adapter := registry.AdapterForRoute(route, infos).(*routeAdapter)
				step := route.Steps[len(route.Steps)-1]
				if selected := adapter.adapter(step).(*imageMagickAdapter).info.Path; selected != tc.path {
					t.Errorf("%s to %s selected %s, want %s", tc.from, tc.to, selected, tc.path)
				}
			}
		}
	}
}

func TestImageMagickRasterRoutesDoNotProbeSVG(t *testing.T) {
	first := createTestExecutable(t, t.TempDir(), "magick")
	second := createTestExecutable(t, t.TempDir(), "magick")
	runner := &svgDiscoveryRunner{t: t, timeoutOn: "info:", extraCodecPath: second}
	registry := NewRegistry(runner, Options{})
	candidateLookups := 0
	candidates := func() []binaryCandidate {
		candidateLookups++
		return []binaryCandidate{{path: first}, {path: second}}
	}
	raster, _ := FindRoute(media.TIFF, media.PNG)
	svg, _ := FindRoute(media.SVG, media.PNG)
	for range 3 {
		info := registry.discoverImageMagickForRoute(t.Context(), raster, candidates)
		if ok, reason := raster.Available(Inventory{Engines: []EngineInfo{info}}); !ok {
			t.Fatalf("raster route unavailable: %s", reason)
		}
		if selected := info.forStep(raster.Steps[0]).Path; selected != second {
			t.Fatalf("raster route selected %s, want %s", selected, second)
		}
	}
	if runner.svgProbeCalls != 0 || candidateLookups != 1 {
		t.Fatalf("raster planning ran %d SVG probes and %d candidate lookups; want 0 and 1", runner.svgProbeCalls, candidateLookups)
	}
	info := registry.discoverImageMagickForRoute(t.Context(), svg, candidates)
	if ok, reason := svg.Available(Inventory{Engines: []EngineInfo{info}}); !ok || runner.svgProbeCalls == 0 {
		t.Fatalf("raster-only discovery hid SVG from the next request: %s", reason)
	}
	registry.Invalidate(ImageMagick)
	registry.discoverImageMagickForRoute(t.Context(), raster, candidates)
	if candidateLookups != 3 {
		t.Fatal("invalidating ImageMagick did not clear the raster cache")
	}
}

func TestImageMagickDiscoveryRetriesTransientSVGProbeFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		timeoutOn  string
		policyDeny bool
	}{
		{name: "INFO timeout", timeoutOn: "info:"},
		{name: "PNG fallback timeout", timeoutOn: ".png"},
		{name: "policy denial", policyDeny: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := createTestExecutable(t, t.TempDir(), "magick")
			runner := &svgDiscoveryRunner{t: t, timeoutOn: tc.timeoutOn}
			if tc.timeoutOn == ".png" {
				runner.noINFOWritePath = path
			}
			if tc.policyDeny {
				runner.incompatiblePath = path
			}
			registry := NewRegistry(runner, Options{})
			svg, _ := FindRoute(media.SVG, media.PNG)
			raster, _ := FindRoute(media.PNG, media.JPG)
			discover := func() EngineInfo {
				return registry.discoverImageMagickForRoute(t.Context(), svg, func() []binaryCandidate {
					return []binaryCandidate{{path: path}}
				})
			}
			first := Inventory{Engines: []EngineInfo{discover()}}
			if ok, reason := raster.Available(first); !ok {
				t.Fatalf("first discovery lost its raster route: %s", reason)
			}
			wantReason := "retry the operation"
			if tc.policyDeny {
				wantReason = "file2x deps install imagemagick"
			}
			if ok, reason := svg.Available(first); ok || !strings.Contains(reason, wantReason) {
				t.Fatalf("first SVG availability = %t, reason = %q, want %q", ok, reason, wantReason)
			}
			firstProbes := runner.svgProbeCalls
			if tc.timeoutOn == "info:" && firstProbes != 1 {
				t.Fatalf("after INFO timeout ran %d probes, want 1", firstProbes)
			}
			second := Inventory{Engines: []EngineInfo{discover()}}
			if ok, reason := svg.Available(second); ok == tc.policyDeny {
				t.Fatalf("second SVG availability = %t, reason = %q", ok, reason)
			}
			if retried := runner.svgProbeCalls > firstProbes; retried == tc.policyDeny {
				t.Fatalf("retried = %t after %s", retried, tc.name)
			}
			secondProbes := runner.svgProbeCalls
			discover()
			if runner.svgProbeCalls != secondProbes {
				t.Fatal("confirmed SVG compatibility result was not cached")
			}
		})
	}
}

type svgDiscoveryRunner struct {
	t                *testing.T
	incompatiblePath string
	noPNGWritePath   string
	noINFOWritePath  string
	extraCodecPath   string
	timeoutOn        string
	svgProbeCalls    int
}

func (r *svgDiscoveryRunner) Run(_ context.Context, env []string, path string, args ...string) (processx.Result, error) {
	switch args[0] {
	case "-version":
		return processx.Result{Stdout: "ImageMagick test version\n"}, nil
	case "-list":
		pngMode := "rw-"
		if path == r.noPNGWritePath {
			pngMode = "r--"
		}
		formats := "PNG* PNG " + pngMode + " Portable Network Graphics\nJPEG* JPEG rw- Joint Photographic Experts Group\nSVG SVG rw+ Scalable Vector Graphics\n"
		if path == r.extraCodecPath {
			formats += "TIFF* TIFF rw+ Tagged Image File Format\nWEBP* WEBP rw+ WebP Image Format\n"
		}
		return processx.Result{Stdout: formats}, nil
	case "-background":
		r.t.Helper()
		if len(args) < 4 || args[1] != "none" || filepath.Ext(args[2]) != ".svg" {
			r.t.Fatalf("unexpected SVG rendering arguments: %v", args)
		}
		for _, entry := range env {
			if configurePath, ok := strings.CutPrefix(entry, "MAGICK_CONFIGURE_PATH="); ok {
				policy, err := os.ReadFile(filepath.Join(filepath.SplitList(configurePath)[0], "policy.xml"))
				if err != nil || string(policy) != imageMagickPolicy {
					r.t.Fatalf("SVG compatibility probe did not use the conversion policy: %v", err)
				}
				r.svgProbeCalls++
				if output := args[len(args)-1]; r.timeoutOn != "" && (r.timeoutOn == output || r.timeoutOn == filepath.Ext(output)) {
					r.timeoutOn = ""
					return processx.Result{}, context.DeadlineExceeded
				}
				if path == r.incompatiblePath {
					return processx.Result{}, errors.New("test renderer cannot render SVG with MVG denied")
				}
				switch {
				case slices.Equal(args[3:], []string{"-format", "%wx%h", "info:"}):
					if path == r.noINFOWritePath {
						return processx.Result{}, errors.New("test policy denies INFO writes")
					}
					return processx.Result{Stdout: "2x2"}, nil
				case len(args) == 4 && filepath.Ext(args[3]) == ".png" && filepath.Dir(args[3]) == filepath.Dir(args[2]):
					if path == r.noPNGWritePath {
						r.t.Fatal("PNG probe attempted without a PNG encoder")
					}
					out, err := os.Create(args[3])
					if err != nil {
						r.t.Fatal(err)
					}
					encodeErr := png.Encode(out, image.NewRGBA(image.Rect(0, 0, 2, 2)))
					return processx.Result{}, errors.Join(encodeErr, out.Close())
				default:
					r.t.Fatalf("unexpected SVG output arguments: %v", args)
				}
			}
		}
		r.t.Fatal("missing ImageMagick policy environment")
	}
	return processx.Result{}, errors.New("unexpected ImageMagick command")
}

func createTestExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, executableName(name))
	if err := os.WriteFile(path, []byte("test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func sameExecutable(first, second string) bool {
	first, _ = filepath.Abs(first)
	second, _ = filepath.Abs(second)
	return filepath.Clean(first) == filepath.Clean(second)
}
