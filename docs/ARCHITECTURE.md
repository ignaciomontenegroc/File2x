# Architecture

File2X keeps policy decisions above engine details:

```text
cmd/file2x
    -> internal/cli       flags, JSON envelopes, exit behavior
    -> internal/convert   detection, routing, transactional output
    -> internal/engine    explicit routes plus ImageMagick, FFmpeg, MuPDF, LibreOffice, and Calibre adapters
    -> internal/process   direct os/exec invocation, bounded logs, and process-tree termination
    -> internal/deps      verified File2X-owned dependencies and audit evidence
    -> internal/update    release selection, artifact validation, and transactional executable replacement
    -> internal/media     signatures, bounded container inspection, and file taxonomy
    -> internal/apperr    typed failures and exit codes
```

The planner reads a signature, applies format-specific security preflight, looks up one explicit directed route, discovers every engine and validator required by that route, and probes the input. It does not select engines from broad file kinds. A route may contain one reviewed step or an explicit chain, such as PDF to PNG through MuPDF followed by PNG to JPG through ImageMagick. For video, the planner selects either a conservative compatible stream-copy remux or a declared direct transcode according to `--mode`.

The taxonomy covers raster images, vector images, documents, spreadsheets, presentations, audio, and video. `KindRaster` retains the serialized JSON value `image` for v0.1 compatibility. The route catalog is intentionally directional. It includes raster-to-raster, supported raster/vector/Office-to-PDF, EPUB-to-PDF, PDF-to-raster/SVG, audio, and video routes, but it cannot infer routes from coincidental engine capabilities.

The converter creates a mode-0700 directory on the destination filesystem, asks the selected adapter to write there, checks the output signature, probes the result, and only then renames it into place. This placement normally gives an atomic same-filesystem commit. Transactional overwrite uses a same-directory backup and restores it if the final rename fails.

Self-update is separate from conversion and managed dependencies. `file2x update --check` performs release discovery and semantic-version comparison without changing files. `file2x update` resolves the currently running executable with `os.Executable`, selects the highest stable non-draft GitHub release from bounded API pages, and requires the exact platform archive plus `SHA256SUMS`. The service restricts HTTPS hosts, redirects, credentials, ports, and response sizes; verifies the archive checksum and exact layout; extracts only the expected executable into a private temporary directory; and runs that candidate directly with `version --json` before installation. Candidate validation maps the canonical three-part release tag to the compact public version and accepts no public provenance fields.

On macOS and Linux, the updater prepares a same-directory candidate and verified backup, atomically renames the candidate over the running executable, validates the installed hash, synchronizes the directory, and rolls back on failure. On Windows, the validated candidate becomes a hidden post-exit helper because the running executable is locked. An inherited process-lifetime handle gates `ReplaceFileW`; a second helper removes recovery files only after target, helper, backup, hashes, and reparse status are revalidated. An uncertain rollback retains recovery files and is reported distinctly from a proven preserved installation. Update networking, executable lookup, candidate execution, and platform installation are isolated behind injectable seams for deterministic tests.

Engine discovery is lazy for conversion and complete for `formats`, `doctor`, and `info`. The complete inventory discovers ImageMagick, FFmpeg, MuPDF, LibreOffice, and Calibre concurrently. Conversion discovery asks the dependency manager only for managed directories belonging to the engine required by the selected route, searches the system `PATH`, checks narrow standard Windows install locations for ImageMagick and LibreOffice, and checks the standard macOS LibreOffice application locations. A requested managed directory is exposed only after its receipt and installed-file inventory pass the existing audit. The audit result is reused within that command when executable trust is checked, so a managed payload is not hashed twice during one discovery. Broad dependency status commands still inspect every managed engine. ImageMagick capabilities come from `magick -list format`. FFmpeg demuxers, muxers, and encoders come from `ffmpeg -formats` and `ffmpeg -encoders`. FFprobe supplies stream metadata. MuPDF and LibreOffice expose fixed, reviewed route vocabularies after a successful version probe. Calibre is the exception to system fallback: discovery may report an unknown system path, but only the canonical executable inside a verified managed receipt is version-probed or used.

MuPDF is the selected PDF backend. It is invoked only as the external `mutool` process and is not linked or bundled. Direct MuPDF routes emit PNG or SVG. JPG and WebP add an explicit ImageMagick step. PDF-producing ImageMagick and LibreOffice routes require MuPDF as an output validator. LibreOffice receives a conversion-specific `UserInstallation` URI below the restricted transaction directory, so it cannot attach to or modify the normal profile.

EPUB preflight lives in `internal/media` and completes before Calibre discovery or adapter launch. The Calibre adapter copies the source into a fresh restricted transaction, creates isolated state directories, constructs a replacement environment, and invokes the managed canonical executable with input and output paths as its only arguments. `internal/process` binds the process to a Windows job object or Unix process group, enforces timeout and disk limits, retains only bounded redacted tails, and kills descendants on failure. The service then asks MuPDF to require at least one page and reject supported unsafe active-content markers before atomic output publication.

Passive hyperlink permissions travel as typed per-invocation options through detection and planning. EPUB permissions also reach Calibre's probe and copied-input transaction preflight. Office, EPUB, and SVG each expose HTTP, HTTPS, and address-only mailto choices, defaulting to deny. Scheme-specific flags override the EPUB compatibility shortcut, which overrides saved values. Existing schema-1 EPUB preferences migrate in memory to all three EPUB schemes; an explicit save writes schema 2. Other formats expose no unimplemented scheme filter. Resource and active-content checks remain mandatory.

`file2x settings` serves the embedded single-page settings form on a random IPv4 loopback port. The capability URL, exact Host and same-Origin checks, CSRF token, strict bounded JSON, CSP, and revision conflicts protect its API. The page and CLI use the same settings store and resolved policy, without package-global mutable permission state. The server stops on context cancellation or idle expiry. All persistent preferences are available on the page; conversion/output flags remain per invocation.

Successful capability discovery is cached for 24 hours under the File2X user directory. The directory defaults to the operating system's user configuration location and can be overridden with `FILE2X_HOME`. Cache entries are tied to engine and probe paths, file sizes, modification times, resolved symbolic-link targets, and Scoop shim metadata when present. A changed identity or expired entry triggers live discovery. The cache avoids repeated engine startup and parsing, but does not replace managed dependency receipt or checksum auditing.

Document and image routes minimize process startup without weakening validation. One MuPDF `show` call returns both the page count and the reviewed active-content objects for a PDF. PNG and JPEG results produced by ImageMagick are signature-checked by the service and then dimension-checked in-process, so those outputs do not require a second ImageMagick launch. Other formats retain their engine-specific output probe. These paths preserve the same selection, output validation, and atomic publication rules.

Batch planning validates every destination before conversion begins. Execution uses a bounded worker pool and writes results into their original input positions. Automatic scheduling keeps video serial and permits up to four non-video conversions at once. The first failure cancels remaining work through the shared context.

Multi-item policy is route metadata. A single-output route requires `--select` when probing finds multiple pages, frames, or images. Preserving routes pass all items and validate the resulting item count when the output engine exposes it. PSD is a special composite-flatten route whose result always reports layer loss. Density and pixel bounds are structured options, never arbitrary engine arguments.

The dependency trust chain is:

```text
reviewed manifest
    -> immutable source policy
    -> bounded HTTPS download
    -> archive SHA-256
    -> safe extraction
    -> complete installed-file inventory
    -> repository warning and revocation review
    -> managed engine discovery
```

System engines are outside that receipt chain. File2X reports their path and version but keeps their provenance and integrity status `unknown`. This status prevents Calibre execution even though other system engines remain eligible under their existing route policies.

The only production Go module outside the standard library is Cobra. There is no CGO and no npm or external scanner runtime dependency.
