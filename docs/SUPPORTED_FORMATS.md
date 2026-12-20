# Built-in conversions

`file2x formats --json` lists 144 directed pairs. Use `file2x info <input> --json` to check the detected streams, available destinations and selection policy. A recognized signature alone does not guarantee that the file can be decoded. There is no fallback to installed programs.

## Images and documents

The nine raster formats are PNG, JPEG, GIF, BMP, TIFF, ICO, WebP, HEIC and AVIF.

| Input | Outputs | Scope |
| --- | --- | --- |
| Any raster format | Each of the other eight and PDF | See the codec limits below. JPEG and HEIC use white by default and accept a different solid background. |
| PSD | All nine raster formats and PDF | Saved 8-bit or 16-bit grayscale or RGB composite, using raw data, PackBits or ZIP without prediction. |
| SVG | All nine raster formats and PDF | Antialiased paths, shapes, transforms, fills, strokes, local linear and radial gradients, and inline styles. No text, filters, clipping, masks or embedded images. |
| PDF | All nine raster formats | Choose one page. The reader supports classic cross-reference tables and checks all pages. |
| DOCX, XLSX, PPTX, EPUB | Searchable PDF | Supported Latin text, including Spanish, pagination and PNG or JPEG pictures. Layout and fonts may differ. |

For a multi-item source and a single-image output, choose a one-based page, frame or icon with `--select`. On raster routes, multi-image GIF, TIFF, ICO and PDF targets retain all supported items by default. GIF has up to 256 colors and binary transparency per frame. Raster conversions do not preserve animation timing or ancillary metadata. The separate video routes below use frame timing.

### Transparency and background colors

SVG to PNG keeps unpainted areas transparent, including partial coverage at antialiased edges. A white rectangle in the SVG remains white. The option works on the alpha channel and never removes a color that is already in the artwork.

```text
file2x png logo.svg -o logo.png
file2x png logo.svg --background "#1e293b" -o logo-dark.png
file2x png logo.svg --background white -o logo-white.png
```

Use `--background transparent` to request a clear canvas explicitly. A color is placed behind the artwork after resizing. Quote hex values so the shell passes the leading `#`. File2X accepts `#RGB`, `#RRGGBB`, their optional trailing alpha digits, common names such as `black` and `white`, and supported SVG `rgb()` and `rgba()` colors.

The option applies to raster output from images, SVG or a supported PDF page, and to each page when writing images to PDF. Rendered text and graphics PDF pages normally use white paper. An explicit background changes only the unpainted areas and shows through translucent content. Direct PDF image extraction preserves existing alpha by default. JPEG and HEIC require an opaque color. GIF allows only fully transparent or opaque backgrounds. Document layout, audio and video routes reject the option.

### SVG gradients and metadata

Gradients can fill shapes or strokes, including translucent stops. The renderer supports local references, transforms, both object and user coordinate systems, and the default pad spread. It rejects external resources, cyclic references, repeat or reflect spread, linearRGB interpolation and radial focal points outside the circle.

A [C2PA manifest in SVG metadata](https://spec.c2pa.org/specifications/specifications/2.1/specs/_attachments/C2PA_Specification.pdf#page=201) is treated as inert text. File2X reports its presence and leaves the source unchanged. It does not verify the credentials or attach them to the converted file.

### Creating icons

```text
file2x ico logo.svg --icon-sizes 16,32,48,256
file2x info logo.ico
file2x png logo.ico --select 4 -o large.png
```

Sizes are distinct integers from 1 to 256 in the order given, with up to 16 entries. The image is centered without stretching. Padding is transparent unless you choose a background. Use one source image per set and `--select` for multi-item files. Omit `--width` and `--height` when specifying sizes. Without `--icon-sizes` the usual ICO conversion preserves supported entries and fits each within 256 × 256.

### Camera orientation

Before sizing or encoding, File2X applies all eight EXIF orientation values for JPEG, PNG and WebP, including mirrored images. Inspection shows the display dimensions and reports a non-identity source orientation as `metadata.exif_orientation` in JSON. The scan covers up to 32 MiB and 4096 segments with up to 1 MiB of EXIF data. Missing, malformed or out-of-bounds orientation data leaves the pixels as stored. TIFF handles orientation per page.

### Image codecs

- **WebP** reads still lossy VP8 and lossless VP8L, including alpha. The default writer is lossless. Set `--webp-quality 1` through `100` to use lossy 4:2:0 VP8 with lossless 8-bit alpha. Even quality 100 can change colors. No animated WebP. Lossless encoding is limited to 16 megapixels.
- **HEIC** reads opaque full-range 8-bit 4:2:0 HEVC stills, including some phone photos stored as a grid of independently coded tiles. File2X assembles the primary image, trims edge padding and applies the grid rotation. It exports the SDR image without applying or preserving ICC profiles or Apple HDR gain maps. Transform-coded input requires single-slice IDR pictures with 32×32 coding tree units, 8×8 minimum coding units and no optional transform splits. Each coded tile is limited to 1,048,576 pixels, with a total of 33,554,432 coded pixels. Other HEVC profiles, alpha and generic HEIF are unsupported. HEIC output remains a single intra PCM picture and can be large.
- **AVIF** reads and writes single-tile lossless 8-bit identity RGB with 4 × 4 DC prediction and optional straight alpha. Maximum 4096 pixels per edge, 2304 blocks of 64 × 64 pixels and 128 MiB per file. The reader rejects typical lossy and YUV AVIFs.
- **TIFF** supports chunky strips or tiles in either byte order with uncompressed, LZW, Deflate or PackBits data. The writer uses uncompressed RGBA.
- **ICO** reads PNG and classic DIB entries. Output uses 32-bit DIB entries fitted within 256 × 256. **BMP** supports common uncompressed and bitfield layouts.

Raster processing is bounded by file size and pixel count. Some formats have smaller limits than the general 48-megapixel ceiling. File2X does not perform ICC color management. SVG uses 96 DPI for natural size. Rasterization defaults to 144 DPI. Use `--width` and `--height` to fit an image within a box.

### PDF and Office layout

A page with a single full-page image can use direct extraction, including supported JPEG and Flate streams, indexed colors and transparency masks. Use the original DPI for the original resolution. Other supported pages are rendered from text, paths, multiple images, cropping and rotation. Text uses approximate glyph shapes. The renderer is limited to 32 million pixels per page and 1200 DPI. Complex fonts, form objects, annotations, encryption and unsupported operators can prevent conversion.

Word layout supports inherited paragraph styles, indentation, spacing, table grids, horizontal spans and static headers and footers. Spreadsheet layout includes row and column sizes, themed colors, borders, alignment, common number formats and cached formula results. Slides support nested groups, themed fills, text insets and styled runs. Dynamic fields, vertical or spreadsheet merges, charts, rotated slide objects and arbitrary number formats can be rejected or differ from Office. Formulas are not recalculated. Permitted hyperlinks keep visible labels only.

## Audio and video

| Input | Outputs | Scope |
| --- | --- | --- |
| WAV, AIFF, FLAC | Each of the other two and MP3 | Lossless integer PCM routes support up to eight channels. MP3 encoding requires mono or stereo. No floating-point PCM or metadata transfer. |
| MP3 | WAV, AIFF, FLAC | MPEG-1 Layer III at 32, 44.1 or 48 kHz, mono or stereo, constant or variable bit rate. |
| ADTS AAC, M4A | The other container | AAC-LC packet copy. ADTS cannot store MP4 edit lists, priming or padding metadata. |
| MP4, MOV | Each other or M4A | Copy compatible H.264, HEVC (`hvc1`), MPEG-4 Part 2 and AAC-LC tracks. M4A extraction requires exactly one AAC-LC track. |
| MKV, WebM | Each other | Copy compatible VP8, VP9 or AV1 video and Opus or Vorbis audio. |
| GIF, AVI, MOV, MP4 | Each of the other three | Frame conversion for GIF, Motion JPEG and supported H.264 intra PCM. See restrictions below. |

MP3 encoding accepts common PCM sample rates from 8 to 192 kHz and resamples when necessary. The output uses 160 kbps for mono or 320 kbps for stereo. The encoder uses long blocks without a bit reservoir, which can reduce fidelity on sharp transients. Decoding handles bit reservoirs and supported gapless tags. MPEG-2/2.5 Layer III, free format, intensity stereo, emphasis and VBRI are unsupported.

`--mode auto` prefers compatible packet copy. Use `--mode copy` to require it. The remuxer checks framing and sample references without decoding every packet. Fragmented MP4, external media, unsupported tracks and laced Matroska blocks are rejected. Optional metadata can be discarded.

Use `--mode transcode` or a requested size to require frame conversion on MOV and MP4. Inputs must be GIF, Motion JPEG in AVI/MOV/MP4 or the supported H.264 intra PCM profile in MOV/MP4. Ordinary compressed H.264 and HEVC streams cannot be resized or converted to GIF. AVI and MOV frame outputs use Motion JPEG. MP4 frame output uses H.264 intra PCM and can be very large. Compatible mono or stereo PCM16 audio is preserved between video containers. GIF output rejects audio.

GIF input plays once, with 100 ms used for an unspecified frame delay. GIF output rounds cumulative time to centiseconds. AVI can repeat frames to preserve variable timing. General limits include 1 GiB, 4096 pixels per edge, 4096 × 2160 pixels per frame, 60,000 frames and 600 million total pixels. GIF frame conversion has stricter limits.

## Remaining gaps

Unsupported routes include legacy DOC/XLS/PPT, standalone Opus and Ogg Vorbis conversion, MPEG program streams and PDF-to-SVG. The supported subsets above do not provide full compatibility with every file that shares an extension.

## Supported platforms

CI runs the compiled CLI with an empty `PATH` on Windows, Ubuntu and macOS. Each advertised pair gets a supported example. This checks routing and output validation for those files. See the [implementation log](IMPLEMENTATION_LOG.md) for further verification.

| Platform | CPU |
| --- | --- |
| Windows | amd64 |
| Linux | amd64, arm64 |
| macOS | amd64, arm64 |

The macOS and Linux targets are build-verified from this Windows workspace. GitHub Actions runs CI on hosted Windows, macOS, and Ubuntu runners and cross-builds every target in the table. It runs on every pull request, every push to `main`, and as the gate for every release. A hosted runner does not imply native testing of both architectures listed for an operating system. Non-Windows engines are not claimed as locally live-tested here.
