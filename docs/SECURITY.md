# Security

File2X runs conversion code inside the CLI process. It reads local files and writes local outputs. The conversion path has no external engine discovery, codec downloads, subprocesses, remote conversion or network resource resolution. The settings page, explicit self-update and source test runner are separate commands.

## Controls

- File2X inspects signatures and bounded container structures before planning conversion. Extensions are hints.
- The native raster, document and media readers check dimensions, offsets, sizes, counts and supported structures before processing them. Exact limits vary by format. See [supported formats](SUPPORTED_FORMATS.md).
- Document layout uses local package contents only. Link labels may be rendered. Link targets are neither fetched nor made interactive.
- File2X writes to a private temporary directory next to the destination. It checks output type, size, signature and format-specific structure before publication and honors item preservation and cancellation checks. Existing files require `--overwrite`. Symbolic links and reparse points cannot be used as replacement files.
- A video or AAC remux validates container framing, sample references and stream compatibility. It does not decode every compressed packet.
- The PDF reader interprets a bounded set of text, image and path operators. It rejects unsupported operators, encrypted documents and interactive content. It never launches scripts or resolves remote resources. The searchable PDF validator checks the structure and integrity of File2X-generated document PDFs.

- OOXML ZIP inspection caps entry count, declared expansion, compression ratio, and relationship reads before conversion.
- Macro-bearing OOXML and compound Office inputs are rejected. External OOXML resource relationships remain rejected. Canonical passive hyperlink relationships can be allowed per HTTP/HTTPS/mailto scheme; Id, Type, Target, namespaces, modes, duplicate attributes and IDs, target syntax, and complete bounded XML are validated first. Legacy DOC/XLS/PPT keep the original strict link heuristics with no passive exemption. Common resource fields, external formulas, OLE/ActiveX and executable presentation actions are rejected; this is bounded detection rather than a complete Office grammar.
- SVG inspection parses the whole accepted input, up to the same 64 MiB limit, with strict XML and fails closed on malformed input. It rejects document types, entities, script and handler elements, foreign content, animation, network or file references, CSS imports, and anything larger than that limit before conversion. One text-only C2PA manifest with Base64 content is allowed directly inside a root-level SVG metadata element. File2X checks the encoding without trusting the payload. Script, attribute, namespace and external-resource checks still apply throughout the file.
- EPUB preflight requires a ZIP whose first stored entry is an exact `application/epub+zip` mimetype. It validates canonical `META-INF/container.xml`, the root OPF, manifest resources, and the spine before conversion.
- EPUB entry count, input size, individual expansion, total expansion, compression ratio, path length, XML depth, XML text, and inspected content size are bounded. Absolute, traversing, drive, UNC, reserved, link, reparse, encrypted, special, case-fold-colliding, and non-ASCII paths are rejected.
- EPUB scripts, event handlers, active CSS, remote URLs, out-of-package references, malformed XML, DRM markers, and Calibre Python-template metadata are rejected by default. `--allow-external-hyperlinks` is a typed EPUB-only exception for well-formed absolute HTTP(S) `href` values and strictly validated address-only `mailto:` values on HTML/XHTML `<a>` elements. It also accepts absolute HTTP(S) OPF metadata links only for EPUB 3 packages, when they are direct children of `<metadata>`, and when their relation is exactly `dcterms:conformsTo` or `a11y:certifierReport`. Preflight never resolves or fetches an accepted hyperlink. It still rejects remote images, stylesheets, fonts, scripts, frames, objects, embeds, SVG resources, CSS references, forms, unknown or misplaced metadata and OPF references, `base`, `xml:base`, refresh directives, `srcset`, other schemes, protocol-relative URLs, malformed URLs, credentials, and control characters. Preflight failure stops conversion.
- XHTML inspection accepts only the exact inert top-level `<!DOCTYPE html>` declaration, at most once and before the single document root. An XML declaration, when present, must be the first parsed token. Other document types, directives, entity declarations, duplicate attributes, text outside the root, and multiple roots are rejected before conversion.
- Office, EPUB and SVG each have three passive hyperlink scheme permissions, default false, saved in bounded schema-2 JSON below the File2X user root. Scheme flags override the legacy EPUB aggregate flag, then saved preferences. Schema-1 settings migrate on read without a write. The original EPUB setting/flag remain compatible shortcuts. Missing settings deny. Unknown or duplicate fields, incomplete schema-2 booleans, contradictory compatibility values, malformed/trailing JSON, unsupported schemas, oversized files, non-regular files, links, and reparse points fail closed. Writes use a mode-0600 temporary file and atomic rename. The original explicit EPUB flag retains its recovery behavior on unreadable settings, starting all other preferences at deny; its config shortcut can replace a corrupt file with defaults plus that EPUB choice.
- The settings page binds only to `127.0.0.1` on a random port. A 256-bit capability URL protects page/API access; writes require an independent CSRF token, exact same Origin, exact Host/port, loopback peer, and complete strict JSON. Cross-site Fetch Metadata, frames and external assets are denied. Responses are uncached, contain no referrer, and use CSP hashes. Saves check a revision and read back the result. This protects against unrelated websites, not another process running as the same user. Concurrent separate processes can race between revision check and publication; a detected mismatch prompts reload.
- Office external hyperlink IDs are scoped to their owning XML part and may be consumed only by canonical passive hyperlink elements with canonical relationship attributes. Images, templates and other resource consumers cannot repurpose those IDs. Uninspectable owners, relative inline resource references and base overrides remain denied.
- SVG permissions apply only to validated SVG `<a>` href/xlink:href targets. Preflight and rendering are separate checks. A local reference can pass preflight and still use a feature that the renderer rejects, such as a clipping path. The PDF image reader rejects annotations. Raster, PSD, audio and video routes expose no document-link permission.

- Self-update accepts only stable, non-draft GitHub releases with the exact archive name for Windows amd64, macOS amd64 or arm64, or Linux amd64 or arm64, plus the same release's `SHA256SUMS`. Its HTTP client requires credential-free HTTPS URLs, approved hosts, standard production ports, bounded redirects, and bounded responses.
- Self-update verifies the archive SHA-256 before extraction, requires the release workflow's exact root, executable, project license, README, third-party notice, and complete Apache-2.0, BSD-3-Clause, and Go license layout, rejects missing, extra, linked, special, oversized, duplicate, or unsafe entries, and executes the extracted candidate directly with `version --json` to require the compact public form of the selected semantic release version before replacing anything. The public envelope accepts only the version field and exposes no commit, dirty state, pseudo-version, or build date.
- Self-update targets only the resolved running File2X executable. Unix replacement uses same-directory staging, backup, validation, atomic rename, rollback, and directory synchronization. Windows uses a validated post-exit helper, an inherited process-lifetime handle, `ReplaceFileW`, hash and reparse checks, and conservative cleanup. Uncertain recovery states retain artifacts for independent verification.

## Trust boundaries

Format readers and renderers handle untrusted data in the same process that holds the user's file permissions. A parsing defect or resource exhaustion can affect that process. These checks do not provide OS isolation. For untrusted inputs use appropriate external containment. `--high-assurance` continues to refuse EPUB conversions because the CLI cannot guarantee this containment.

For self-update, SHA-256 proves that the archive matches `SHA256SUMS` published in the same GitHub release. The built-in updater does not check for or verify the required Sigstore bundle, so its installation decision does not independently protect against compromise of the repository, release workflow, publisher account, or release credentials. Verify the bundle manually as described below before using a release. The updater intentionally does not read GitHub tokens; the repository and release assets must be publicly readable.

## Verifying release artifacts

Download your platform archive, `SHA256SUMS`, and `SHA256SUMS.sigstore.json` from the same GitHub release. The release workflow signs the manifest with cosign using GitHub Actions OIDC. The bundle carries the signature, the short-lived Fulcio certificate, and the Rekor transparency-log entry. If the bundle is missing, do not use the release. Verify the manifest with cosign before checking the archive:

```sh
cosign verify-blob \
  --bundle SHA256SUMS.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/ignaciomontenegroc/File2x/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$' \
  SHA256SUMS
```

The identity expression pins verification to this repository's `release.yml` workflow running on a semantic-version tag; a signature produced by any other repository, workflow, or ref must fail. If cosign verification fails, do not use the archive.

To check the archive before unpacking it, run this in the directory containing the download and confirm that your archive is reported as `OK`:

```sh
sha256sum -c --ignore-missing SHA256SUMS
```

If GNU `sha256sum` is unavailable, use `shasum -a 256 <archive>` on macOS or `certutil -hashfile <archive> SHA256` on Windows and compare the result to the manifest entry for that exact filename.

## Residual risks

Self-update retains platform-specific filesystem and process-handoff risk, especially during Windows post-exit replacement. A compromised release publisher can publish an archive and matching checksum that pass the updater's automatic same-release integrity checks. Manually verify the required Sigstore bundle with the workflow identity pinned as described above; the updater does not perform that check. Protect release workflows and publisher credentials, and review unexpected releases before updating.

Complex documents can be rejected or render differently from the original. The renderer may omit unsupported styling. Explicit timeouts are cooperative. A long codec operation can finish its current unit of work before returning. Protect the source, destination and settings directories against concurrent changes. `FILE2X_HOME` selects the settings root. Use a directory that only the intended user can modify.

## Reporting a vulnerability

Do not open a public issue or attach sensitive samples to one. Submit a private report through [GitHub's repository security advisory form](https://github.com/ignaciomontenegroc/File2x/security/advisories/new). Include the affected File2X version, operating system, impact, reproduction steps, and the smallest safe evidence needed to investigate. GitHub keeps the report private between the reporter and repository maintainers while they coordinate remediation and disclosure.

After this document merges, a repository administrator must enable **Settings > Security > Advanced Security > Private vulnerability reporting**. The private report form is actionable only after that setting is enabled. Maintainers should also watch the repository for **Security alerts** so a submitted report is not missed.
