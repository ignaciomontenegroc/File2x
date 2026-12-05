# File2X

[![CI](https://github.com/ignaciomontenegroc/File2x/actions/workflows/ci.yml/badge.svg)](https://github.com/ignaciomontenegroc/File2x/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/ignaciomontenegroc/File2x)](https://github.com/ignaciomontenegroc/File2x/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

File2X is a local Go CLI that gives humans and agents one predictable interface for file conversion. It orchestrates compatible ImageMagick, FFmpeg, MuPDF, LibreOffice, and trusted managed Calibre installations. It does not implement parsers or codecs itself, upload files, or claim routes that the detected runtimes cannot perform.

File2X is not affiliated with Calibre, FFmpeg, ImageMagick, LibreOffice, or Artifex.

## Install globally

With Go 1.27.4 or newer installed, run this from any terminal directory:

```text
go install github.com/ignaciomontenegroc/file2x/cmd/file2x@latest
```

This downloads File2X directly from this repository, builds it, and installs the `file2x` executable for your user account. You do not need to clone the repository or open the terminal in a particular folder.

Go installs executables into `GOBIN`, or into `$(go env GOPATH)/bin` when `GOBIN` is unset. That directory must be on your `PATH`.

On Windows PowerShell, add it to your user `PATH` with:

```powershell
$goBin = go env GOBIN
if (-not $goBin) { $goBin = Join-Path (go env GOPATH) "bin" }
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($userPath -split ";") -notcontains $goBin) {
    [Environment]::SetEnvironmentVariable("Path", ("${userPath};${goBin}").Trim(";"), "User")
}
$env:Path = "${env:Path};${goBin}"
```

On macOS or Linux, add this line to your shell profile, such as `~/.zshrc` or `~/.bashrc`, and open a new terminal:

```sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

Verify the global command from any directory:

```text
file2x version
file2x --help
file2x doctor
```

## Update File2X

Check for a newer stable release without changing anything:

```text
file2x update --check
```

Install the newer release over the executable that is currently running:

```text
file2x update
```

For automation, request the normal JSON envelope on stdout. Any diagnostics remain on stderr:

```text
file2x update --json
```

Self-update supports Windows amd64, macOS amd64 and arm64, and Linux amd64 and arm64. It works with a tagged release installed from the release archives or with `go install`, provided the directory containing the running executable is writable by the current user and the GitHub repository and release assets are publicly readable. The updater does not read GitHub tokens or other credentials. It never installs to `GOBIN`, searches `PATH` for another copy, requests administrator access, or updates ImageMagick, FFmpeg, MuPDF, LibreOffice, Calibre, or any other conversion dependency. A private release, system-wide installation, or otherwise read-only installation fails with remediation instead of writing elsewhere.

The updater queries the GitHub releases API and ignores drafts and prereleases. It accepts only the exact archive for the current platform and the release's `SHA256SUMS`, downloads both over HTTPS with a restricted redirect-host policy and size limits, verifies the archive's SHA-256 before extraction, requires the release workflow's exact archive layout, rejects links and unsafe paths, and runs the extracted executable directly to confirm that its reported version matches the selected release. SHA-256 proves that the archive matches the checksum published with the selected GitHub release; it is not a substitute for repository security, release-process controls, or publisher signing.

On macOS and Linux, File2X prepares and validates a same-directory replacement before atomically renaming it over the running executable, while retaining a verified backup until the new file is installed. Windows cannot replace a running `.exe`, so File2X starts the validated new executable as a hidden helper with an inherited process-lifetime handle. After the original process exits, the helper uses Windows `ReplaceFileW` with a backup, then starts a second hidden cleanup process. The command reports that the update is staged, not already installed, while this handoff is pending.

Failures before replacement leave the original installation in place. If replacement or rollback reaches an uncertain state, File2X reports that uncertainty and retains recovery files for independent verification instead of claiming that the original was preserved. Cleanup is conservative: temporary or backup files are removed only when the installed state is known to be safe. Development, prerelease, dirty, missing, or otherwise invalid current version metadata cannot be compared safely and is refused; install a tagged stable release manually before using self-update.

## Quick start

Put the target format first, followed by one or more input paths:

```text
file2x <format> <input> [input...] [flags]
```

```text
file2x png photo.heic
file2x flac one.wav two.wav --output-dir converted
file2x mkv clip.mp4 --mode auto
file2x webm clip.mp4 --speed fast
file2x webp one.png two.png --jobs 4 --output-dir converted
file2x pdf report.docx
file2x pdf book.epub
file2x png handbook.pdf --select 3 --density 200
file2x pdf diagram.svg --density 144
file2x webp layered.psd
file2x flac recording.m4a
file2x mp3 clip.mov
file2x mp3 clip.mp4
file2x wav clip.mov
file2x wav clip.mp4
file2x wav song.mp3
file2x mp3 recording.wav
file2x mp4 clip.mov
```

Use the installed `file2x` command directly for normal operation. The target format and input paths are positional arguments, as shown above.

By default, File2X writes beside the input with the requested extension. Use `--output` to name one result exactly, `--output-dir` for a batch destination, and `--overwrite` to replace an existing regular file transactionally. A transactional replacement means File2X prepares and validates the new file before replacing the old output.

## Requirements

- Go 1.27.4 or newer to build from source
- ImageMagick for image conversions
- FFmpeg plus FFprobe for audio and video conversions
- MuPDF `mutool` for PDF input and for validation of generated PDFs
- LibreOffice for DOCX, DOC, XLSX, XLS, PPTX, and PPT to PDF
- A verified File2X-managed Calibre `ebook-convert` 9.18.0 or newer for EPUB to PDF. The latest stable release is recommended.

Each engine is optional. `file2x formats` reports only the explicit directed routes whose complete runtime chain is available. With no engine name, `file2x deps install` installs missing ImageMagick, FFmpeg, MuPDF, and LibreOffice through Scoop on Windows, Homebrew on macOS, or a supported native package manager on Linux. Calibre is deliberately opt-in: on a supported platform, use `file2x deps install calibre` to download and install the repository-pinned artifact after its identity and publisher checks pass. An extension is only a hint; signatures, bounded container inspection, and engine probes determine the actual type.

If SVG conversion is unavailable on macOS, run `file2x deps install imagemagick`. File2X installs and detects Homebrew's `imagemagick-full` without a `PATH` change.

## Install from source

If you have cloned the repository and want to install your local checkout instead of the published repository state, run this from the repository root:

```powershell
go install -trimpath -buildvcs=false ./cmd/file2x
```

File2X is user-scoped and does not require administrator privileges.

## Build and test

```powershell
go build -trimpath -buildvcs=false -o bin/file2x.exe ./cmd/file2x
file2x test quick
file2x test
file2x test release
file2x test all
```

The test runner is ordinary Go code and does not call Codex or any AI service. Use `quick` for a short deterministic check while editing. Use `full` for the normal pre-change or pre-commit gate: it checks formatting, whitespace, module checksums and tidiness, static analysis, deterministic tests, a 65 percent statement-coverage floor, and a production build. Use `release` for the open-source and release audit: it scans for reachable Go vulnerabilities, validates workflow and license contracts, and cross-builds every supported release target with release metadata. Use `all` for the exhaustive local gate: it combines full, race, release, and strict live conversions through every tested engine. The runner streams every command and writes `.verification/test-report.json`; coverage is written to `.verification/coverage.out`.

The available suites are:

| Suite | Purpose | External engines |
| --- | --- | --- |
| `file2x test quick` | Fast deterministic Go tests | Disabled |
| `file2x test` or `file2x test full` | Formatting, module integrity, vet, coverage, tests, and build | Disabled |
| `file2x test race` | Deterministic tests with the Go race detector | Disabled |
| `file2x test release` | Vulnerability scan, release and license contracts, and five release cross-builds | Disabled |
| `file2x test live` | Real conversions with installed engines; unavailable engines are reported as skips | Optional |
| `file2x test live --require-live` | Real conversions that fail if any tested engine is unavailable | Required |
| `file2x test all` | Full, race, release, and strict live suites | Required |

Run these commands from anywhere inside the File2X source checkout. Pass `--keep-going` to collect results from independent later stages after a failure. The underlying `go run ./tools/testsuite <mode>` command remains available for CI and source-level fallback. The release suite may download the pinned `govulncheck` Go module when it is not already cached, but it does not publish or install File2X. The live suite creates its own small audio, video, image, PDF, DOCX, and EPUB fixtures in temporary directories. It never downloads or installs an engine. Strict live coverage requires compatible FFmpeg, ImageMagick, MuPDF, LibreOffice, and a trusted File2X-managed Calibre installation.

The race-enabled command requires a working C compiler. On macOS and Linux, use `bin/file2x` as the output path. Cross-build examples:

```powershell
$env:GOOS = "linux"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"; go build -trimpath -o dist/file2x-linux-amd64 ./cmd/file2x
$env:GOOS = "darwin"; $env:GOARCH = "arm64"; $env:CGO_ENABLED = "0"; go build -trimpath -o dist/file2x-darwin-arm64 ./cmd/file2x
```

## Command reference

The conversion syntax is `file2x <output-format> <input> [input...]`. There is no `convert` subcommand. Interactive conversions announce a realistic estimated completion window and typical duration, then show an overall progress bar on stderr, including per-file FFmpeg progress for audio and video. The estimate accounts for the input workload, selected encoder, route, speed, copy or transcode mode, and parallel jobs. The window communicates normal variation from system load and external engines. Status is automatically suppressed for `--json`, or can be disabled with `--no-progress`; the progress bar is also suppressed when stderr is redirected.

### Diagnostics and maintenance

| Command | Purpose |
| --- | --- |
| `file2x formats` | List directed routes available from the engines detected on this machine |
| `file2x info <input>` | Detect a file and report available and unavailable routes |
| `file2x config show` | Show persistent File2X defaults and their settings-file path |
| `file2x settings` | Open the local settings page to inspect and save persistent permissions |
| `file2x config set <setting> <true\|false>` | Persist one hyperlink permission for scripting |
| `file2x doctor` | Diagnose engines, route gaps, security controls, and managed dependency audits |
| `file2x test [quick\|full\|race\|release\|live\|all]` | Run the code-only source regression suite; defaults to `full` |
| `file2x deps status` | Show the managed root, receipts, audits, runtime engines, and route count |
| `file2x deps audit [ffmpeg\|imagemagick\|mupdf\|libreoffice\|calibre]` | Audit one engine or every engine, including system LibreOffice and MuPDF |
| `file2x deps install [ffmpeg\|imagemagick\|mupdf\|libreoffice\|calibre]` | With no name, install missing ImageMagick, FFmpeg, MuPDF, and LibreOffice; install Calibre only when it is named explicitly and a repository-pinned artifact supports the platform |
| `file2x deps remove <ffmpeg\|imagemagick\|calibre>` | Remove only the selected File2X-managed engine directory |
| `file2x update [--check]` | Check for or install the latest stable File2X executable release; never changes conversion dependencies |
| `file2x version` | Print the public product version only |

Run `file2x --help` or `file2x <command> --help` for the live command contract.

The version command prints exactly:

```text
file2x version 1.0
```

It never includes a release tag, commit, dirty state, pseudo-version, build date, or other provenance. Use `--json` for the same public version in the normal command envelope.

### Conversion flags

In the reference below, transcoding means decoding and encoding media again, while stream copying means moving existing encoded video and audio streams without re-encoding them. A video container is the file wrapper, such as MP4 or MKV, while a codec is the encoding used for a stream inside it. Rasterization means rendering a PDF or vector image into pixels, and DPI means dots per inch, a measure of rasterization detail.

| Flag | Default and constraint |
| --- | --- |
| `--output`, `-o` | Exact destination for one input; cannot be combined with `--output-dir` |
| `--output-dir` | Directory for generated names; the source basename is retained |
| `--overwrite` | Replace an existing regular output transactionally; off by default |
| `--mode` | `auto` by default; accepts `auto`, `transcode`, or `copy` |
| `--speed` | `balanced` by default; accepts `fast`, `balanced`, or `quality` |
| `--jobs` | `0` selects automatic scheduling; explicit values are 1 through 64 |
| `--select` | Positive, 1-based page, frame, or image number; `0` means no explicit selection |
| `--density` | `144` DPI by default; accepts 36 through 1200 |
| `--width`, `--height` | `0` keeps the aspect-derived dimension; accepts 0 through 1,000,000 pixels |
| `--timeout` | `5m` by default and must be greater than zero; applies to the command operation |
| `--high-assurance` | Fail EPUB conversion closed because this runner does not provide OS-enforced filesystem and network containment |
| `--allow-external-hyperlinks[=true\|false]` | Override the saved EPUB hyperlink default for one command; `true` permits strict passive HTTP(S) and bare `mailto:` anchors plus recognized HTTP(S) EPUB 3 accessibility metadata links, and File2X never fetches them |
| `--office-allow-{http,https,mailto}-hyperlinks=true\|false` | Override each passive OOXML hyperlink scheme separately |
| `--epub-allow-{http,https,mailto}-hyperlinks=true\|false` | Override each passive EPUB hyperlink scheme separately; wins over the EPUB shortcut |
| `--svg-allow-{http,https,mailto}-hyperlinks=true\|false` | Override each passive SVG anchor scheme separately; rendering resources stay blocked |
| `--no-progress` | Disable the completion estimate and interactive progress bar |
| `--json` | Emit the stable JSON envelope for supported result commands; help and the source test runner remain human-readable |

`--select N` is 1-based. File2X requires it when a PDF, animated GIF, multi-page TIFF, or other multi-item input must become a single raster or SVG output. Routes to a preserving multi-item target, such as GIF or TIFF to PDF, preserve all items by default. PSD routes deliberately use the composite image and report that editable layers are not preserved. PDF and SVG rasterization defaults to 144 DPI and accepts explicit density or pixel bounds.

### Local settings and hyperlink permissions

Run `file2x settings` to open the local settings page. Select HTTP, HTTPS, and address-only email links separately for Office (DOCX/XLSX/PPTX), EPUB, and SVG, then choose **Save changes**. These are all persistent user preferences. Subsequent inspection and conversion commands use the saved values. Keep the command running while editing; Ctrl+C stops it, and the page expires after 15 minutes without requests. `file2x settings --no-open` prints the URL for manual opening.

The page binds only to `127.0.0.1` on a random port. Writes require the same origin, a private session URL, and a CSRF token. It uses no external assets, displays the settings path, and detects changes from another settings session before saving.

All nine permissions default to false. For scripting, keys use `<office|epub|svg>.allow-<http|https|mailto>-hyperlinks`. For example:

```text
file2x config set office.allow-https-hyperlinks true
file2x config set office.allow-http-hyperlinks true
file2x config set office.allow-mailto-hyperlinks true
file2x config show --json
file2x info report.docx --office-allow-https-hyperlinks=false --json
file2x pdf report.docx --office-allow-https-hyperlinks=true
file2x pdf book.epub --epub-allow-http-hyperlinks=false --epub-allow-https-hyperlinks=true
file2x png diagram.svg --svg-allow-https-hyperlinks=true
```

Every scheme key has a matching boolean flag, replacing the dot with a hyphen, such as `--svg-allow-mailto-hyperlinks=false`. Explicit flags override saved values, including false; omitted flags inherit them. `info` and `config show` include `effective_policy` in JSON and print the resolved permissions in text.

The original `epub.allow-external-hyperlinks` command and `--allow-external-hyperlinks=true|false` remain EPUB-only shortcuts for all three EPUB schemes:

```text
file2x config set epub.allow-external-hyperlinks false
```

A scheme-specific flag wins over the shortcut, regardless of argument order. Schema-1 settings migrate in memory: the original EPUB boolean initializes all three EPUB schemes, while Office and SVG remain denied. Inspection does not rewrite settings; the next explicit save writes schema 2. Its legacy EPUB boolean reports true only when all three EPUB schemes are enabled.

The settings file lives below the same File2X user root as managed engines and the capability cache (`FILE2X_HOME` can isolate it). A missing file means deny. Malformed, oversized, linked, or reparse-point settings fail closed. Saves use a restricted temporary file and atomic rename. `config set` preserves other valid preferences; the original EPUB shortcut retains its legacy ability to repair a corrupt settings file by replacing it with defaults plus the requested EPUB permission.

| Input | Configurable permissions | Required boundaries |
| --- | --- | --- |
| DOCX, XLSX, PPTX | Canonical passive hyperlink relationships, per scheme | Linked images, templates, workbooks, other external relationships, macros, and detected active/resource content are rejected. Malformed or ambiguous relationships remain rejected. |
| EPUB | Passive HTML anchors and recognized HTTP(S) accessibility metadata links, per scheme | Remote rendering resources, CSS imports, scripts, forms, DRM, malformed containers, and other active references remain rejected. |
| SVG | Passive SVG anchors using `href` or `xlink:href`, per scheme | External image/use resources, external CSS references, scripts, event handlers, foreign content, and animation remain rejected. |
| DOC, XLS, PPT | No passive-link exception | Legacy compound-document link and macro heuristics remain strict; the detector cannot safely distinguish passive links from resource links. |
| PDF | No configurable scheme filter | Existing engine checks reject detected active content. Ordinary hyperlink annotations are engine-controlled; rasterization does not preserve clickable links. |
| Other raster images, PSD, audio, video | No document-link permission | Existing signatures, engine validation, limits, and route rules apply. A metadata URL does not grant resource access. |

Permissions never fetch a URL or authorize external resource access. HTTP(S) links require valid absolute hosts without credentials; email links accept one address without headers, body, or attachments. File, network-share, protocol-relative, executable, and malformed targets stay denied. Allowed links pass to the engine unchanged and can remain clickable in PDF where supported; raster outputs cannot retain them. These checks are bounded preflight, not OS-enforced network or filesystem containment. Unsupported exceptions have no editable permission in the page or CLI.

Office inspection is limited to 16 MiB per XML part, 64 MiB total inspected XML, one million tokens per part, and depth 256, in addition to existing container and relationship limits. Oversized valid files can be rejected. Detection covers known risky content and is not a complete implementation of every Office grammar.

### Conversion flags for beginners

All examples follow `file2x <format> <input> [input...] [flags]`. Start with the [output controls](#choose-where-files-go), continue to [conversion and batch controls](#control-how-file2x-does-the-work), use the [page, frame, and raster controls](#choose-content-and-raster-size) only on relevant routes, or jump to [automation controls](#set-time-and-output-for-automation).

#### Choose where files go

##### `--output`, `-o`

Use `--output` when one result needs an exact path or filename. Without it, File2X places the result beside the input, keeps the input's base name, and changes the extension to the requested format. The short form `-o` behaves identically.

This flag accepts one path and requires exactly one input. It cannot be combined with `--output-dir`. The destination must also differ from the input path, even with `--overwrite`, because File2X always preserves the source file.

```text
file2x png photo.heic --output exports/cover.png
```

##### `--output-dir`

Use `--output-dir` to put generated files in a particular directory while letting File2X name them. Each result keeps its input base name and receives the requested extension. For example, `one.wav` becomes `converted/one.flac`.

There is no output directory by default, so each result is written beside its input. File2X creates the requested directory if needed. This flag works with one or many inputs, but it conflicts with `--output`. If two inputs would produce the same destination name, File2X stops with an output conflict rather than choosing a name silently.

```text
file2x flac one.wav two.wav --output-dir converted
```

##### `--overwrite`

By default, File2X refuses to replace an existing output. Add `--overwrite` only when replacing that output is intentional. File2X converts into a restricted temporary directory, validates the result, and then performs the transactional replacement described above.

This flag has no value. It can replace an existing regular output file, meaning an ordinary file rather than a directory or device. It does not allow the source and destination to be the same, and File2X refuses to replace a directory or symbolic link, which is a filesystem pointer to another path.

```text
file2x webp photo.png --output site/photo.webp --overwrite
```

#### Control how File2X does the work

##### `--mode`

`--mode` chooses how video container conversions handle their encoded streams. It accepts `auto`, `transcode`, or `copy` and defaults to `auto`.

- `auto` stream-copies the first video stream and optional first audio stream when their codecs are compatible with the target container. Otherwise, it transcodes.
- `transcode` always decodes and encodes the media again. Use it when you need the target container's configured codecs instead of retaining the source encoding.
- `copy` requires a compatible video-to-video route and available container support. It avoids quality loss from another round of encoding and is usually faster, but it fails instead of silently transcoding when the streams are incompatible.

Audio, image, PDF, SVG, and Office routes always transcode. Asking for `copy` on those routes is unsupported.

```text
file2x mkv clip.mp4 --mode auto
file2x webm clip.mp4 --mode transcode
file2x mkv clip.mp4 --mode copy
```

##### `--speed`

`--speed` selects an encoding profile: `fast`, `balanced`, or `quality`. The default, `balanced`, keeps File2X's normal encoder settings. `fast` favors shorter encoding time, while `quality` chooses slower settings that can improve compression efficiency. Actual file size and quality still depend on the content and installed engine.

The profile affects FFmpeg's H.264 and VP8/VP9 video encoding, FLAC audio encoding, and selected ImageMagick output encoders, including PNG, WebP, HEIC, HEIF, and AVIF. Some routes accept the flag without having a route-specific speed setting. It has no effect when `--mode copy` performs a stream copy.

```text
file2x webm clip.mp4 --speed fast
```

##### `--jobs`

`--jobs` controls how many input files a batch may convert at the same time. It accepts `0` through `64`. The default is `0`, which asks File2X to choose a bounded value: video conversions run one at a time, while non-video batches can run up to four conversions at once, limited by the available processors and number of inputs.

Choose an explicit value from `1` through `64` when you need a predictable concurrency limit. A value larger than the number of inputs is reduced to the input count. More jobs can finish suitable batches sooner, but they also use more CPU, memory, and engine processes.

```text
file2x webp one.png two.png three.png --jobs 3 --output-dir converted
```

#### Choose content and raster size

These flags matter only on image, PDF, or SVG routes that select or render visual content. They do not resize audio, video, or Office-to-PDF conversions.

##### `--select`

`--select` chooses one page, animation frame, or image item. Numbers are 1-based, so `--select 1` means the first item. The default is `0`, meaning no explicit selection.

Selection is required when a multi-item source must become a single-item raster image or SVG. For example, choose a page when converting a multi-page PDF to PNG, or choose a frame when converting an animated GIF to JPG. An explicit selection must be positive and cannot exceed the number of available items.

When a selectable image route has a target that can preserve multiple items, such as converting GIF or TIFF to PDF, leaving the value at `0` preserves all items. Supplying a valid selection converts only that item. PSD is a special case: File2X always uses its flattened composite image and rejects `--select`. Routes without item selection support also reject a nonzero value.

```text
file2x png handbook.pdf --select 3
file2x jpg animation.gif --select 2
```

##### `--density`

`--density` controls rasterization detail for PDF pages and SVG input. Its value is measured in DPI: a higher DPI renders more pixels per inch, which can improve detail but usually takes more time and memory and produces a larger raster image.

The default is `144`, and accepted values are `36` through `1200`. It is used for PDF-to-raster routes such as PNG, JPG, and WebP, and when ImageMagick renders SVG input. It does not change PDF-to-SVG, ordinary raster image, audio, video, or Office conversions.

```text
file2x png handbook.pdf --select 3 --density 200
```

##### `--width` and `--height`

These flags set maximum raster output bounds in pixels. Each accepts `0` through `1000000`. Both default to `0`, which lets the route derive that dimension from the source and its aspect ratio, meaning its width-to-height proportions. Set one bound when only width or height matters, or set both to constrain the output within a box.

The bounds apply to ImageMagick image routes and PDF-to-raster routes. They do not affect PDF-to-SVG, audio, video, or Office-to-PDF conversions. Large bounds can require substantial memory, and an engine's safety limits may reject a value even when it is within the CLI's accepted range.

```text
file2x png diagram.svg --width 1600
file2x webp handbook.pdf --select 1 --density 200 --width 1600 --height 1600
```

#### Set time and output for automation

##### `--timeout`

`--timeout` limits the whole command operation, including discovery, planning, conversion, validation, and publication. The default is `5m`, or five minutes. A batch shares this overall deadline rather than receiving a new deadline for every input.

The local `settings` server instead runs until Ctrl+C or its 15-minute idle expiry; the global operation timeout does not shorten an editing session.

The value must be greater than zero and use a duration unit, such as `30s`, `2m`, or `1h`. When the deadline is reached, File2X cancels the operation and stops its engine processes. Because this is a global flag, it can also limit diagnostic and dependency commands.

```text
file2x mp4 long-recording.mov --timeout 30m
```

##### `--no-progress`

Interactive conversions normally announce an estimated completion time and show a progress bar on stderr, the separate output stream used for status messages. `--no-progress` disables both status displays. It takes no value and is off by default.

Use it when a calling script captures terminal output or when progress redraws would be distracting. File2X suppresses the bar when stderr is redirected, but the ETA remains on stderr unless `--no-progress` or `--json` is active. Use `--no-progress` when a non-JSON caller needs to silence both status displays.

```text
file2x webp one.png two.png --output-dir converted --no-progress
```

##### `--json`

On supported result commands, `--json` replaces human-readable results with one stable JSON response envelope on stdout, the main output stream. Successful responses contain `ok`, `command`, and `data`; failures contain `ok`, `command`, and an `error` object. Conversion data also reports details such as the chosen method, output paths, and timings.

This global flag takes no value and is off by default. It works for conversions and the result-producing commands listed under [Machine-readable examples](#machine-readable-examples), and it automatically suppresses conversion progress. It does not turn help into JSON: `file2x --help`, `file2x <command> --help`, and any invocation containing `--help` remain human-readable. `file2x test` also remains human-readable and rejects `--json`; its machine-readable result is `.verification/test-report.json`. Runtime diagnostics continue to use stderr, so scripts can parse JSON stdout without progress text mixed into it.

```text
file2x webp one.png two.png --output-dir converted --json
file2x png handbook.pdf --select 1 --json --no-progress
```

## Performance controls

- `--mode auto` is the default. For video container changes, File2X copies the first video stream and optional first audio stream when their codecs are known to be compatible with the destination container. It otherwise transcodes.
- `--mode transcode` always decodes and encodes media. Non-video file routes are always reported as transcodes.
- `--mode copy` requires a compatible video remux path and fails as unsupported rather than silently transcoding.
- `--speed fast|balanced|quality` selects bounded, engine-specific encoding options. `balanced` preserves the original File2X encoder defaults. Speed profiles do not change stream-copy operations.
- `--jobs 0` is the default automatic scheduler. Video stays serial because FFmpeg video encoders are already multithreaded. Non-video batches use up to four workers, bounded by available Go processors and input count. An explicit value from 1 through 64 overrides this policy.
- Conversion discovery audits managed dependencies only for engines required by the selected route. A PNG, JPEG, SVG, PDF, Word, or PowerPoint conversion therefore does not hash an unrelated managed Calibre installation.
- PDF page-count and active-content checks share one MuPDF process. PNG and JPEG outputs use bounded in-process header validation after the normal signature check, avoiding a second ImageMagick process while retaining fail-closed output validation.

The `fast` profile currently uses `veryfast` for libx264, higher `cpu-used` with row multithreading for libvpx VP9, lower FLAC compression, and faster PNG, WebP, and HEIF-family encoder settings where applicable. `quality` selects slower counterparts. Exact output size and compression efficiency remain content- and engine-dependent.

## Machine-readable examples

Conversions and these result-producing commands support the global `--json` flag: `formats`, `info`, `config show`, `config set`, `doctor`, `deps status`, `deps audit`, `deps install`, `deps remove`, `update`, and `version`. JSON writes only the stable response envelope to stdout; progress and runtime diagnostics use stderr. Help output and `file2x test` output are not JSON interfaces.

`file2x settings --no-open --json` emits one startup envelope containing the session URL, settings path, and idle timeout, then keeps serving until shutdown.

```text
file2x png photo.heic --json
file2x formats --json
file2x info clip.mp4 --json
file2x config show --json
file2x doctor --json
file2x deps status --json
file2x deps audit --json
file2x deps install --json
file2x deps install ffmpeg --manifest reviewed.json --json
file2x deps remove ffmpeg --json
file2x update --check --json
file2x version --json
```

Success responses contain `ok`, `command`, and `data`. Errors contain `ok`, `command`, and an `error` object with `kind`, `message`, and `exit_code`:

```json
{
  "ok": true,
  "command": "version",
  "data": {
    "version": "1.0"
  }
}
```

For conversion responses, the envelope's `command` value is `convert`, which identifies the operation in JSON and is not a user-facing subcommand.

## Verified managed dependencies

File2X prefers compatible system engines. Their executable path and reported version are visible, but their origin and integrity are reported as `unknown` when File2X did not install them through its reviewed manifest. A missing optional engine can reduce the available routes without making every File2X operation unusable; inspect `capability_gaps` and `remediation` in `file2x doctor --json` for details.

`file2x deps install` detects the four regular engines, skips those already available, installs every missing engine, refreshes discovery, and fails if any engine still cannot be detected. It uses user-level Scoop packages on Windows, Homebrew formulae and a LibreOffice cask on macOS, and `apt-get`, `dnf`, `pacman`, `apk`, or `zypper` on Linux. Linux uses `sudo` when it is available; otherwise the package manager runs directly and may require an already privileged shell. `file2x deps install <engine>` limits installation to one engine. For FFmpeg or ImageMagick on Windows or macOS, `--manifest <path>` keeps the File2X-owned pinned-manifest installation path.

Calibre is intentionally excluded from the no-argument install set. On Windows amd64, `file2x deps install calibre` obtains the official Calibre 9.18.0 portable installer pinned by artifact SHA-256 and the digest of the installed files. The certificate fingerprint recorded in the manifest was reviewed when the pin was created. File2X does not perform an Authenticode check at runtime. File2X invokes that installer directly with one fixed transaction path, a replacement environment, a ten-minute deadline, bounded diagnostic output and disk use, and process-tree termination. Other platforms currently have no repository-pinned Calibre artifact. A local `--manifest`, a PATH executable, and a system package without a matching File2X receipt remain untrusted and cannot advertise or execute EPUB conversion.

The managed root, persistent settings, and capability cache live under the operating system's user configuration directory in `file2x`. Set `FILE2X_HOME` to an absolute or relative path to override that root, including for isolated automation. `file2x config show` prints the settings path, and `file2x deps status` prints the resolved root. Successful engine capability probes are cached for 24 hours and invalidated when executable identity changes.

File2X does not implement file uploads or remote conversion. `deps install` may initiate network access through Scoop, Homebrew, the selected Linux package manager, or a reviewed-manifest HTTPS download. The built-in manifest currently contains the exact Calibre 9.18.0 Windows amd64 artifact only. External engines remain separate processes with their own security boundaries.

Managed installation and repeat audits verify:

- An exact HTTPS artifact URL and exact HTTPS release source on the same publisher host
- A pinned version in both URLs, with mutable `latest` paths, query strings, fragments, and embedded credentials rejected
- Only explicitly declared redirect hosts
- The archive SHA-256 before extraction
- For Calibre, the recorded publisher, verification receipt, embedded manifest binding, and pinned installed-file digest
- Bounded, traversal-safe archive extraction
- A SHA-256 inventory of every installed regular file
- Exact detection of changed, missing, or added files
- Exact warnings and revocations in the repository-controlled review database

`verified` means those specific checks passed. It does not mean the engine is universally safe or free from undisclosed vulnerabilities. `warning`, `blocked`, and `unknown` preserve incomplete or adverse evidence. User-supplied manifests are always identified as user-reviewed rather than repository-approved.

The built-in manifest contains only the reviewed Calibre 9.18.0 Windows amd64 artifact. Other managed artifacts remain absent until their exact distributors, licenses, and update ownership are approved.

## Conversion behavior

- Existing output is rejected unless `--overwrite` is supplied.
- Every conversion writes a separate output path; the source path cannot be used as the destination.
- Routes are declared direction by direction. File2X never infers JPG to SVG, flattened-image to PSD, PDF to editable Office, or another semantically false conversion from generic read/write flags.
- PDF-to-PNG and PDF-to-SVG use MuPDF directly. PDF-to-JPG and PDF-to-WebP use an explicit MuPDF-to-PNG then ImageMagick route.
- Office conversion uses a restricted, temporary LibreOffice user profile and preserves the normal user profile.
- EPUB input supports PDF output only. It must pass bounded ZIP, path, XML, OPF, content-reference, script, DRM, and CVE-specific checks before Calibre can start.
- EPUB external URLs remain rejected by default. `file2x config set epub.allow-external-hyperlinks true` can persist the narrow exception, while `--allow-external-hyperlinks=true|false` overrides it for one command. The exception permits passive absolute HTTP(S) anchor `href` values, strictly validated address-only `mailto:` anchors, and absolute HTTP(S) EPUB 3 OPF metadata links whose relation is exactly `dcterms:conformsTo` or `a11y:certifierReport`. It does not resolve or fetch them. Remote images, stylesheets, fonts, scripts, frames, objects, embeds, SVG resources, CSS references, forms, unknown or misplaced metadata links, base URLs, refresh directives, other schemes, and every malformed, protocol-relative, credential-bearing, or control-character URL remain rejected.
- Calibre is invoked as the exact managed `ebook-convert` executable with two fixed path arguments, a replacement allowlisted environment, isolated empty state directories, bounded logs and disk use, a five-minute adapter deadline, and process-tree termination.
- The Calibre transaction is not an OS sandbox. Use external filesystem and network containment for hostile workloads; `--high-assurance` fails EPUB conversion closed because File2X cannot provide that containment itself.
- Generated EPUB PDFs must be nonempty, begin with `%PDF-`, contain at least one page, and pass MuPDF checks for unsafe active-content markers before atomic publication.
- Macro-bearing Office files, OOXML external resources, SVG entities, and SVG external resources fail security preflight. Validated passive OOXML hyperlinks and SVG anchors require per-scheme permission in the [local settings page](#local-settings-and-hyperlink-permissions).
- Animated GIFs, multi-page TIFFs, multi-page PDFs, and layered PSDs never silently lose items. Selection, preservation, or composite flattening is reported explicitly.
- Conversion happens in a restricted temporary directory beside the destination.
- The result is signature-checked and engine-probed before it is moved into place.
- Overwrites preserve the old file until the validated replacement can be committed.
- Compatible video remuxing preserves encoded streams without generation loss, but may retain a larger source bitrate than transcoding.
- Batch results remain in input order even when conversions execute concurrently.
- `--timeout` and context cancellation stop engine processes.
- Interactive terminals receive a progress bar on stderr without changing result output or JSON envelopes.
- `--json` returns one stable envelope with `ok`, `command`, and either `data` or `error`.
- Conversion JSON results include the requested mode, effective method, speed profile, and millisecond timings for detection, discovery, input probing, conversion, output validation, publication, and total processing.
- File paths are passed as individual process arguments. File2X never constructs a shell command.

Exit codes are 2 invalid input, 3 missing capability, 4 unsupported conversion, 5 engine failure, 6 timeout or cancellation, 7 output validation, 8 dependency failure, 9 output conflict, 10 unsupported EPUB, 11 unsafe EPUB, 12 EPUB DRM, 13 Calibre missing, 14 Calibre too old, 15 Calibre untrusted, 16 limit exceeded, 17 converter failure, 18 invalid PDF, 19 containment unavailable, and 1 unexpected internal failure.

## Releases

Public releases provide Windows amd64, macOS amd64 and arm64, and Linux amd64 and arm64 archives with `SHA256SUMS` and `SHA256SUMS.sigstore.json`. Do not use a release if the bundle is missing or verification fails. See [release verification](docs/SECURITY.md#verifying-release-artifacts) for signature and checksum instructions.

The public product version `1.0` corresponds to the semantic release tag `v1.0.0`. The pre-public `v0.1.0` release is not distributed here and predates self-update; upgrade from it by installing a public release manually. Release builds retain the semantic tag and a private dirty-build safety flag for self-update validation, while `file2x version` and its JSON envelope expose only the public product version.

## License

File2X is licensed under the [MIT License](LICENSE).

## Community and support

- Read [support guidance](SUPPORT.md) before opening an issue. Use the [question form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=question.yml) for usage help that the documentation does not answer.
- Report reproducible problems with the [bug form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=bug_report.yml), and propose changes with the [feature form](https://github.com/ignaciomontenegroc/File2x/issues/new?template=feature_request.yml).
- Report suspected vulnerabilities only through GitHub's [private vulnerability report](https://github.com/ignaciomontenegroc/File2x/security/advisories/new). Do not disclose vulnerability details or sensitive samples in a public issue. See the [security guidance](docs/SECURITY.md).
- Contributions are governed by the [contributing guide](CONTRIBUTING.md), [pull request checklist](.github/pull_request_template.md), and [code of conduct](CODE_OF_CONDUCT.md).
- Repository instructions for contributors and agents are in `AGENTS.md` and `.agents/skills/file2x/`.

See [supported formats](docs/SUPPORTED_FORMATS.md), [architecture](docs/ARCHITECTURE.md), [security](docs/SECURITY.md), [PDF backend decision](docs/PDF_BACKEND.md), [managed dependencies](docs/DEPENDENCIES.md), [implementation log](docs/IMPLEMENTATION_LOG.md), [third-party notices](THIRD_PARTY_NOTICES.md), and [contributing](CONTRIBUTING.md).
