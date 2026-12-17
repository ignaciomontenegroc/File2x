# File2X

[![CI](https://github.com/ignaciomontenegroc/File2x/actions/workflows/ci.yml/badge.svg)](https://github.com/ignaciomontenegroc/File2x/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/ignaciomontenegroc/File2x)](https://github.com/ignaciomontenegroc/File2x/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

File2X converts local files with a single executable for Windows, macOS, or Linux. All conversion code is written in this repository or provided by the Go standard library. Conversion never looks for external programs, downloads codecs, or sends files to a service.

**This build has 144 directed conversions.** Support depends on the file's codecs and layout. For example, many phone HEICs and lossy AVIFs use features this build cannot decode. See the [conversion matrix and limits](docs/SUPPORTED_FORMATS.md) before switching. Run `file2x formats` for the exact routes in your build and `file2x info <file>` to inspect a particular input.

## Build this version

Use Go 1.27.5 or newer from the repository root. Building may download the CLI argument parser and its dependencies. The resulting executable works offline without a Go installation.

```sh
go build -trimpath -buildvcs=false -o bin/file2x ./cmd/file2x
./bin/file2x doctor
```

On Windows use `bin/file2x.exe` as the output path and run `.\bin\file2x.exe doctor`. To install this checkout in your Go bin directory, use `go install -trimpath -buildvcs=false ./cmd/file2x`. Published versions may still use external programs.

## Quick start

```text
file2x png photo.jpg
file2x webp one.png two.png --jobs 2 --output-dir converted
file2x webp photo.png --webp-quality 85
file2x png diagram.svg --width 1600
file2x ico logo.svg --icon-sizes 16,32,48,256
file2x png diagram.svg --background "#123456" -o diagram-dark.png
file2x png animation.gif --select 3
file2x pdf pages.tiff
file2x pdf report.docx
file2x png report.pdf --select 1 --density 144
file2x flac recording.wav
file2x mp3 recording.flac
file2x mp4 animation.gif --width 640
file2x mov clip.mp4 --mode copy
file2x m4a clip.mp4
file2x info recording.flac --json
```

Put the output format first, followed by one or more input paths. File2X checks signatures, inspects the source, creates a private temporary directory beside the destination, and validates the result before publishing it. The original file stays in place. Existing destinations require `--overwrite`. A failed batch may have already published earlier outputs.

| Option | Behavior |
| --- | --- |
| `-o`, `--output` | Choose an exact path for one input. Otherwise the new file is written beside the original. |
| `--output-dir` | Choose a directory for one or more results. Mutually exclusive with `--output`. |
| `--jobs` | Use 1 to 64 workers. The default of 0 chooses a bounded number automatically. |
| `--select N` | Choose a one-based frame, page, or icon. Required when multiple items would become one image. |
| `--icon-sizes` | Create up to 16 square ICO entries from one image. Supply distinct sizes from 1 to 256, such as `16,32,48,256`. Use this in place of `--width` and `--height`. |
| `--width`, `--height` | Fit an image or transcoded video within the requested size while preserving the aspect ratio. Very large requests are rejected before allocating output pixels. |
| `--density` | Set the DPI for image PDF creation or SVG and PDF rasterization. Default 144, range 36 to 1200. |
| `--mode` | `auto` prefers compatible stream copies. Use `copy` to require a lossless container change or `transcode` for supported frame conversions. |
| `--background` | Keep transparency with `transparent` or use a color such as `white` or `"#123456"`. SVG to PNG keeps transparency by default. JPEG and HEIC default to white. |
| `--webp-quality` | Omit for lossless WebP. Set 1 to 100 for lossy VP8 with lossless alpha. Even 100 uses chroma subsampling. |
| `--speed` | `fast`, `balanced` (default), or `quality` adjust JPEG quality and PNG compression. |
| `--timeout` | Bound the batch, default `5m`. Long in-process codec operations can finish their current step before observing cancellation. |
| `--json` | Emit structured results and disable progress. `--no-progress` suppresses interactive progress without JSON. |

MP4 frame conversion uses H.264 intra PCM, which can produce very large files. AVI and MOV frame output uses Motion JPEG. Conventional H.264 and HEVC tracks can change containers when compatible, but the frame decoder cannot resize them or make GIFs from them.

JPEG, PNG and WebP images with a supported EXIF orientation are turned upright before resizing. `file2x info` shows the resulting dimensions. For an ICO it lists the dimensions of each entry in `--select` order.

## Diagnostics

Use `file2x formats --json` for directed paths, `file2x info <input> --json` for detection, routes, and effective policy, and `file2x doctor` or `file2x deps status` for built-in support. The JSON engine identifier is `file2x`. The previous dependency installer, removal, and audit commands are no longer part of the CLI. Existing managed installations are left untouched.

An inspection can succeed while reporting security findings in `data.detection.security_risks`. Inspect that list and `data.targets` before planning conversions. A listed route is conditional on the specific file using supported features. Unsupported requests fail without an external fallback.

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

Settings live under the per-user File2X root. `FILE2X_HOME` can isolate them. Document and SVG conversion never fetches external resources. Passive links render as visible content only. The in-process checks do not provide operating-system isolation. `--high-assurance` continues to reject EPUB conversion when such containment is required.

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

Self-update supports Windows amd64, macOS amd64 and arm64, and Linux amd64 and arm64. It works with a tagged release installed from the release archives or with `go install`, provided the directory containing the running executable is writable by the current user and the GitHub repository and release assets are publicly readable. The updater does not read GitHub tokens or other credentials. It never installs to `GOBIN`, searches `PATH` for another copy, or requests administrator access. A private release, system-wide installation, or otherwise read-only installation fails with remediation instead of writing elsewhere.

The updater queries the GitHub releases API and ignores drafts and prereleases. It accepts only the exact archive for the current platform and the release's `SHA256SUMS`, downloads both over HTTPS with a restricted redirect-host policy and size limits, verifies the archive's SHA-256 before extraction, requires the release workflow's exact archive layout, rejects links and unsafe paths, and runs the extracted executable directly to confirm that its reported version matches the selected release. SHA-256 proves that the archive matches the checksum published with the selected GitHub release; it is not a substitute for repository security, release-process controls, or publisher signing.

On macOS and Linux, File2X prepares and validates a same-directory replacement before atomically renaming it over the running executable, while retaining a verified backup until the new file is installed. Windows cannot replace a running `.exe`, so File2X starts the validated new executable as a hidden helper with an inherited process-lifetime handle. After the original process exits, the helper uses Windows `ReplaceFileW` with a backup, then starts a second hidden cleanup process. The command reports that the update is staged, not already installed, while this handoff is pending.

Failures before replacement leave the original installation in place. If replacement or rollback reaches an uncertain state, File2X reports that uncertainty and retains recovery files for independent verification instead of claiming that the original was preserved. Cleanup is conservative: temporary or backup files are removed only when the installed state is known to be safe. Development, prerelease, dirty, missing, or otherwise invalid current version metadata cannot be compared safely, so `file2x update` refuses to replace such a build. This includes any executable built from a checkout with `go build` or `go install ./cmd/file2x`, which reports the version `dev`. For these builds, `file2x update --check` still succeeds: it reports the status `development_build` and the latest stable release, if one exists, without selecting an update. To update a build made from source, rebuild it from an up-to-date checkout; to use self-update, install a tagged stable release manually.

## Build and test

GitHub Actions runs CI on pull requests and pushes to `main`. You can also run individual suites locally. The test runner is ordinary Go code and does not call Codex or any AI service.

Use `quick` for a short deterministic check while editing. The `full` suite checks formatting, whitespace, module checksums and tidiness, static analysis, deterministic tests, a 65 percent statement-coverage floor, and a production build. The `release` suite scans for reachable Go vulnerabilities, validates workflow and license contracts, and cross-builds every supported release target with release metadata. The `all` suite combines full, race, release, and strict live conversions through every tested engine. The runner streams every command and writes `.verification/test-report.json` and `.verification/coverage.out`.

Run `go run ./tools/testsuite full` for deterministic checks and `go run ./tools/testsuite race` for race detection. The CLI exposes the same suites as `file2x test full` and `file2x test race` from a source checkout. The optional `live` suite exercises the old adapters for reference comparisons. Those programs are never used for normal CLI conversions.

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
