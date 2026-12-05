# File2X complete CLI and feature reference

This reference describes the public surface implemented by the current File2X source checkout. If an installed executable differs, its live `--help`, `formats --json`, and `info --json` output take precedence.

File2X does not have a separate runtime feature-flag registry. Its public controls are the CLI flags below, the local settings page and persistent per-format hyperlink permissions, and the `FILE2X_HOME` storage-root override. Platform-specific Go build constraints are implementation details, not user feature flags.

## Feature map

File2X provides these operational features:

- Local-only conversion orchestration. It does not upload inputs or provide remote conversion.
- Explicit directed routes discovered from compatible ImageMagick, FFmpeg and FFprobe, MuPDF, LibreOffice, and trusted managed Calibre engines.
- Signature, container, and bounded structural detection instead of trusting filename extensions alone.
- Source preservation, distinct destination enforcement, restricted temporary conversion, output signature and engine validation, and transactional publication.
- Multi-input batches with bounded concurrency, input-ordered results, completion estimates, and interactive progress on stderr.
- Video stream-copy or transcode selection plus encoding speed profiles.
- Explicit page, frame, or item selection, multi-item preservation where supported, PDF and SVG raster controls, and explicit PSD composite flattening.
- Security preflight for Office, SVG, EPUB, and PDF paths, including macro, external-resource, active-content, DRM, limit, and trust checks.
- Local settings page with persistent Office/EPUB/SVG passive HTTP, HTTPS, and mailto permissions, per-invocation overrides, and EPUB fail-closed high-assurance mode.
- Runtime diagnostics, per-file route inspection, dependency status, integrity and provenance audits, managed installation and removal, and a capability cache.
- Stable JSON result envelopes and typed exit codes for automation.
- Read-only stable-release checks and verified in-place self-update of the running File2X executable.
- A source-checkout regression runner with quick, full, race, release, live, and all suites.
- Compact public version reporting without commit, dirty-state, pseudo-version, or build-date disclosure.

## Complete command surface

| Command | Behavior | Mutation class |
| --- | --- | --- |
| `file2x <format> <input> [input...]` | Plan, execute, validate, and publish one or more conversions | Creates outputs; `--overwrite` may replace an existing output |
| `file2x formats` | Report directed routes and engine inventory available now | Read-only |
| `file2x info <input>` | Detect one input, probe metadata, and report available and unavailable routes or security rejection | Read-only |
| `file2x config show` | Show persistent settings and the exact settings-file path | Read-only |
| `file2x settings [--no-open]` | Open the local settings page, or print its private URL; keep command running while editing | Saves persistent settings only on explicit Save |
| `file2x config set <setting> <true|false>` | Persist one hyperlink scheme permission; legacy EPUB aggregate remains supported | Persistent mutation |
| `file2x doctor` | Report engine discovery, paths, security controls, capability gaps, audits, and remediation | Read-only |
| `file2x deps status` | Report the managed root, receipts, audits, engines, and available route count | Read-only |
| `file2x deps audit [ffmpeg|imagemagick|calibre]` | Audit one named receipt-aware engine or all three | Read-only |
| `file2x deps install [ffmpeg|imagemagick|mupdf|libreoffice|calibre]` | Install one engine or all missing standard engines and verify rediscovery | Network, package, and filesystem mutation |
| `file2x deps remove <ffmpeg|imagemagick|calibre>` | Remove only the selected File2X-managed engine directory | Destructive mutation |
| `file2x update --check` | Compare the current stable build with the highest stable public GitHub release | Read-only network operation |
| `file2x update` | Validate and replace only the running File2X executable | Network and executable mutation |
| `file2x version` | Print the compact public product version | Read-only |
| `file2x test [quick|full|race|release|live|all]` | Run repository checks from inside a File2X source checkout | Writes `.verification` reports and normal build or test artifacts |

Parent commands `config` and `deps` show help when invoked without a subcommand. Cobra also exposes `help` and `-h, --help` for the root and every command. Shell completion is deliberately disabled.

## Format vocabulary and declared routes

`file2x formats --json` is always authoritative for the current machine. The bounded vocabulary is:

| Family | Formats and direction notes | Primary engines |
| --- | --- | --- |
| Raster | HEIC, HEIF, JPG, PNG, WebP, AVIF, GIF, TIFF, BMP, ICO; supported raster inputs convert among declared raster targets and to PDF when capabilities exist | ImageMagick, plus MuPDF to validate PDF output |
| Layered image | PSD input to JPG, PNG, WebP, or PDF; always flattened from the composite | ImageMagick, plus MuPDF for PDF validation |
| Vector | SVG input to JPG, PNG, WebP, or PDF; SVG output only from one selected PDF page | ImageMagick or MuPDF |
| PDF | PDF input to PNG or SVG through MuPDF, and to JPG or WebP through MuPDF then ImageMagick | MuPDF and optionally ImageMagick |
| Office document | DOCX or DOC input to PDF | LibreOffice plus MuPDF validation |
| Spreadsheet | XLSX or XLS input to PDF | LibreOffice plus MuPDF validation |
| Presentation | PPTX or PPT input to PDF | LibreOffice plus MuPDF validation |
| Publication | EPUB input to PDF only | Trusted managed Calibre plus MuPDF validation |
| Audio | MP3, WAV, FLAC, AAC, OGG, M4A, AIFF, Opus converted among the other declared audio formats | FFmpeg and FFprobe |
| Video | MP4, MOV, MKV, WebM, AVI, MPG converted among the other declared video containers | FFmpeg and FFprobe |

Accepted aliases normalize as follows: `jpeg` to `jpg`, `tif` to `tiff`, `aif` to `aiff`, and `mpeg` to `mpg`.

Declared vocabulary is not the same as runtime support. A route appears only when every engine step and output validator is detected with the required read and write capabilities. File2X never invents raster-to-SVG, raster-to-PSD, PDF-to-editable-Office, DRM removal, EPUB option passthrough, or another reconstruction route.

## Every global and conversion flag

| Flag | Default | Accepted values and exact scope |
| --- | --- | --- |
| `--json` | `false` | Global. Emit one JSON envelope for conversions and supported result commands. Help remains text and `test` rejects JSON. Conversion progress is suppressed. |
| `--timeout <duration>` | `5m` | Global flag. Must be greater than zero and use a Go duration such as `30s`, `2m`, or `1h`. For conversion, one deadline covers discovery, planning, execution, validation, and publication of the whole batch. It also bounds context-aware inspection, discovery, dependency status/audit/install, and update operations. It does not bound `test`, config, version, dependency removal, or the `settings` server (Ctrl+C or 15-minute idle expiry). |
| `-o, --output <path>` | none | Conversion only. Exact destination and exactly one input. Cannot be combined with `--output-dir`; cannot equal the source. |
| `--output-dir <directory>` | none | Conversion only. Create generated output names from source basenames. Works with one or many inputs and cannot be combined with `--output`. Duplicate resolved destinations fail. |
| `--overwrite` | `false` | Conversion only. Replace an existing regular output after validating the new file. It never permits source replacement, directory replacement, symbolic-link replacement, or reparse-point replacement. |
| `--mode <mode>` | `auto` | Conversion only. Accepts `auto`, `transcode`, or `copy`. Copy behavior is valid only for compatible video remux routes. |
| `--speed <profile>` | `balanced` | Conversion only. Accepts `fast`, `balanced`, or `quality`. It affects selected FFmpeg and ImageMagick encoders and has no effect on stream copy. |
| `--jobs <n>` | `0` | Conversion only. Accepts `0` through `64`. Zero selects automatic scheduling; explicit values are capped to the input count. |
| `--select <n>` | `0` | Conversion only. Zero means no explicit selection. Positive values are 1-based and must not exceed the probed item count. Route policy determines whether selection is required, optional, preserving, or rejected. |
| `--density <dpi>` | `144` | Conversion only. Accepts `36` through `1200`. Used for PDF-to-raster and SVG rasterization, not PDF-to-SVG, audio, video, or Office-to-PDF. |
| `--width <pixels>` | `0` | Conversion only. Accepts `0` through `1000000`. A zero dimension is aspect-derived. Applies to ImageMagick raster output and PDF-to-raster routes. |
| `--height <pixels>` | `0` | Conversion only. Same bounds and scope as `--width`. Both may define a maximum output box. |
| `--no-progress` | `false` | Conversion only. Disable the estimated completion announcement and progress bar. `--json` also suppresses both. |
| `--high-assurance` | `false` | Conversion only. EPUB-specific fail-closed control. It rejects EPUB conversion because the current runner cannot prove OS-enforced filesystem and network containment. |
| `--allow-external-hyperlinks[=true|false]` | saved setting, otherwise `false` | Conversion and `info` only. An explicit value overrides the saved EPUB policy for one command. It is valid only for EPUB input. Use `=false` to override a saved `true`. |
| `-h, --help` | `false` | Root and every command. Print human-readable help. Help is never JSON. |

### Conversion control behavior

- Default output is beside the input, with the source basename and requested extension. File2X creates an explicit output directory when needed.
- Multiple inputs that resolve to the same destination fail before conversion. On Windows, destination collision checks are case-insensitive.
- `--mode auto` copies the first video stream and optional first audio stream only when a conservative target-container codec matrix accepts them. Otherwise it transcodes.
- `--mode copy` fails on incompatible codecs or non-video routes instead of silently transcoding. AVI and MPG are transcode-only targets.
- `--mode transcode` always decodes and encodes again. All non-video routes are transcodes.
- `--speed` affects H.264, VP8 or VP9, FLAC, PNG, WebP, HEIC, HEIF, and AVIF settings where the selected route has a profile. Some routes accept the flag without a route-specific effect.
- Automatic `--jobs 0` keeps video serial. Non-video batches use at most four workers, also bounded by processor count and input count.
- Successful batch results remain in the same order as inputs. The first execution failure cancels remaining work, but earlier outputs may already have been published. The error envelope does not include partial results. Inspect planned destinations independently, preserve verified completed outputs, and retry only unresolved inputs without blindly enabling overwrite.
- A multi-page PDF or a multi-item raster input needs `--select` when the target cannot preserve multiple items. Routes to GIF, TIFF, ICO, or PDF preserve all items by default when supported. An explicit selection intentionally converts one item.
- PSD always uses the flattened composite and rejects `--select`.
- Office and EPUB routes render the complete document and expose no sheet, slide, page, viewer, plugin, or engine-option passthrough.
- Interactive conversions write the ETA and progress to stderr. The progress bar is suppressed when stderr is redirected, while the ETA requires `--no-progress` or `--json` to suppress it.

## Every command-specific flag

| Command | Flag | Default and behavior |
| --- | --- | --- |
| `info` | `--allow-external-hyperlinks[=true|false]` | Same EPUB-only one-command policy override described above |
| `deps install` | `--manifest <path>` | Explicit local reviewed manifest for a File2X-managed FFmpeg or ImageMagick install. It is marked `user_reviewed`, not repository-approved. Calibre rejects it. |
| `test` | `--keep-going` | Continue independent later stages after a failure so the report captures more results |
| `test` | `--coverage-min <0..100>` | Deterministic statement coverage floor; default `65`. The flag is forwarded only when explicitly set. |
| `test` | `--require-live` | Fail when a live engine is unavailable. Intended for `live` or `all`; `all` is already strict in the underlying suite. |
| `update` | `--check` | Check for a newer stable release without changing files |

No other public CLI flags are registered in the current source.

## Persistent EPUB policy and security modes

Use `file2x settings` as the primary interface for every persistent preference. The loopback-only page exposes HTTP, HTTPS, and address-only mailto independently for Office (DOCX/XLSX/PPTX), EPUB and SVG. Save persists all nine choices for subsequent commands. The server uses a private capability URL, exact Host/Origin, CSRF, bounded strict JSON, and revision conflict checks; it expires after 15 idle minutes. `--no-open` prints the URL without opening a browser.

```text
file2x config show
file2x settings
file2x config set office.allow-https-hyperlinks true
file2x pdf report.docx --office-allow-https-hyperlinks=false
file2x config set epub.allow-external-hyperlinks true
file2x config set epub.allow-external-hyperlinks false
```

- Missing settings default to `false`.
- `config show` and `info` return `effective_policy`; the page and config report the exact settings path.
- Scheme keys are `<office|epub|svg>.allow-<http|https|mailto>-hyperlinks`, with matching flags replacing the dot with a hyphen. Flags accept explicit false and override saved values.
- The legacy `epub.allow-external-hyperlinks` setting and `--allow-external-hyperlinks` flag set all EPUB schemes only. Scheme flags override the aggregate flag regardless of argument order. Schema-1 EPUB preferences migrate in memory; next explicit save writes schema 2. Reads do not rewrite settings.
- Office allows only canonical hyperlink relationships; SVG only validated SVG anchors. External resources and active content cannot be enabled. Legacy DOC/XLS/PPT remain strict. PDF annotations are engine-controlled with no scheme filter; raster/PSD/audio/video expose no document-link permission. Raster output drops clickability. Preflight is bounded and is not OS containment.
- The passive-link exception allows strict absolute HTTP(S) anchor links, address-only `mailto:` anchors, and allowlisted HTTP(S) EPUB 3 accessibility metadata links. File2X never fetches them.
- Remote images, stylesheets, fonts, scripts, frames, objects, embeds, SVG resources, CSS references, forms, base URLs, refresh directives, other schemes, protocol-relative URLs, malformed URLs, credentials, and active content remain rejected.
- `--high-assurance` takes precedence as a fail-closed containment requirement. Allowing passive links does not make high-assurance mode succeed.
- Malformed, oversized, linked, reparse-point, unknown-schema, or trailing-data settings fail closed. Saves use a restricted temporary file and atomic rename.

## Dependency features

File2X prefers compatible system engines for ImageMagick, FFmpeg, MuPDF, and LibreOffice. System engines are usable but report provenance as `unknown` unless File2X has managed evidence.

### Status and audit

- `deps status` shows the resolved root, platform, managed receipts, audit results, discovered runtimes, Calibre trust evidence, guidance, and available route count.
- `deps audit` with no engine audits FFmpeg, ImageMagick, and Calibre. A named audit accepts only one of those three.
- Audit states are `verified`, `warning`, `blocked`, and `unknown`. Verified means only the displayed integrity and review checks passed.
- A blocked managed receipt is omitted from engine discovery and cannot authorize conversion.

### Installation

- With no engine name, `deps install` detects and skips available engines, then installs every missing standard engine: ImageMagick, FFmpeg, MuPDF, and LibreOffice. Calibre is excluded.
- A named install limits the operation to `ffmpeg`, `imagemagick`, `mupdf`, `libreoffice`, or `calibre`.
- Standard installation delegates to user-level Scoop on Windows, Homebrew on macOS, or supported Linux package managers: `apt-get`, `dnf`, `pacman`, `apk`, or `zypper`. This may use network access, alter packages, and prompt interactively.
- `--manifest` selects File2X-managed installation for FFmpeg or ImageMagick using a local manifest the user has explicitly reviewed. It is not a repository trust assertion. The flag alone does not limit installation scope: an unnamed install may also install missing standard engines through the package manager. Use `deps install ffmpeg --manifest <path>` or the named ImageMagick equivalent when authorization covers only that engine.
- Calibre is opt-in and accepts only a supported repository-pinned artifact. A local manifest, PATH executable, system package, prerelease, version below 9.10.0, revoked receipt, or modified payload cannot authorize EPUB conversion.
- After installation File2X invalidates relevant capability caches, rediscovers the requested engines, and fails if any still cannot be detected.

### Removal

- `deps remove` accepts only `ffmpeg`, `imagemagick`, or `calibre` and removes only the selected File2X-managed directory.
- It does not uninstall system or package-manager engines and does not accept MuPDF or LibreOffice.
- Removal is destructive. Inspect the exact managed target and ensure the user's explicit authorization covers it; ask only when that authorization is missing or the target differs.

## Storage and cache

The default File2X root is the `file2x` directory below the operating system user configuration directory. It contains managed engines and receipts, persistent settings, and the capability cache.

`FILE2X_HOME` is the only public File2X-specific environment override. It may be absolute or relative and redirects the whole File2X root, which is useful for isolated automation. Treat the selected root as trusted local configuration and do not change it implicitly.

Capability probes are cached for 24 hours and invalidated when executable identity changes. The cache is a performance hint, not integrity evidence, and does not replace managed receipt or checksum audits.

## Self-update features

`file2x update --check` is the read-only path. `file2x update` installs the latest stable public release over the currently running executable only.

- The updater contacts the public GitHub releases API, ignores drafts and prereleases, and does not read GitHub tokens.
- It supports Windows amd64, macOS amd64 and arm64, and Linux amd64 and arm64 release archives.
- It validates the exact platform archive and same-release `SHA256SUMS`, credential-free HTTPS URLs, redirect hosts, size bounds, checksum, archive layout, safe paths and file types, and the candidate's `version --json` result.
- It refuses development, prerelease, dirty, missing-version, unsupported-platform, private-release, and unwritable-installation cases before replacement.
- It replaces only the resolved running File2X executable. It never updates engines, uses a package manager, writes to another `PATH` entry, requests administrator access, or installs to `GOBIN`.
- macOS and Linux use validated same-directory transactional replacement and rollback.
- Windows stages a validated hidden helper because a running executable is locked. Status `staged` means replacement is scheduled after the original process exits. The helper can still fail; verify the resolved executable and its reported version afterward before claiming installation completed.
- If recovery state cannot be proven, File2X retains helper or backup files and reports uncertainty. Do not delete those artifacts.
- Matching SHA-256 verifies consistency with the checksum in the same GitHub release. It is not independent publisher signing. Manual Sigstore verification is a separate release-authentication step.

## Version feature

`file2x version` prints the public product version in the compact form `file2x version 1.0`. `version --json` returns the same public value in the normal envelope. Neither interface exposes the release tag, commit, dirty state, pseudo-version, nor build date.

## Source test suites and flags

Run `file2x test` only from inside the repository. It searches upward for `go.mod` and `tools/testsuite/main.go`, defaults to `full`, streams human-readable output, and writes `.verification/test-report.json`. `--json` is rejected. The CLI `--timeout` does not impose a deadline on this runner.

| Suite | Coverage |
| --- | --- |
| `quick` | Fast deterministic Go tests with external engines disabled |
| `full` | Formatting, whitespace, module checksum and tidiness, vet, deterministic tests, coverage floor, and production build |
| `race` | Deterministic tests with the Go race detector; requires a working C compiler |
| `release` | Reachable vulnerability scan, release and license contract checks, and all supported release cross-builds |
| `live` | Real temporary-fixture conversions with available engines; missing engines may skip unless `--require-live` is set |
| `all` | Full, race, release, and strict live coverage |

The runner does not call Codex or another AI service. It never installs an engine. Release checks may download the pinned `govulncheck` Go module when it is not cached. Live checks create temporary fixtures. Do not equate repository-suite success with validation of a user's specific conversion.

## JSON automation

These operations support `--json`: conversion, `formats`, `info`, `config show`, `config set`, `doctor`, `deps status`, `deps audit`, `deps install`, `deps remove`, `update`, and `version`.

`settings --no-open --json` emits a startup envelope with the private session URL, settings path, and idle timeout and then continues serving until shutdown.

Success:

```json
{"ok":true,"command":"version","data":{"version":"1.0"}}
```

Conversion success uses an input-ordered `data` array even for one input. An abridged example:

```json
{"ok":true,"command":"convert","data":[{"input":"source.png","output":"result.webp","source":"png","target":"webp","engine":"imagemagick","method":"transcode","bytes":1234}]}
```

Conversion items also include `requested_mode`, `speed`, and `timings`, with optional selection, preservation, and limitation fields. Verify the reported output paths rather than deriving success from the envelope alone.

Failure:

```json
{"ok":false,"command":"convert","error":{"kind":"invalid_input","message":"...","exit_code":2}}
```

- stdout contains the single envelope; runtime diagnostics use stderr.
- Conversion uses envelope command `convert` as an internal operation label. It is not a user-facing subcommand.
- Help is always human-readable and bypasses JSON failure wrapping.
- `test` is human-readable and writes its machine result to `.verification/test-report.json`.
- Treat a nonzero exit, malformed JSON, missing envelope fields, or `ok: false` as failure.
- `info` can succeed with `ok: true` while reporting an input security rejection in `data.detection.security_risks` and `data.detection.rejection`, with no available `targets`. Inspection success does not mean the file is safe or convertible.
- A failed batch omits the partial conversion list even when some outputs were already published. Inspect planned destinations and report only independently verified partial completion.

## Typed exit codes

| Code | Error kind |
| --- | --- |
| `0` | Success |
| `1` | Unexpected internal failure |
| `2` | `invalid_input` |
| `3` | `missing_capability` |
| `4` | `unsupported_conversion` |
| `5` | `engine_failure` |
| `6` | `timeout` or cancellation |
| `7` | `output_validation_failure` |
| `8` | `dependency_failure` |
| `9` | `output_conflict` |
| `10` | `unsupported_epub` |
| `11` | `unsafe_epub` |
| `12` | `epub_drm` |
| `13` | `calibre_missing` |
| `14` | `calibre_old` |
| `15` | `calibre_untrusted` |
| `16` | `limit_exceeded` |
| `17` | `converter_failure` |
| `18` | `invalid_pdf` |
| `19` | `containment_unavailable` |

## Output and security invariants

- File paths are direct process arguments. File2X never constructs an engine shell command.
- Every conversion uses a restricted temporary directory near the destination, validates a non-empty signature-matching result, then publishes it.
- Existing outputs require `--overwrite`; linked, reparse-point, non-regular, or source-identical destinations are rejected.
- Macro-bearing Office inputs, OOXML external resources, SVG entities and external resources, unsafe EPUB content, and detected active generated PDF content fail closed before publication. Office and SVG passive links require per-scheme permission.
- LibreOffice uses an isolated temporary profile. Calibre uses a verified managed executable and isolated replacement environment. These controls are not an OS sandbox.
- `--timeout` and cancellation stop engine process trees.
- A file appearing on disk after failure is not proof of a valid published result.
