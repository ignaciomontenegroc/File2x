# PDF conversion

File2X generates image PDFs in `internal/imagepdf` and searchable document PDFs in `internal/nativedoc`. The CLI validates outputs in process. A page containing a single full-page image can use the lossless extraction path, including transparency masks. Other supported pages use the renderer for text, paths, multiple images, cropping and rotation. This includes previews of supported searchable documents created by File2X. The renderer uses approximate letter shapes and has [format and resource limits](SUPPORTED_FORMATS.md).

Use `file2x png report.pdf --select 2 --density 144` for the second page. The reader checks the whole document and may reject a file if another page has unsupported features. The document writer validates its own output separately from rendering.

## Historical implementation

The following decision describes the old MuPDF integration, retained only for source-level reference tests.


Decision date: 2026-07-22

## Decision

File2X uses MuPDF `mutool` as its optional PDF input and PDF validation engine. It invokes a separate executable through direct `os/exec` arguments. On Windows, `file2x deps install` can install MuPDF through Scoop; File2X does not link, embed, bundle, or redistribute MuPDF.

## Why MuPDF

- Current `mutool draw` and `mutool convert` documentation exposes explicit page ranges, raster resolution and pixel bounds, PNG output, and SVG output.
- `mutool draw` exposes a memory store limit and low-memory mode that File2X can combine with process timeouts.
- The command-line tools build on Windows, Linux, BSD, and macOS, and upstream describes the tools as portable executables without auxiliary runtime files.
- Upstream publishes release history and a product-specific CVE ledger, which makes patch-floor and revocation decisions reviewable.
- `mutool show` provides a bounded page-count probe before File2X chooses or preserves pages.

MuPDF does not directly emit JPG or WebP through the reviewed CLI output list. File2X therefore declares PDF to JPG and PDF to WebP as two-step routes: MuPDF renders a selected page to PNG, then ImageMagick encodes the requested target. File2X never presents those as native MuPDF routes.

## Licensing and distribution

MuPDF is offered under AGPLv3 or a commercial license. File2X uses an external executable, whether already present or installed through Scoop. This process boundary avoids embedding the library in the File2X binary.

The built-in dependency manifest contains no MuPDF artifact. Windows automatic setup delegates MuPDF installation to Scoop, so File2X managed receipts and `deps remove` still do not manage it.

## Alternatives reviewed

- Poppler provides mature `pdftoppm` and `pdftocairo` tools under GPL licensing. Official Windows distribution is less cohesive, so it does not improve the cross-platform runtime story enough to replace MuPDF.
- Ghostscript is mature and broadly packaged but is also AGPL or commercially licensed and exposes a larger interpreter surface than File2X needs.
- PDFium uses a permissive BSD license and has strong rendering foundations, but upstream ships a library rather than a stable conversion CLI. File2X would need to own or trust a native helper build, packaging, update, and security-response pipeline.
- PDF.js is permissively licensed but adds a JavaScript or WASM runtime and rasterization stack that is disproportionate for the native CLI.
- No pure-Go renderer reviewed provides the required fidelity, page support, SVG output, and security maintenance.

## Security posture

- Inputs are signature-checked before MuPDF starts.
- File2X probes page count and rejects an omitted selection for multi-page single-output routes.
- Rendering receives a 512 MiB store limit, low-memory mode, explicit page and output format, structured density or pixel bounds, and a context deadline.
- Outputs must be non-empty, match the requested signature, contain at least one page, pass format-specific validation, and publish transactionally.
- Generated PDFs are inspected for JavaScript, launch actions, document additional actions, embedded files, rich media, submit forms, and import-data actions where MuPDF exposes those objects.
- MuPDF remains an untrusted external parser. High-risk deployments should add operating-system sandboxing and network isolation.

## Upstream references reviewed

- MuPDF tools and formats: https://mupdf.readthedocs.io/en/latest/tools/mutool-convert.html
- MuPDF rendering options: https://mupdf.readthedocs.io/en/latest/tools/mutool-draw.html
- MuPDF installation and platform builds: https://mupdf.readthedocs.io/en/latest/guide/install.html
- MuPDF licensing: https://mupdf.readthedocs.io/en/latest/index.html
- MuPDF CVE ledger: https://mupdf.com/releases/cve
