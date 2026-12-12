---
name: file2x
description: Use File2X to convert local images, PDFs, Office documents, EPUBs, audio and video. Covers SVG rasterization, transparent PNGs, multi-size ICO icons, page or frame selection, batch conversion, stream copying, format inspection, troubleshooting, settings, self-update and source tests.
---

# File2X

## Choose the executable

Use the installed `file2x` for routine work when it supports the request. Older installations may use external programs or lack flags in this checkout. Check the chosen executable's `--help` for flags and `formats --json` for its full catalog. `version --json` reports only the public product version.

For current source behavior, build from the repository root into an unused path with `go build -trimpath -buildvcs=false -o bin/file2x ./cmd/file2x`. On Windows, build to `bin/file2x.exe` and run `.\bin\file2x.exe`. Substitute the explicit binary path for `file2x` throughout inspection, conversion and verification. Building may download Go modules. This build converts locally with built-in code only. It never uploads inputs, fetches resources or invokes external converters.

## Inspect and convert

```text
file2x info "logo.svg" --json
file2x png "logo.svg" -o "logo.png" --json
file2x info "logo.png" --json
```

1. Inspect each input. Check `data.detection.security_risks` even when `ok` is true. Stop on rejection. Check the detected format, `data.metadata`, `data.targets` and the matching route's selection and limitations. Look in `data.unavailable_routes` for reasons. A listed route can still fail on unsupported content.
2. Use `file2x <target> <input> [input...] [flags] --json`. Pass paths as separate arguments. Quote paths in shell commands and never interpolate untrusted filenames into shell code. Use `-o` or `--output` for one exact path, or `--output-dir` for generated names. Otherwise outputs go beside the inputs. Check for duplicate names and collisions with **any** source. Preserve originals. Use `--overwrite` only for an inspected regular output the user authorized replacing.
3. Follow `data.routes[].selection`. For `required_if_multiple`, use one-based `--select N` to retain one page, frame or item. Omit `--select` to keep all items on `preserve_all` routes. Routes marked `none` or `flatten_composite` reject selection. For all pages of a PDF, run once per page with distinct names. Ask only if the desired selection is unclear.
4. Allow enough time for the entire batch. The default `--timeout` is `5m`. JSON output suppresses progress.

## Choose output options

```text
file2x png "logo.svg" --background "#123456" -o "logo-dark.png" --json
file2x ico "logo.svg" --icon-sizes 16,32,48,256 -o "app.ico" --json
file2x webp "report.pdf" --select 3 -o "page-3.webp" --json
file2x webp "one.png" "two.png" --output-dir "converted" --json
```

- **Images and pages.** This checkout converts saved PSD composites, supported SVGs and individual PDF pages to PNG, JPEG, GIF, BMP, TIFF, ICO, WebP, HEIC or AVIF. SVG supports local linear and radial gradients. Check complex artwork and PDF text visually. Use `--density` for SVG or PDF rasterization (default 144 DPI), or `--width` and `--height` to fit a box.
- **Transparency.** SVG to PNG preserves transparency by default. Use `--background transparent` explicitly or place a named color or quoted hex behind the artwork. Painted areas stay painted. JPEG and HEIC require an opaque background and default to white.
- **Icons.** `--icon-sizes` creates square entries in one ICO from one image. Supply up to 16 distinct integers from 1 to 256, separated by commas. Use `--select N` for multi-item inputs. Omit both `--width` and `--height`.
- **Photos.** This build applies recognized EXIF orientation to JPEG, PNG and still WebP inputs before resizing. `info` reports oriented dimensions. Avoid rotating twice or assuming metadata is copied.
- **Audio and video.** Check the actual streams. `--mode auto` prefers compatible packet copy. Use `--mode copy` to require it. Frame conversion and resizing support GIF, Motion JPEG and a limited H.264 intra PCM profile. MP4 frame output can be large.

## Verify the actual files

Require exit code zero and valid JSON with `ok: true`. Match one conversion `data[]` result per input. Review `method` and `limitations`. Confirm each `output` is a separate, nonempty regular file and run `info` on it to verify its format and relevant metadata. For ICO, compare every `data.metadata.icon_sizes` pair with the requested sizes.

Check what the user will see or hear. Inspect decoded pixels for alpha, backgrounds, gradients and orientation, preview document pages for layout, or check duration and tracks for media. Report verified outputs with absolute links and identify any quality checks you could not perform.

On failure, read `error.kind`, `error.message` and `error.exit_code`. For `missing_capability`, check `doctor --json` and `deps status --json`. For `unsupported_conversion`, check the route, requested options and file limits. Do not install or invoke another converter to bypass a missing route or security check. For an output conflict, choose a free name unless the user specified the exact path. A failed batch can leave completed outputs without listing them. Inspect every planned destination, report partial results and retry only unresolved inputs after addressing the cause.

## Settings, updates and tests

Use the [CLI reference](references/cli-reference.md) for detailed flags, policies, update checks and exit codes. Carry forward existing authorization. Get separate authorization for installation, removal, persistent changes or weaker security settings when these go beyond the request.

- **Permissions.** Keep `FILE2X_HOME` unchanged unless requested. Use `config show --json` for saved settings and check `data.effective_policy` in `info`. For authorized passive HTTP, HTTPS or address-only mailto links, use the same override on inspection and conversion, such as `--svg-allow-https-hyperlinks=true`. Per-scheme flags for Office, EPUB and SVG override saved settings even when set to `false`. They also override the EPUB-only `--allow-external-hyperlinks`. Saving in `settings` or using `config set` persists changes. Never bypass preflight. For hostile EPUBs, use `--high-assurance` and report unavailable OS containment.
- **Updates.** `file2x update --check --json` queries GitHub without replacing files. Run `file2x update` only when authorized to replace that running executable. Editing this skill does not authorize it. On Windows, `staged` means a helper is pending. Verify the executable and version after exit before claiming installation. Preserve recovery files.
- **Source checks.** Run relevant suites only from a checkout. `file2x test` defaults to `full`, rejects `--json`, ignores the CLI timeout and writes `.verification/test-report.json`. Tests cannot establish the quality of a particular output.
