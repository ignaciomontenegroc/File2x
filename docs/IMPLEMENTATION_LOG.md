# Implementation log

## 2026-12-12, image conversion and inspection

- Added BMP, GIF, ICO and TIFF output for SVG, PSD composites and selected PDF pages, bringing the catalog to 144 directed pairs.
- Added local linear and radial SVG gradients, transparent PNG output with optional backgrounds, and multi-size ICO creation. SVG inspection recognizes inert C2PA metadata and conversion reports when credentials are omitted.
- Made JPEG, PNG and WebP inspection and conversion agree on EXIF orientation. Text inspection now reports dimensions, icon entries, page and frame counts, duration and stream details when available.

## 2026-12-12, expanded built-in conversions

- Added MPEG-1 Layer III encoding and decoding, lossy WebP with alpha, lossless RGB AVIF and HEVC intra PCM stills. The catalog now lists 132 directed pairs. The [format limits](SUPPORTED_FORMATS.md) describe the profiles accepted by each decoder.
- Added GIF, AVI, MP4 and MOV frame conversion, including aspect-preserving resizing, timing checks and compatible PCM audio. MP4 and MOV can still use packet copy.
- Added text and vector rendering to PDF previews. Improved Word tables and paragraph styles, spreadsheet formatting, and grouped slide shapes.
- Added a CI check that builds the executable without cgo and runs a sample for every advertised pair with an empty executable search path. The initial 78 pairs passed on hosted Windows, Ubuntu and macOS, including Apple Silicon. The expanded 132-pair test also passed locally on Windows amd64.

## 2026-12-12, initial built-in conversions

- Switched the CLI to in-process conversion using first-party Go code and the Go standard library. The built-in catalog has 78 directed pairs. It covers 76 of the former 209 declared pairs and adds MP4 and MOV audio extraction to M4A. Actual support depends on codecs, layout and file features. See [supported formats](SUPPORTED_FORMATS.md).
- Built with Go 1.27.5 and cgo disabled for Windows amd64, Linux amd64 and arm64, and macOS amd64 and arm64. Verified the conversion import graph on all three operating system targets.
- Ran the compiled CLI on Windows amd64 and Ubuntu 24.04 amd64 under WSL 2. With an empty executable search path and a fresh settings root, used one supported fixture per input format to exercise every pair listed by `formats --json`. Compared SHA-256 digests of the 78 resulting files. All matched between platforms. Neither run created a dependency directory. This checks the sample files only. The macOS and ARM64 builds were cross-compiled without runtime testing.
- Added tests for lossless pixels and samples, transparent SVG output at different resolutions, multipage selection, searchable documents, packet copying, malformed inputs, unsupported requests, and cancellation before publication.

## 2026-12-04

- Live-tested the SVG-to-PNG transparency fix through the public CLI on Ubuntu 22.04.5 LTS (linux/amd64, Go 1.27.4) with ImageMagick 7.1.2-35 Q16-HDRI and Inkscape 1.1.2. A fixture with an unpainted background and an opaque blue rectangle changed from background alpha 1 to 0; foreground alpha stayed 1. A resized 10×5 PNG kept the same alpha values, and SVG-to-JPG still produced a white opaque background.
- Also exercised image conversion and frame selection, parallel batch output, audio/video conversion and stream copy (FFmpeg 4.4.2), PDF raster routes (MuPDF 1.19.0), and DOCX-to-PDF (LibreOffice 7.3.7.2). The available MuPDF and LibreOffice versions reproduced the baseline failures in PDF-to-SVG naming and DOCX hyperlink checks. EPUB preflight worked, but EPUB-to-PDF could not run without a repository-pinned Calibre artifact for Linux.

- Verified AAC to OGG (Vorbis), AAC to Opus, and MP4 to WebM (VP9 and Vorbis) through the public CLI with Ubuntu 22.04.5 LTS (amd64), Go 1.27.4, and Ubuntu FFmpeg 4.4.2-0ubuntu0.22.04.1 with `libvorbis` and `libopus`. Confirmed output codecs with FFprobe from the same package.
- On the same Linux setup, reproduced a WebM copy rejection with a test FFmpeg wrapper that advertised Matroska input, a WebM muxer, and only experimental audio encoders. After the discovery fix, both `--mode copy` and `--mode auto` used the real FFmpeg to remux VP9 and Opus from MKV to WebM. FFprobe confirmed the codecs, and FFmpeg stream hashes matched the input for both outputs.

## 2026-11-09

- Pinned sigstore/cosign-installer to v4.1.3 (`756fe2d284c7292c4e9b62c8a28f1e5629c59532`). The tag points at that commit. The action default is Cosign v3.1.4, and the embedded bootstrap checksums match the published v3.1.4 release checksums.
- Reviewed GHSA-jcjq-mph4-hxr5, published on 2026-11-06. It affects Calibre through 9.17.0 and is fixed in 9.18.0.
- Raised the managed Calibre floor from 9.17.0 to 9.18.0 and replaced the pinned Windows amd64 installer with official Calibre 9.18.0. The published SHA-512, Kovid Goyal GPG signature, and previously reviewed Authenticode certificate matched. The installed payload digest is `fb092c2546c3d4a90f5f0618c9081d432d4c695efc62814bf24762ade4f6d213`.
- Raised the ImageMagick doctor warning floor from 7.1.2-34 to 7.1.2-35 for GHSA-q66g-3m63-78mh, GHSA-xvqp-rcj6-3h2q, GHSA-hpjv-7vmp-f58w, and GHSA-5jwm-r7f4-4m53, published on 2026-11-01. File2X does not bundle ImageMagick.
- Replaced the single LibreOffice numeric floor with a two-line warning: 26.2.6 or newer on the 26.2 line, or 26.8.1 or newer on the 26.8 line. CVE-2026-76181 is fixed in those releases, and 26.8.0 still warns.

## 2026-10-27

- Pinned GitHub Actions to current releases by full commit SHA: actions/checkout v7.0.1, actions/setup-go v7.0.0, actions/upload-artifact v7.0.2, and actions/download-artifact v8.0.2. sigstore/cosign-installer remains v4.1.2, which is still the latest release.
- Reviewed Calibre advisories published on 2026-10-23. GHSA-j83h-w5r3-c5gh and GHSA-p6vv-c8p7-3gq5 are fixed in 9.16.0. GHSA-gr6x-pmw6-7mv2, the HTML entity decoder issue GHSA-j84x-7j7f-vwx9, and the remaining Content Server and SMTP advisories are fixed in 9.17.0.
- Raised the managed Calibre floor from 9.15.0 to 9.17.0 and replaced the pinned Windows amd64 installer with official Calibre 9.17.0. The published SHA-512, Kovid Goyal GPG signature, and previously reviewed Authenticode certificate matched.
- Re-ran `go get -u` and `go mod tidy` on Go 1.27.3. Cobra v1.10.2, pflag v1.0.10, mousetrap v1.1.0, and govulncheck v1.9.0 were already current, so the module files did not change. The repository has no npm, pip, or Docker dependencies, and FFmpeg, ImageMagick, MuPDF, and LibreOffice remain system packages rather than bundled pins.
- Restricted FFmpeg and ffprobe to `-protocol_whitelist file`, `file:` paths, and an explicit signature demuxer so `hls`, `concat`, and `*_pipe` are never auto-probed.
- Added doctor warnings for ImageMagick 7.1.2-34, LibreOffice 26.2.5, FFmpeg 9.0.2, and MuPDF 1.28.5 after checking the publishers' advisories. MuPDF 1.28.5 remains affected by CVE-2026-112036.
- Capped FFmpeg conversion directories at 4 GiB and LibreOffice conversion directories at 1.5 GiB, with a 1 GiB LibreOffice PDF cap.
- Extended `deps audit` to LibreOffice and MuPDF and added Dependabot, changelog, root security policy, gitleaks, and checkout credential hardening.
- Bound managed Calibre execution to the embedded manifest: the receipt stores that manifest hash and the pinned payload digest `f5d9a82b5c61146c01c303a6daf52f4b058f5a5c5315ec1bb2cb4f875e648c9e`, and audit recomputes the digest from the installed files. The publisher pin is recorded as `pinned_artifact` with `recorded-certificate-sha256`. File2X does not claim an Authenticode check.
- Capped MuPDF output directories at 1 GiB and PNG rasters at 8192 pixels per side and 32 million pixels. SVG preflight now reads the full accepted input, with one 64 MiB limit. Windows temporary and cache directories receive an owner-only DACL.

## 2026-10-21

- Raised the build and release toolchain floor from Go 1.26.6 to Go 1.27.3, the current stable release. Go 1.26.6 is affected by standard-library and toolchain advisories fixed in Go 1.26.9, Go 1.26.10, Go 1.27.2, and Go 1.27.3, including GO-2026-6809.
- Bumped the indirect pflag module from v1.0.9 to v1.0.10. Cobra remains at v1.10.2, the latest v1 release.
- Updated the pinned govulncheck module from v1.6.0 to v1.9.0.
- Reviewed Calibre advisories published after 2026-07-26. CVE-2026-73248 bypasses the 9.10.0 Python template fix through 9.11.0, and the later Content Server, FB2, and PalmDoc advisories are fixed by 9.15.0. The PalmDoc advisory lists 9.13.0 as patched, but fix commit 2598d34 shipped in 9.14.0.
- Raised the managed Calibre floor from 9.10.0 to 9.15.0, kept the CVE-2026-53511 block, and recorded the new blocks in `advisories.json` with review date 2026-10-21.
- Replaced the pinned Windows amd64 installer with official Calibre 9.16.0 after its published SHA-512, Kovid Goyal GPG signature, and previously reviewed Authenticode certificate matched. NVD CVE-2026-105080 is a ConvertX defect, not a Calibre release defect.

## 2026-08-23

- Raised the build and release toolchain floor to Go 1.26.6 after `govulncheck` identified five reachable standard-library vulnerabilities in Go 1.26.5.
- Added the Go runtime and standard-library license to release archives and made updater validation require the complete nine-entry package layout.

## 2026-08-08

- Separated the public product version from internal semantic release and dirty-build metadata used by self-update.
- Made `file2x version` print only `file2x version 1.0` and reduced its JSON data to the single public version field.
- Mapped the public `1.0` product version to future release tag `v1.0.0` without changing the published historical `v0.1.0` release.
- Updated release packaging to validate the exact public version contract and removed unused build-date provenance.

## 2026-08-02

- Licensed File2X source under the MIT License and linked the project license from the README and third-party notices.
- Made version reporting read tagged Go module and VCS metadata, while retaining explicit release build values.
- Added a tag-triggered GitHub release workflow for Windows amd64, macOS amd64 and arm64, and Linux amd64 and arm64 archives with SHA-256 checksums.

## 2026-07-28

- Added the code-only `tools/testsuite` runner with quick, full, race, live, and all layers. It streams named stages, writes an ignored JSON report and coverage profile, supports fail-fast or keep-going execution, and never invokes Codex or another AI service.
- Made the full layer enforce formatting, whitespace, module verification and tidiness, vet, deterministic tests, a 65 percent statement-coverage floor, and a production build. The merged branch measures 69.1 percent deterministic statement coverage.
- Gated native converter tests behind `FILE2X_LIVE_TEST=1`, added strict missing-engine behavior through `FILE2X_LIVE_REQUIRED=1`, and generated bounded audio, video, image, PDF, DOCX, and EPUB fixtures entirely in test code.
- Added live MuPDF PDF-to-PNG/SVG, LibreOffice DOCX-to-PDF, and trusted Calibre EPUB-to-PDF cycles with source-preservation and output-validation assertions. Strict live verification passed FFmpeg, ImageMagick, MuPDF, LibreOffice, and Calibre on Windows amd64.
- Fixed Windows LibreOffice discovery to prefer the console launcher, use an isolated temporary profile, allow a bounded one-minute cold probe, and clean up the profile. This prevents the GUI launcher from detaching headless processes during version discovery.
- Passed the final full deterministic gate, strict live engine gate, and Windows race-enabled gate. CI now runs the same full and race suite commands used locally.

## 2026-07-26

- Scoped managed dependency discovery to the engine required by each route. Core image, PDF, Word, and PowerPoint commands no longer hash an unrelated managed Calibre payload, while requested managed engines still pass the complete receipt, checksum, and advisory audit.
- Reused a managed audit result within one command so EPUB planning does not hash the same Calibre installation once for directory discovery and again for executable trust.
- Combined PDF page-count and active-content inspection into one MuPDF process. This reduces conversion-time engine launches from 3 to 2 for PDF to PNG or SVG, Office or EPUB to PDF, and from 5 to 3 for PDF to JPEG.
- Added bounded in-process PNG and JPEG output validation after signature checking. Common ImageMagick conversions, including PNG, JPEG, HEIC, and SVG inputs targeting PNG or JPEG, now use 2 engine launches instead of 3.
- Added regression coverage for route-scoped managed lookup, single-launch MuPDF validation, unsafe PDF rejection, native output validation, invalid output rejection, and output-probe intent propagation.
- Live planning of a safe EPUB fixture improved from 25,256.91 ms to 8,609.38 ms on the verification machine. Repeated image and PDF runs showed substantially lower discovery timings, but total external-engine timings were too noisy for a reliable end-to-end percentage.
- A live EPUB conversion reached the verified Calibre engine but failed in Calibre's renderer with `GPU state invalid`; no output was published. Word, PowerPoint, and HEIC live fixtures were unavailable, so their adapter-equivalent process reductions are verified by tests and route analysis rather than fresh end-to-end samples.

## 2026-07-25

- Added EPUB detection and bounded hostile-container preflight, including exact mimetype ordering, canonical package resolution, path and collision policy, XML and expansion limits, script and remote-reference rejection, DRM rejection, and a defense for CVE-2026-53511 style Calibre metadata.
- Added the single EPUB-to-PDF route through a verified managed stable Calibre 9.10.0 or newer, with 9.11.0 recorded as the current release recommendation at implementation time.
- Added repository-pinned Calibre signer, verification, immutable artifact, SHA-256, installed-file inventory, advisory, and executable identity checks. PATH, system, local-manifest, prerelease, older, revoked, and tampered Calibre builds cannot execute.
- Pinned the official Authenticode-signed Calibre 9.11.0 portable installer for Windows amd64 and added bounded direct managed extraction with a fixed argument, replacement environment, process-tree termination, and post-extraction link, reparse-point, type, size, entry-count, and executable-ambiguity checks.
- Added restricted per-conversion Calibre state, replacement environment, fixed argv, no Python templates, bounded concurrency, logs, disk, input, output, and timeout behavior, plus Windows job-object or Unix process-group cleanup.
- Required generated EPUB PDFs to pass `%PDF-`, size, page-count, unsafe active-content, and MuPDF validation before atomic publication. High-assurance mode fails closed because the transaction is not an OS sandbox and cannot itself contain filesystem or network access.

## 2026-07-23

- Extended `file2x deps install` to Homebrew on macOS and to `apt-get`, `dnf`, `pacman`, `apk`, or `zypper` on Linux, with interactive `sudo` support and platform package mappings for all four engines.
- Added standard macOS LibreOffice application discovery and package-manager command-contract tests.
- Passed the full test suite, vet, race-enabled tests, and CGO-free cross-builds for macOS and Linux on amd64 and arm64. Native macOS and Linux installation remains to be live-tested.

## 2026-07-22

- Audited the repository documentation against the format-first CLI, current flags, dependency commands, environment configuration, CI matrix, cache behavior, and network boundaries.
- Replaced same-kind Cartesian capability generation with an explicit directed route catalog and rejected false reconstruction routes such as JPG to SVG or flattened images to PSD.
- Expanded the taxonomy and signature inspection to PDF, Office, SVG, PSD, M4A, GIF, TIFF/TIF, BMP, ICO, AIFF, Opus, AVI, and MPG/MPEG while retaining the stable JSON value `image` for raster kinds.
- Added bounded OOXML ZIP and relationship inspection, compound Office detection, macro and external-link rejection, SVG entity and external-resource rejection, and tests for misleading extensions and hostile markers.
- Selected optional external MuPDF `mutool` for PDF input after reviewing current upstream output support, platform builds, CVE publication, distribution, and AGPL/commercial licensing. File2X does not bundle or auto-install it.
- Added page-aware MuPDF routes to PNG and SVG plus explicit MuPDF-to-PNG then ImageMagick routes for JPG and WebP. PDF engine live verification remains blocked because `mutool` is not installed in this workspace.
- Added DOCX, DOC, XLSX, XLS, PPTX, and PPT to PDF through a restricted per-conversion LibreOffice profile with MuPDF output validation. Live Office verification remains blocked because LibreOffice and MuPDF are not installed.
- Added SVG raster/PDF routes with structured density and dimension options, PSD composite flatten routes with explicit layer-loss reporting, and item selection or preservation policy for PDFs, GIFs, TIFFs, and other multi-item images.
- Added and live-tested FFmpeg M4A, AIFF, Opus, AVI, and MPG routes on FFmpeg 8.1.2.
- Live-tested ImageMagick 7.1.2-27 common and secondary raster cycles, safe SVG rasterization, PSD composite flattening, and animated GIF selection. PDF-producing ImageMagick paths remain environment-limited because MuPDF validation is unavailable.
- Added an interactive conversion progress bar with true FFmpeg timestamp progress, batch aggregation, and automatic suppression for JSON and redirected output.
- Added complete managed-dependency auditing with explicit verified, warning, blocked, and unknown evidence.
- Added immutable HTTPS source rules, approved redirect hosts, complete installed-file SHA-256 inventories, and fail-closed engine discovery.
- Added repository-controlled exact build warnings and revocations with stale-data reporting.
- Restored the `deps` CLI family after the format-first command refactor and exposed audits through `deps audit`, `deps status`, installs, and `doctor`.
- Created the Go 1.26/Cobra command surface and typed JSON/error contracts.
- Separated file signatures, runtime engine discovery, adapters, planning, transactional conversion, process execution, and dependency management.
- Added ImageMagick runtime format probing and a restrictive per-invocation policy.
- Added FFmpeg demuxer, muxer, encoder, FFprobe, audio, and video handling.
- Added File2X-owned HTTPS/SHA-256 archive installation with receipts and guarded removal.
- Raised the build floor to Go 1.26.5 after `govulncheck` identified GO-2026-5856 in the local Go 1.26.4 TLS path; pinned `govulncheck` v1.6.0 in CI.
- Added system-first compatible engine fallback, atomic no-clobber publication, bounded dependency expansion, and consistent CLI invocation errors.
- Re-ran `govulncheck` with the repository-selected Go 1.26.5 toolchain; no vulnerabilities were found.
- Installed user-level GCC 15.2.0 and passed `go test -race ./...` natively on Windows; production builds continue to use `CGO_ENABLED=0`.
- Verified live capability cycles for WAV, FLAC, MP3, AAC, and OGG plus MP4, MOV, MKV, and WebM on FFmpeg 8.1.2.
- Installed signed ImageMagick 7.1.2-27 Q16-HDRI and verified live JPG, PNG, WebP, and AVIF conversion cycles.
- Fixed ImageMagick 7 subcommand ordering and deterministic multi-image probing; the current route policy requires selection or preserves all items instead of reducing inputs implicitly.
- Verified HEIC-to-PNG through the real CLI with libheif's canonical two-image HEIC fixture; the resulting PNG was 1280x854 and passed ImageMagick validation.
- Cross-built Windows amd64, macOS amd64/arm64, and Linux amd64/arm64 with CGO disabled.
- Exercised Unicode and spaced paths, misleading extensions, missing/corrupt inputs, unavailable ImageMagick, deadlines, output collisions, transactional overwrite, and batch naming.
- Verified live WAV-to-FLAC and MP4-to-WebM conversion with FFmpeg 8.1.2.
- Added conservative automatic and explicit stream-copy remuxing for compatible video containers.
- Added fast, balanced, and quality profiles for FFmpeg and ImageMagick encoders.
- Made conversion discovery engine-specific, added a 24-hour executable-identity capability cache, and deferred managed directory audits until an engine command needs them.
- Added bounded, order-preserving batch concurrency with serial automatic video scheduling.
- Added structured per-result timings for detection, discovery, probing, conversion, output validation, publication, and total processing.
- FFmpeg and ImageMagick built-in managed artifacts remain intentionally empty pending approval of exact third-party binary sources and license or supply-chain ownership. Calibre 9.11.0 for Windows amd64 is pinned after publisher signature, artifact hash, published checksum, and advisory review.
