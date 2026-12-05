# Supported-format policy

File2X has a bounded vocabulary, but vocabulary does not imply runtime support. The catalog contains explicit directed routes, not every pair an engine happens to read and write.

| Family | Input or output vocabulary | Primary engine |
| --- | --- | --- |
| Raster image | HEIC, HEIF, JPG/JPEG, PNG, WebP, AVIF, GIF, TIFF/TIF, BMP, ICO, PSD input | ImageMagick |
| Vector image | SVG input; SVG output only from one selected PDF page | ImageMagick, MuPDF |
| PDF | PDF input; PDF output from Office, EPUB, SVG, PSD, and supported raster inputs | MuPDF plus source engine |
| Document | DOCX, DOC, and EPUB input | LibreOffice, Calibre |
| Spreadsheet | XLSX, XLS input | LibreOffice |
| Presentation | PPTX, PPT input | LibreOffice |
| Audio | MP3, WAV, FLAC, AAC, OGG, M4A, AIFF/AIF, Opus | FFmpeg |
| Video | MP4, MOV, MKV, WebM, AVI, MPG/MPEG | FFmpeg |

PSD is input-only and always becomes a flattened composite. File2X never advertises raster-to-SVG, raster-to-PSD, PDF-to-editable-Office, or other reconstruction routes. `jpeg`, `tif`, `aif`, and `mpeg` are accepted aliases and normalize to their canonical format names.

## Supported platforms

| Target | Build verification | Engine and dependency policy |
| --- | --- | --- |
| Windows amd64 | Native CI tests, CGO-free build, local race-enabled tests, and local live engine cycles | Prefer compatible system engines; install missing engines through Scoop or use a reviewed FFmpeg or ImageMagick manifest |
| macOS amd64 | Hosted macOS CI with race-enabled tests plus a CGO-free cross-build | Prefer compatible system engines; install missing engines through Homebrew or use a reviewed FFmpeg or ImageMagick manifest |
| macOS arm64 | Hosted macOS CI with race-enabled tests plus a CGO-free cross-build | Same policy as macOS amd64 |
| Linux amd64 | Hosted Ubuntu CI with race-enabled tests plus a CGO-free cross-build | Prefer compatible system engines; install missing engines through apt-get, dnf, pacman, apk, or zypper |
| Linux arm64 | Hosted Ubuntu CI plus a CGO-free cross-build | Same policy as Linux amd64 |

The macOS and Linux targets are build-verified from this Windows workspace. The CI workflow runs the repository on hosted Windows, macOS, and Ubuntu runners and cross-builds every target in the table. It runs on every pull request, every push to `main`, and as the gate for every release; contributors also run the same checks locally with `scripts/check.sh` before pushing. A hosted runner does not imply native testing of both architectures listed for an operating system. Non-Windows engines are not claimed as locally live-tested here.

`file2x formats` is the authoritative matrix for the current machine. A path appears only when every step and validator in the declared route is available. Each result names the required engines, source and target families, selection policy, and known limitations. PDF-to-JPG and PDF-to-WebP are the only built-in two-step raster routes: MuPDF renders PNG, then ImageMagick performs the requested encoding.

EPUB has exactly one route: EPUB to PDF through a verified File2X-managed Calibre `ebook-convert`, followed by MuPDF validation. Calibre must be a parseable stable release at least 9.18.0, and the repository currently recommends 9.18.0. System and PATH Calibre installations are reported as unknown or untrusted and never make this route available. File2X rejects non-ASCII EPUB package paths because it has no Unicode-normalization dependency and therefore cannot prove collision safety for them. External URLs are denied by default. `file2x config set epub.allow-external-hyperlinks true` persists the passive-link exception, and `--allow-external-hyperlinks=true|false` overrides the saved value for one command. The exception covers HTTP(S) HTML/XHTML anchors, strictly validated address-only `mailto:` anchors, and direct EPUB 3 OPF metadata links for `dcterms:conformsTo` or `a11y:certifierReport` over HTTP(S). Neither form performs a fetch or permits any remote rendering resource or active context.

Container support does not guarantee that every source stream can be decoded or every combination can be encoded. A listed path means the runtime exposes the required general capabilities; the engine can still reject a particular corrupt file, unsupported stream codec, pixel format, channel layout, or hardware-dependent configuration. Those failures are reported as engine failures rather than simulated support.

FFmpeg encoders marked experimental do not count toward write support. File2X writes `.ogg` with Vorbis and `.opus` with Opus. If your FFmpeg build has `libopus` but lacks a non-experimental Vorbis encoder, choose `file2x opus recording.aac`, or put a build with `libvorbis` first on `PATH` for `.ogg` output. WebM transcoding needs an audio encoder only for inputs with audio. Copying compatible streams to WebM needs the muxer but no encoders.

MOV and MP4 can also convert to MP3 or WAV through FFmpeg. These routes transcode the first audio stream and omit video; inputs without audio are rejected before conversion. WAV output is 16-bit PCM. Use `file2x mp3 clip.mov`, `file2x mp3 clip.mp4`, `file2x wav clip.mov`, or `file2x wav clip.mp4`. `--mode copy` is unavailable for audio extraction. MP3 and WAV also convert to each other through the audio routes: `file2x wav song.mp3` and `file2x mp3 recording.wav`. MOV to MP4 uses the existing video route: `file2x mp4 clip.mov` copies compatible streams in auto mode and transcodes otherwise.

`--mode auto` and `--mode copy` use a deliberately conservative video remux matrix. MP4 accepts H.264, HEVC, or AV1 video with AAC, MP3, or ALAC audio. MOV accepts H.264, HEVC, ProRes, or MJPEG with AAC, ALAC, or supported PCM audio. WebM accepts VP8, VP9, or AV1 with Opus or Vorbis. Matroska accepts the bounded common codec set implemented in `internal/engine`, including H.264, HEVC, AV1, VP8, VP9, common MPEG video, AAC, MP3, FLAC, Opus, Vorbis, AC-3, ALAC, and supported PCM. Unknown combinations transcode in auto mode and fail in copy mode.

AVI and MPG/MPEG are declared transcode targets only; File2X does not claim a conservative copy matrix for them. M4A is probed as an ISO base media audio container and requires an audio stream. It is not treated as generic MP4 video.

ImageMagick often exposes HEIC and HEIF through the same coder. File2X treats either validated HEIF-family signature as compatible for those two requested extensions. AVIF is listed independently only when the runtime reports it.

## Page, frame, sheet, slide, and layer behavior

- PDF to PNG, JPG, WebP, or SVG requires `--select N` when the PDF has more than one page.
- Animated GIF, multi-page TIFF, HEIF-family, ICO, or another multi-item raster input requires `--select N` when the target can contain only one item.
- Routes to GIF, TIFF, ICO, or PDF preserve every item by default when ImageMagick and the target format support it. `--select N` may intentionally produce only one.
- DOCX, DOC, XLSX, XLS, PPTX, and PPT to PDF render the complete document through LibreOffice. No sheet, slide, or page selector is currently exposed.
- EPUB to PDF renders the complete publication through Calibre. No EPUB viewer, template, plugin, DRM removal, or Calibre option passthrough is exposed.
- PSD uses its composite image and reports that editable layers are not preserved. Flattened images never convert back to editable PSD.

## PDF and SVG rendering

MuPDF is selected for PDF input because its CLI has explicit page ranges, PNG and SVG output, bounded-memory rendering switches, portable tool builds, a published CVE ledger, and current upstream maintenance. It is AGPLv3 or commercially licensed. File2X can ask the platform package manager to install it, but does not bundle or redistribute it.

PDF and SVG raster routes default to 144 DPI. `--density`, `--width`, and `--height` provide structured bounds. SVG input is rejected if it declares entities, document types, network or file resources, or CSS imports. These controls reduce risk but do not replace operating-system sandboxing for hostile files.
