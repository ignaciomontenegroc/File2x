# File2X CLI reference

Use `file2x --help` and `file2x formats --json` for the executable you will run. This checkout uses the built-in `file2x` engine. The catalog describes directed format pairs. Only `info` and conversion inspect the actual file.

## Quick links

- [Formats and limits](#format-vocabulary-and-declared-routes), [SVG sizing](#svg-sizing) and [GIF frames](#gif-frames)
- [Conversion flags](#conversion-flags), [selection and modes](#selection-and-modes) and [hyperlink permissions](#hyperlink-permissions)
- [Diagnostics](#diagnostics), [updates](#self-update), [source tests](#source-test-suites-and-flags), [JSON](#json-automation) and [exit codes](#typed-exit-codes)

## Commands

| Command | Result or effect |
| --- | --- |
| `file2x <format> <input> [input...]` | Convert each input to a separate file. There is no `convert` subcommand or `--to` flag. |
| `file2x formats` | List directed conversion paths, selection policies and limitations for this build. |
| `file2x info <input>` | Inspect one file, including metadata, possible targets, unavailable routes and security findings. |
| `file2x doctor`, `file2x deps status` | Inspect built-in conversion support and platform details. |
| `file2x config show` | Read saved settings, effective policy and the settings path. |
| `file2x settings [--no-open]` | Start the private local settings page. Save writes persistent changes. |
| `file2x config set <setting> <value>` | Save `true` or `false` for a hyperlink permission immediately. |
| `file2x update --check` | Query public GitHub releases without replacing files. |
| `file2x update` | Install a newer stable release over the running executable when available. |
| `file2x version` | Show the compact product version. |
| `file2x test [suite]` | Run source checks and write a report and build or test artifacts. |

`file2x help [command]` and `-h, --help` print text. Bare `config` and `deps` show help. Shell completion is disabled.

## Format vocabulary and declared routes

The nine raster formats are `png`, `jpg`, `gif`, `bmp`, `tiff`, `ico`, `webp`, `heic` and `avif`. Routes are directional. There is no same-format conversion, including resizing a PNG to another PNG or repacking an ICO as ICO.

| Input | Output | Practical limits |
| --- | --- | --- |
| Any of the nine raster formats | Any of the other eight, or `pdf` | Multi-item handling depends on the route. Check [selection](#selection-and-modes) before exporting an animation, multipage TIFF or icon. |
| `psd` | All nine raster formats or `pdf` | Uses the saved 8-bit or 16-bit RGB or grayscale composite. Layers cannot be selected or edited. |
| `svg` | All nine raster formats or `pdf` | Rasterizes supported static shapes, paths, transforms, fills, strokes and local linear or radial gradients such as `fill="url(#sky)"`. Gradient references must stay local and use the default `pad` spread. PDF output embeds a raster image. Text, filters, masks, clipping and embedded images can prevent rendering. |
| `pdf` | All nine raster formats | One page per conversion, including for GIF, TIFF and ICO. Supports classic cross-reference tables, simple text, paths and images. Other pages can prevent a file from passing inspection. Complex fonts, annotations, encryption and unsupported operators may block rendering. Glyphs can differ. |
| `docx`, `xlsx`, `pptx`, `epub` | `pdf` | Searchable document layout. Check pagination, typography and graphics. Spreadsheet formulas use cached results. Legacy DOC, XLS and PPT lack routes. |
| `wav`, `aiff`, `flac` | The other two, or `mp3` | Integer PCM only. MP3 encoding is lossy, requires mono or stereo and may resample. |
| `mp3` | `wav`, `aiff`, `flac` | Supported MPEG-1 Layer III streams at 32, 44.1 or 48 kHz. |
| `aac` (ADTS), `m4a` | The other container | Copy compatible AAC-LC packets. Container-specific metadata can be lost. |
| `mp4`, `mov` | Each other, or `m4a` | Copy compatible video and audio. Check `limitations` for omissions such as QuickTime timed metadata on MOV to MP4. M4A extraction requires exactly one AAC-LC track. |
| `mkv`, `webm` | The other container | Copy compatible VP8, VP9 or AV1 video and Opus or Vorbis audio. |
| `gif`, `avi`, `mov`, `mp4` | Any of the other three | Frame conversion for GIF, Motion JPEG and a limited H.264 intra PCM profile. Only compatible mono or stereo PCM16 audio can be preserved. GIF rejects audio. MP4 frame output can be very large. |

Target names ignore case and a leading dot. `jpeg` and `jpe` normalize to `jpg`, `tif` to `tiff`, `aif` and `aifc` to `aiff`, and `mpeg` and `mpe` to `mpg`. Recognition alone does not give a format a route. For example, `mpg` has none.

### Image behavior

- JPEG, PNG and still WebP inputs automatically apply valid EXIF orientation before resizing. `info` reports oriented dimensions and, for values 2 through 8, `data.metadata.exif_orientation`. Missing, malformed or out-of-scan metadata can leave the orientation unchanged. Check the pixels if orientation matters. TIFF handles orientation per page. Do not assume other metadata survives or ICC profiles are applied.
- WebP reads still VP8 and VP8L. The lossless writer allows at most 16 million pixels and 16,384 pixels per edge. Animated WebP is unsupported.
- HEIC reads full-range 8-bit 4:2:0 intra PCM and selected transform-coded stills and grids. It exports the primary SDR image without ICC profiles or HDR gain maps and writes opaque HEVC intra PCM. Check each phone photo with `info`. AVIF requires single-tile lossless 8-bit identity RGB with 4 × 4 DC prediction. Typical lossy AVIFs fall outside this profile.
- ICO entries fit within 256 × 256. Use `--icon-sizes` for square variants. The top-level dimensions in `metadata` describe the first entry. Check `icon_sizes` for the complete set.
- For rendered PDF graphics, reduce `--density` if the page exceeds the 32-million-pixel rendering limit. Width and height bounds resize the rendered image afterward. For direct extraction of a full-page image at its original resolution, use the original DPI.

### SVG sizing

`info` checks the natural size at 96 DPI. Conversion uses 144 DPI by default (1.5 times the natural dimensions), or `--density 96` for natural size. A positive `--width` or `--height` takes precedence. With both, File2X fits the aspect ratio inside the box. The raster must fit within 8,192 pixels per side and 16,777,216 pixels total.

For example, a 12,000 × 6,000 SVG fails natural-size inspection with `invalid_input` and `SVG raster exceeds`. A 1,200 × 400 box produces an 800 × 400 PNG. When this specific size error occurs, try the bounded conversion if it meets the request. Conversion runs its own preflight. Stop for security findings or unsupported SVG content.

```text
file2x info "wide.svg" --json
file2x png "wide.svg" --width 1200 --height 400 -o "wide.png" --json
file2x info "wide.png" --json
```

For a square icon set, use `--icon-sizes` alone. File2X fits the SVG into a working raster four times the largest requested edge before producing the entries. The same limits apply to that raster.

### GIF frames

For still exports, `--select N` returns the composed canvas at frame N, including earlier pixels that are still visible. An opaque partial first frame uses the global background color outside its bounds. When a frame requests restoration to background, File2X clears just that frame's rectangle. It uses transparency if the relevant frame palette has a transparent entry or the global background is missing or invalid. Otherwise it restores the global color.

Check an untouched pixel and a previously painted region on a later frame. `--background transparent` cannot erase an opaque GIF background. GIF output has at most 256 colors and binary transparency per frame.

Raster routes can preserve items but discard animation timing. For a timed clip, use a GIF-to-video route without `--select`. The animation plays once, with a 100 ms fallback for unspecified delays. Video-to-GIF rejects audio and rounds cumulative timing to centiseconds.

## Conversion flags

Global flags can also appear on subcommands. Conversion flags belong on `file2x <format> ...`. Only the [hyperlink overrides](#hyperlink-permissions) are shared with `info`.

| Flag | Default | Behavior |
| --- | --- | --- |
| `--json` | off | Global. Write a result envelope to stdout. Suppresses conversion progress. Help stays text and `test` rejects this flag. |
| `--timeout <duration>` | `5m` | Global. Positive Go duration such as `30s` or `2h`. One cooperative deadline covers the entire conversion batch. Also used by `info`, `formats`, `doctor`, `deps status` and `update`. It does not bound `config`, `version`, `test` or the settings server. |
| `-h, --help` | off | Show help for the root or a command. |
| `-o, --output <path>` | generated | Exact destination for one input. Mutually exclusive with `--output-dir`. Match the extension to the requested format. |
| `--output-dir <directory>` | beside each input | Generate names from each source stem and the canonical target extension. Missing output directories are created as needed. |
| `--overwrite` | off | Replace an existing regular output after validation. Source-identical destinations, directories, symbolic links and reparse points are rejected. |
| `--mode <mode>` | `auto` | Accepts `auto`, `copy` or `transcode`. See [mode and selection](#selection-and-modes). |
| `--jobs <n>` | `0` | 0 to 64. Automatic scheduling uses one worker if a video input is present, otherwise up to four within CPU and input limits. Explicit values are capped at the input count. |
| `--select <n>` | `0` | Zero omits selection. A positive 1-based index chooses one item where supported. |
| `--width <px>`, `--height <px>` | `0` each | 0 to 1,000,000 per axis. One positive dimension preserves aspect ratio. Two fit a box. Can enlarge as well as shrink. For image conversions, PDF pages and supported frame conversions only. |
| `--icon-sizes <list>` | omitted | ICO output only. Give 1 to 16 distinct comma-separated integer sizes from 1 through 256, in the desired order. Requires one source item per output. Omit both `--width` and `--height`, even if zero. |
| `--density <dpi>` | `144` | 36 to 1,200. Sets PDF and SVG rasterization density and the physical page size of image PDFs. Explicit pixel bounds take precedence for SVG. |
| `--background <color>` | format default | Images, including SVG and PSD, image-to-PDF and PDF rasterization. Use `transparent`, a supported name or quoted hex like `"#123456"`. JPEG and HEIC require opaque colors and default to white. GIF requires fully transparent or opaque. |
| `--speed <profile>` | `balanced` | `fast`, `balanced` or `quality` sets JPEG quality (88, 94 or 98) and PNG compression. |
| `--webp-quality <n>` | omitted | WebP output only. Omit for lossless VP8L. Values 1 to 100 select lossy VP8 with lossless alpha, including at 100. |
| `--no-progress` | off | Suppress the ETA and interactive bar on stderr. Redirection alone suppresses only the bar. |
| `--high-assurance` | off | Require OS-level containment for EPUB conversion. Currently fails closed because that isolation is unavailable. |

### Selection and modes

Match the target in `info --json` under `data.routes`. Each route has a `selection` policy. Flags apply to every input in one invocation.

| Policy | How to choose |
| --- | --- |
| `required_if_multiple` | If `data.metadata.items` exceeds one, pass `--select N`. Every multipage PDF needs a selection, even when writing TIFF, ICO or GIF. To export several PDF pages, run once per page with distinct output paths. |
| `preserve_all` | Raster input to GIF, TIFF, ICO or PDF keeps all supported items unless you select one. When using `--icon-sizes` on a multi-item input, choose one item explicitly. |
| `flatten_composite` | PSD uses the saved composite. Omit `--select`. |
| `none` | Omit `--select`. This includes SVG, Office, EPUB, audio and video routes, including GIF-to-video. |

`--mode auto` prefers compatible packet copy. `--mode copy` requires it. Verify the returned `method` and compare audio and video streams. Packet copy can discard container metadata. For MP4 to MOV or MOV to MP4, requesting a size or `--mode transcode` requires frame decoding. A file that can be copied may still lack a supported decoder. Ordinary compressed H.264 and HEVC cannot be resized or converted to GIF. MKV/WebM, ADTS/M4A and M4A extraction are copy-only. Copy rejects resizing. AVI and MOV frame outputs use Motion JPEG. MP4 frame output uses H.264 intra PCM.

### Artwork and backgrounds

For an SVG with embedded Content Credentials, `info` can report `c2pa_manifest` in `data.detection.features`. Conversion leaves the original file intact and omits the manifest from the output. File2X does not verify the credentials. Keep the source when provenance matters.

SVG-to-PNG keeps unpainted areas transparent by default. A background goes behind existing artwork, so it cannot remove a painted white rectangle. Rendered PDF graphics normally use white paper. An explicit background changes the unpainted canvas. Direct image extraction can retain existing alpha.

With `--icon-sizes` File2X fits the source proportionally, centers it on each square and pads unused space with transparency or the chosen background. Each input produces its own ICO. Check `data.metadata.icon_sizes` on the output for ordered `[width,height]` pairs.

### Examples

Use existing inputs and distinct destinations. The two PDF commands assume a supported document with at least three pages.

```text
file2x info "brand mark.svg" --json
file2x png "brand mark.svg" --width 1200 --background "#123456" -o mark-dark.png --json
file2x ico "brand mark.svg" --icon-sizes 16,32,48,256 -o app.ico --json
file2x info app.ico --json
file2x tiff report.pdf --select 3 --density 200 -o page-3.tiff --json
file2x ico report.pdf --select 2 --icon-sizes 32,128 --background white -o page-2.ico --json
file2x png animation.gif --select 4 -o frame-4.png --json
file2x mov animation.gif --width 640 -o animation.mov --json
file2x webp photo.jpg poster.psd --webp-quality 85 --output-dir previews --json
file2x flac recording.wav --json
file2x mp4 clip.mov --mode copy -o remuxed.mp4 --json
file2x m4a clip.mp4 --mode copy --json
```

The last two examples require compatible tracks. Inspect `data.metadata.streams` and `data.unavailable_routes` before choosing a media route.

## Command-specific flags

| Command | Flag | Effect |
| --- | --- | --- |
| Conversion and `info` | `--<family>-allow-<scheme>-hyperlinks[=bool]` | Override one saved permission for this invocation. See the exact names below. |
| Conversion and `info` | `--allow-external-hyperlinks[=bool]` | Legacy aggregate for EPUB inspection and EPUB-to-PDF conversion. |
| `settings` | `--no-open` | Print the private URL without launching a browser. |
| `update` | `--check` | Check for an update without installing it. |
| `test` | `--keep-going` | Continue independent stages after a failure. |
| `test` | `--coverage-min <n>` | Set the deterministic statement coverage floor from 0 to 100, default 65. |
| `test` | `--require-live` | Fail if a live reference engine is unavailable. Implicit for `all`. |

## Hyperlink permissions

Use `file2x config show --json` for `data.path`, `data.settings` and `data.effective_policy`. All nine permissions start disabled. `file2x settings` serves a private loopback page until Ctrl+C or 15 minutes of inactivity. Keep it running while editing and keep the URL private. Saving persists the choices. If another edit wins a revision conflict, reload and review before saving again.

| Family | One-command flags for conversion or `info` |
| --- | --- |
| Office (DOCX, XLSX, PPTX) | `--office-allow-http-hyperlinks`, `--office-allow-https-hyperlinks`, `--office-allow-mailto-hyperlinks` |
| EPUB | `--epub-allow-http-hyperlinks`, `--epub-allow-https-hyperlinks`, `--epub-allow-mailto-hyperlinks` |
| SVG | `--svg-allow-http-hyperlinks`, `--svg-allow-https-hyperlinks`, `--svg-allow-mailto-hyperlinks` |

A bare flag enables its scheme. Append `=false` to deny a saved permission. Repeat any intended exception on the actual conversion. An override on `info` expires when inspection ends.

```text
file2x info report.docx --office-allow-https-hyperlinks --json
file2x pdf report.docx --office-allow-https-hyperlinks --json
file2x info book.epub --allow-external-hyperlinks=false --epub-allow-https-hyperlinks --json
```

For a persistent key, remove `--` and replace the first hyphen with a dot. For example, `file2x config set office.allow-https-hyperlinks true --json` saves the Office HTTPS permission. Verify with `config show --json`. The legacy `epub.allow-external-hyperlinks` setting changes all three EPUB schemes together. Scheme flags override the aggregate flag regardless of argument order, and both override saved settings.

Permissions cover validated passive links only, including canonical Office relationships, SVG anchors, EPUB anchors and allowed HTTP(S) EPUB accessibility metadata. Mailto is address-only. File2X never fetches these links. Permitted links retain visible content only. Remote resources, scripts, macros, active content and unsafe references stay blocked. Link permissions cannot satisfy `--high-assurance`.

## Diagnostics

`file2x doctor --json` reports `data.healthy`, `routes`, `engines`, `security` and `capability_gaps`. Health means at least one path is available. `file2x deps status --json` reports `data.platform`, `engines` and `paths`. The CLI has no dependency install, remove or audit command. External tools cannot add missing routes.

## Storage and cache

`FILE2X_HOME` overrides the default `file2x` directory under the OS user configuration directory. File2X reads `settings.json` there. Schema 1 EPUB preferences migrate in memory and the next save writes schema 2. Conversion ignores old engine caches.

If loading settings fails, check the reported path, permissions and schema. Preserve the existing file before any repair. An explicit legacy EPUB override can start from denied defaults when settings cannot be read. Saving the legacy aggregate in that state can reset unrelated permissions.

## Self-update

Run `file2x update --check --json` for a read-only network check. Read `data.status` (`up_to_date`, `update_available` or `development_build`), `current_version`, `latest_version` and `platform`. A successful check does not test installation permissions. Dirty, development, prerelease or unversioned builds, including any build from a source checkout (`current_version` `dev`), report `development_build`: they cannot be compared with releases, `latest_version` is the newest stable release or empty when none exists, and `file2x update` refuses to replace them. Update a source build by rebuilding it from an up-to-date checkout. Unsupported platforms fail even the check.

`file2x update --json` targets only the resolved running executable. It uses public stable GitHub releases for Windows amd64 and for Linux or macOS amd64/arm64. It checks the platform archive, download and redirect locations, size, same-release `SHA256SUMS`, safe extraction and candidate public version. A checksum from the same release provides no independent publisher authentication.

- `installed` indicates replacement on Linux or macOS. Verify the executable at `data.executable`.
- On Windows, `staged` means a helper will attempt replacement after the original process exits. Wait for it, then run the exact executable's `version --json` and `update --check --json` before claiming completion.
- On failure, retain reported helper and backup paths. If the updater cannot prove the installation state, inspect the resolved executable before retrying.

## Version

`file2x version` prints a compact value such as `file2x version 1.0`. `file2x version --json` reports `data.version`. This public value omits the full release tag, commit, dirty state and build date. Use help and route inspection to confirm individual features.

## Source test suites and flags

From inside the source checkout, `file2x test` locates `go.mod` and `tools/testsuite/main.go` and runs the suite with Go. It defaults to `full`, streams text and writes `.verification/test-report.json`. `--json` fails before running tests. The CLI `--timeout` does not bound the suite. Check the report belongs to the current run.

| Suite | Coverage |
| --- | --- |
| `quick` | Deterministic Go tests with live comparisons disabled |
| `full` | Formatting, whitespace, modules, vet, deterministic tests, coverage and production build |
| `race` | Deterministic tests with the race detector and a working C compiler |
| `release` | Vulnerability scan, release and license checks and platform builds |
| `live` | Source-only reference comparisons. Missing external engines may skip unless `--require-live` is set. |
| `all` | Full, race, release and strict live checks |

For example, `file2x test quick` runs the shortest suite. Release checks may download the pinned Go scanner. The runner does not install conversion engines.

## JSON automation

Capture stdout separately from stderr. For a completed result command, require a zero exit code, valid JSON, `ok: true` and the expected `data` shape. Errors can come with stderr diagnostics. Help is text. `settings --no-open --json` emits a startup envelope with `data.url`, `path`, `idle_timeout_seconds` and `shutdown`, then keeps serving. Startup does not confirm a save.

1. `formats` returns `data.paths` and `data.engines`. A catalog path describes a format pair.
2. For `info`, check `data.detection.security_risks` first. A blocked file can return exit 0 and `ok: true` with `data.targets: []`. The `rejection` field is optional, and `metadata`, `routes` and `unavailable_routes` can be absent. Stop on a rejection.
3. Match the canonical target against `data.routes[].to` and read that route's `selection` and `limitations`. Unavailable entries use `data.unavailable_routes[].target` and `reason`. Inspection evaluates automatic mode without resizing. Check [SVG sizing](#svg-sizing) for natural-size failures. Specific options or full decoding can still fail after successful inspection.
4. Conversion success has `command: "convert"` and an input-ordered `data` array, even for one input. Each item reports absolute `input` and `output` paths, `source`, `target`, `engine`, `requested_mode`, `method`, `speed`, `bytes` and `timings`. Optional fields include `selection`, `preserved_all` and `limitations`. Inspect the output itself for dimensions, item counts and icon sizes.

The first example abbreviates a successful conversion. The second shows a flag error from a separate invocation.

```json
{"ok":true,"command":"convert","data":[{"input":"/work/source.png","output":"/work/result.webp","source":"png","target":"webp","engine":"file2x","requested_mode":"auto","method":"transcode","bytes":1234}]}
```

```json
{"ok":false,"command":"convert","error":{"kind":"invalid_input","message":"invalid_input: --webp-quality requires WebP output and a value from 1 to 100","exit_code":2}}
```

## Typed exit codes

Use `error.kind`, `error.message` and `error.exit_code` together. A kind can describe several causes.

| Exit | Kind | Next step |
| --- | --- | --- |
| 0 | Success | Verify the operation-specific result above. |
| 1 | `internal` | Check diagnostics or the source test report. On Windows, `apply owner-only directory ACL` indicates that File2X could not secure its staging directory. Use an authorized location and execution context that support private staging. |
| 2 | `invalid_input` | Check syntax, access, signature, security findings and selection bounds. For `SVG raster exceeds`, see [SVG sizing](#svg-sizing). |
| 3 | `missing_capability` | Check this build and platform with `doctor` and `deps status`. |
| 4 | `unsupported_conversion` | Compare `formats` with `info`. Check the requested mode, resize and stream profile. |
| 5 | `engine_failure` | Inspect the converter diagnostic and input profile. |
| 6 | `timeout` | Check published outputs. Retry unresolved items with a smaller batch or longer deadline if justified. |
| 7 | `output_validation_failure` | Check the destination and any reported backup. Validate the actual file before using it. |
| 8 | `dependency_failure` | Read the reported settings-root or update error. |
| 9 | `output_conflict` | Choose a distinct name or directory. Replace only an intended, verified regular output. |
| 10, 11, 12 | `unsupported_epub`, `unsafe_epub`, `epub_drm` respectively | Identify the unsupported feature, blocked content or DRM. Use an authorized supported source. |
| 13, 14, 15 | `calibre_missing`, `calibre_old`, `calibre_untrusted` respectively | Legacy codes. The built-in CLI does not use Calibre. Check which executable ran. |
| 16 | `limit_exceeded` | Check byte, pixel, page or frame limits. Reduce requested dimensions or density when the output is too large. |
| 17 | `converter_failure` | Inspect the detailed decode, render or encode failure. A successful probe may only have read headers. |
| 18 | `invalid_pdf` | Check the PDF structure and supported page features. |
| 19 | `containment_unavailable` | Report the missing OS isolation. Keep the requested assurance level. |

## Output and security invariants

File2X plans the batch before execution. Duplicate resolved output paths fail, including case-only differences on Windows. Keep every destination distinct from every source in the batch. Separate directories or individual `-o` commands avoid collisions between identical basenames.

Each output is staged in a private directory near its destination, checked for a nonempty regular file, matching signature and successful target probe, then published. Cancellation is cooperative. Publication is per file. The first execution error cancels pending work and returns an error envelope without partial results.

After a failure, inspect every planned destination, including any pre-existing files. Check paths, sizes, detected formats and relevant content before counting successes. Preserve backups and verified outputs. Retry only unresolved inputs, using new destinations where necessary. Avoid a blanket `--overwrite` retry.
