---
name: file2x
description: Use the File2X CLI to inspect, convert and verify local images, PDFs, Office documents, EPUBs, audio and video. Use for batch exports, page or frame selection, icons, stream copying and File2X troubleshooting, settings, updates or source tests.
---

# File2X

Use the same executable for inspection, conversion and verification. For routine work, check the installed `file2x` with `--help` and `formats --json`. The public `version --json` value alone cannot identify supported features. Older builds may use external converters.

For checkout-specific behavior, build from the repository root with the Go version in `go.mod` or newer. Use an unused output path, for example `go build -trimpath -buildvcs=false -o bin/file2x ./cmd/file2x`. On Windows use `-o bin/file2x.exe`. Replace `file2x` below with `./bin/file2x` or `.\bin\file2x.exe`. The build may download Go modules. This checkout converts locally with built-in code and never fetches linked resources.

## Inspect and convert

```text
file2x info "logo.svg" --json
file2x png "logo.svg" --width 1200 -o "logo.png" --json
file2x info "logo.png" --json
```

1. Inspect each input. Stop on nonempty `data.detection.security_risks` or a rejection, even with exit 0 and `ok: true`. For authorized passive links, repeat the same [permission flags](references/cli-reference.md#hyperlink-permissions) on inspection and conversion.
2. Find the entry in `data.routes` whose `to` matches the canonical target for the detected input. Read `selection`, `limitations`, `data.metadata` and any `data.unavailable_routes[].reason`. A catalog entry alone cannot guarantee decoding. This build has no same-format routes.
3. Use `file2x <target> <input> [input...] [flags] --json`. Pass paths as separate arguments. Each input produces a separate output. Use `-o` for one exact path or `--output-dir` for generated names. Otherwise outputs go beside the inputs. Check for collisions with every source and destination. Use `--overwrite` only for an inspected regular output the user authorized replacing.
4. Group inputs that need the same flags. The default `--timeout 5m` covers the entire batch. JSON suppresses progress.

**Large SVGs.** If `info` fails specifically with `SVG raster exceeds`, it checked the natural size at 96 DPI. Conversion checks the requested raster and repeats security checks. When a smaller export meets the request, pass `--width`, `--height` or ICO `--icon-sizes` directly to conversion. The default 144 DPI can also exceed the limit after successful inspection. Preserve any required resolution. See [SVG sizing](references/cli-reference.md#svg-sizing) for limits and an example.

## Choose what to keep

| Route selection | Action |
| --- | --- |
| `required_if_multiple` | If `metadata.items` exceeds one, pass one-based `--select N`. To export all PDF pages, run once per page with distinct output paths. |
| `preserve_all` | Omit `--select` to keep all items, or choose one. Raster routes lose animation timing. |
| `flatten_composite` | Use the saved PSD composite. Omit `--select`. |
| `none` | Omit `--select`, including for GIF to video. |

```text
file2x ico "logo.svg" --icon-sizes 16,32,48,256 -o "app.ico" --json
file2x png "animation.gif" --select 3 -o "frame-3.png" --json
file2x webp "report.pdf" --select 3 -o "page-3.webp" --json
file2x webp "one.png" "two.png" --output-dir "converted" --json
file2x m4a "clip.mp4" --mode copy -o "audio.m4a" --json
```

- **Images.** Size bounds preserve aspect ratio. File2X applies supported EXIF orientation before resizing. Avoid rotating twice. SVG to PNG keeps transparency. Use `--background "#123456"` behind the artwork. It cannot remove a painted white rectangle. For GIF exports, check the [composed frame](references/cli-reference.md#gif-frames).
- **Icons.** Use `--icon-sizes` with one source item, selecting it if necessary. Supply up to 16 distinct sizes from 1 to 256. Omit both dimension flags.
- **Media.** Inspect `metadata.streams`. Default `auto` prefers compatible stream copy. Use `--mode copy` to require a stream copy. Check `limitations` for omitted metadata. M4A extraction requires exactly one AAC-LC track. Check [codec and format limits](references/cli-reference.md#format-vocabulary-and-declared-routes) before promising resizing or frame conversion.

## Verify and recover

Require exit 0, valid JSON, `ok: true` and one conversion `data[]` entry per input in order. Review `method` and `limitations`. Confirm each `output` is a separate, nonempty regular file. Run `info` on it and check format, dimensions, item count or streams. Compare every ICO `metadata.icon_sizes` pair in order.

Verify what matters to the user, such as decoded alpha and colors, page layout, duration or audio tracks. Link the actual outputs and identify any quality checks you could not perform.

On failure, use `error.kind`, `error.message` and `error.exit_code` to [diagnose the cause](references/cli-reference.md#typed-exit-codes). A failed batch can leave completed files without listing them. Inspect every planned destination and retry only unresolved inputs after addressing the cause. Never bypass preflight or silently switch converters.

## File2X maintenance

Use the [CLI reference](references/cli-reference.md) for flags, diagnostics, settings, self-update and source tests. Keep persistent settings and the installed executable intact unless the request authorizes changes. For hostile EPUBs, use `--high-assurance` and report unavailable containment without downgrading. On Windows, verify a staged update after the original process exits. Run focused checks locally. GitHub Actions runs CI on pull requests and pushes to `main`. Bare `file2x test` runs the full suite and rejects `--json`.
