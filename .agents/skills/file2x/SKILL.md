---
name: file2x
description: Convert local files with File2X, inspect supported routes, diagnose failures, or explicitly configure, manage dependencies, self-update, and run File2X source checks. Use for File2X operations and supported image, PDF, Office, EPUB, audio, or video conversions.
---

# File2X

Complete the requested File2X operation and verify its result. Preserve sources, use the current runtime's routes, and carry existing user authorization forward. User instructions take precedence over skill guidance; ask only when a missing choice affects the requested result or an additional mutation needs authorization.

## Choose the relevant path

Prefer the installed `file2x` executable for normal operation. In the source checkout, use `go run ./cmd/file2x` when no suitable executable is available or the task explicitly concerns the current source. Check live help when syntax is uncertain. Updating this skill or repository documentation does not request `file2x update`.

Use the [CLI reference](references/cli-reference.md) as needed, reading the relevant section rather than the whole file for every task. Live help and runtime results take precedence over static documentation.

| Task | Start here | Read when needed |
| --- | --- | --- |
| Convert or inspect a specific file | `file2x info <input> --json` | [Conversion flags and selection](references/cli-reference.md#every-global-and-conversion-flag) |
| List available conversions | `file2x formats --json` | [Format vocabulary](references/cli-reference.md#format-vocabulary-and-declared-routes) |
| Diagnose a missing engine or validator | `file2x doctor --json`, `file2x deps status --json` | [Dependency features](references/cli-reference.md#dependency-features) |
| Configure EPUB or diagnose its rejection | `file2x config show --json`, per-file `info` | [EPUB policy and security](references/cli-reference.md#persistent-epub-policy-and-security-modes) |
| Configure file hyperlink permissions | `file2x settings`, `file2x config show --json`, per-file `info` | [Persistent policy](references/cli-reference.md#persistent-epub-policy-and-security-modes) |
| Audit, install, or remove an engine | `file2x deps status --json` | [Dependency features](references/cli-reference.md#dependency-features) |
| Check or install a File2X release | `file2x update --check --json` | [Self-update](references/cli-reference.md#self-update-features) |
| Report version | `file2x version --json` | [Version](references/cli-reference.md#version-feature) |
| Run source regression checks | Requested suite from the checkout | [Test suites](references/cli-reference.md#source-test-suites-and-flags) |

Reuse relevant discovery results for the same executable, machine, and unchanged dependency state during the task. Run `formats` for a catalog; per-file `info` usually suffices for one conversion. Independent inspections can run concurrently. Keep conversion, conflicting destinations, dependency mutations, and dependent verification ordered.

## Convert to the intended output

1. Inspect the input's detected format, targets, missing capabilities, selection policy, and security findings. Extensions are hints. `info` may return `ok: true` with a security rejection inside `data.detection`; check those fields before converting. An underlying engine's general capabilities do not establish a File2X route.
2. Use `file2x <target-format> <input> [input...] [flags]`. There is no public `convert` subcommand or `--to` flag. Use `--output <path>` for one exact destination, or `--output-dir <directory>` for generated names. They are mutually exclusive. Otherwise outputs go beside inputs with the requested extension. Check destination conflicts, including duplicate basenames in batches.
3. Follow the probed selection policy. `--select` is 1-based and intentionally retains only one page, frame, or item. Do not silently choose page 1 for a whole-document request. Use raster sizing flags only on applicable routes. Keep `--mode auto` unless the user needs transcoding or compatible video stream copying.
4. Execute with `--json`; it already suppresses progress. Quote paths for the active shell or use an argument array; never interpolate untrusted filenames into executable shell text. Choose a realistic `--timeout` for large conversions. Its deadline covers the whole conversion batch.
5. Require exit code zero and a valid envelope with `ok: true`. Conversion `data` is an array even for one input. Verify every reported output is a non-empty regular file at a distinct path from its source. Inspect outputs with `info` when detected format, metadata, or downstream use matters. Verify only the quality claims relevant to the request, such as dimensions, duration, pages, or rendered content.

Examples (replace paths with actual inputs and destinations):

```text
file2x png "C:\files\report.pdf" --select 3 --output "C:\files\page-3.png" --json
file2x webp "C:\images\one.png" "C:\images\two.png" --output-dir "C:\images\converted" --json
```

## Apply authorization to the exact operation

A conversion request authorizes new outputs. Make routine reversible choices and finish the work. Reuse explicit authorization for the specified mutation instead of asking again. A conversion or diagnosis request alone does not authorize installation, removal, persistent settings, executable replacement, or weakened EPUB policy. If additional authorization is needed, first prepare the exact command, affected paths or packages, and relevant diagnostics; continue independent work while waiting.

- Preserve input files. Add `--overwrite` only when replacing the inspected existing regular output is intended. Preserve old outputs and updater recovery artifacts unless their deletion is authorized.
- Limit authorized dependency changes to the named engine. Unnamed `deps install` may install all missing standard engines through package managers; Calibre remains opt-in. A local `--manifest` is a user-reviewed trust decision for FFmpeg or ImageMagick. Use the named engine to avoid broadening it. `deps remove` removes only the inspected File2X-managed FFmpeg, ImageMagick, or Calibre directory.
- `settings` opens the local settings page; Save and `config set` change persistent preferences. Office, EPUB, and SVG each support passive HTTP/HTTPS/address-only mailto permissions via `<format>.allow-<scheme>-hyperlinks` or matching `--<format>-allow-<scheme>-hyperlinks=true|false` overrides. Explicit false wins over saved allow. The original `--allow-external-hyperlinks` remains an EPUB-only aggregate; scheme flags win over it. Resource/active exceptions are unavailable, legacy Office stays strict, and PDF schemes are engine-controlled. Do not bypass preflight by calling an engine. For hostile EPUBs, use `--high-assurance` and report unavailable OS containment. External parsers are not an OS sandbox.
- `update` replaces only the running File2X executable. On Windows, `staged` means a helper is pending, not confirmed installation. After the process exits, verify the executable and reported version before claiming installation; retain recovery paths if uncertain. Read the self-update reference for refusals and validation boundaries.
- `FILE2X_HOME` redirects engines, receipts, settings, and caches. Preserve the selected root unless a change or isolated environment is requested.

## Diagnose once, then act on evidence

Read `error.kind`, message, and exit code. Use the [JSON and exit-code reference](references/cli-reference.md#json-automation) when interpreting an unfamiliar response.

For `missing_capability`, identify the specific engine or validator through diagnostics. For `unsupported_conversion`, report the absent declared route; dependency installation cannot create one. For an output conflict, choose an available destination unless the user requested that exact path or authorized replacement. For selection ambiguity, ask which items to retain. Security rejection, timeout, malformed JSON, or nonzero exit is failure; do not bypass checks or repeat the same failing command without changed evidence.

A failed batch can leave earlier valid outputs published, while its error envelope omits partial results. Inspect planned destinations independently and report verified partial completion. Preserve outputs; retry only unresolved inputs and avoid adding `--overwrite` blindly.

Run source suites only for requested development checks or relevant code changes. `file2x test` defaults to `full`, rejects `--json`, writes `.verification/test-report.json`, and is not bounded by the CLI `--timeout`. Choose checks proportionate to the change and stop after sufficient evidence. Suite success does not validate a user's particular conversion.

## Report the verified result

Lead with completion or the concrete blocker. Link produced files using absolute paths and give batch counts when useful. Include the chosen method and validation details only when they explain the outcome. Distinguish completed, failed, and unverified outputs or staged updates. Keep the response concise; do not equate a file's existence, an inspection envelope, or a successful suite with verified conversion quality.
