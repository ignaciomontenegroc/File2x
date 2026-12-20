# Architecture

The CLI constructs an `engine.BuiltinRegistry`. It has no process runner, executable search paths, cache or installer. The catalog declares directed pairs, required selection behavior and known limits. Inspection and conversion use the same catalog. The JSON engine identifier for a built-in operation is `file2x`.

## From input to published output

1. `internal/cli` resolves the output path, flags, saved permissions, batch conflicts and timeout.
2. `internal/media` checks signatures and document security rules. An extension alone cannot grant conversion support.
3. `internal/convert` plans the operation, probes the input, validates selection and chooses a copy or re-encoding method. The CLI plans the batch before starting conversion.
4. `internal/engine` runs in-process conversion. The only third-party packages in the CLI provide command-line parsing. The conversion graph uses File2X and the Go standard library.
5. The service checks file type, size, signature, probe results, item preservation and cancellation before publishing. Temporary files stay in a private directory on the destination filesystem. A successful item can remain published if a later batch item fails.

## Conversion code

| Package | Responsibility |
| --- | --- |
| `engine` | Native catalog and adapters, raster pipeline, PNG/JPEG/GIF, BMP, PSD composites and linear-light Lanczos resizing |
| `imageorient` | Bounded JPEG, PNG and WebP EXIF inspection and lossless pixel reorientation before resizing |
| `nativepages` | TIFF and ICO containers and item selection |
| `nativewebp`, `vp8encode` | Still VP8 and VP8L WebP decoding, lossless and quality-controlled encoding, alpha |
| `nativeavif`, `nativeheic` | AV1 lossless RGB stills, HEVC intra PCM stills and selected transform-coded HEVC image grids in ISO media containers |
| `nativesvg` | SVG parsing, local gradient paints, bounded geometry and antialiased rasterization |
| `imagepdf` | Lossless image PDF generation and extraction, bounded text and graphics rendering |
| `nativedoc` | DOCX, XLSX, PPTX and EPUB layout, text PDF generation and validation |
| `nativeaudio` | Integer PCM, WAV, AIFF and FLAC |
| `mp3encode`, `mp3decode` | MPEG-1 Layer III coding and sample conversion through integer PCM |
| `nativeaac` | ADTS and M4A framing and sample tables |
| `nativevideo` | Compatible ISO media and Matroska container remuxing and AAC track extraction |
| `nativetranscode` | Frame-based GIF, Motion JPEG and H.264 intra PCM conversion, timing, resizing and PCM audio |

`engine.BuiltinMethod` chooses the operation from the actual streams, destination, requested mode and dimensions. An MP4 or MOV can qualify for a packet copy even if its codec cannot be decoded to frames. Transcoded outputs are checked for frame count and duration before publication. The executable catalog test runs one supported example per directed pair with an empty `PATH` on each CI host.

See [supported formats](SUPPORTED_FORMATS.md) for restrictions. A valid container does not establish that every audio or video payload decodes successfully.

## Other operations

The settings server is loopback-only. Self-update is a separate, explicitly invoked operation. Source suites require a Go toolchain. Historical adapters and managed dependency code remain as reference material for tests, outside the CLI conversion path. Optional live comparisons can require installed software.
