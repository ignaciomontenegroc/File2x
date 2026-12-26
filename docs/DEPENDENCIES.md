# Runtime dependencies

File2X requires no external programs or third-party codec libraries for conversions. Build the CLI using Go 1.27.5 or newer. The command-line parser uses the modules in `go.mod`. Use `file2x deps status` to list the platform and built-in paths. Engine setup commands have been retired. Previous managed files are neither loaded nor deleted.

## Historical implementation

The following notes describe the legacy code used by source-level comparison tests. Commands in this section apply only to older releases.


File2X prefers compatible system engines for ImageMagick, FFmpeg, MuPDF, and LibreOffice. `deps install` detects those four engines, skips engines already available, installs every missing engine, refreshes discovery, and verifies that each engine is usable. It delegates to Scoop on Windows, Homebrew on macOS, and the first available supported native package manager on Linux: `apt-get`, `dnf`, `pacman`, `apk`, or `zypper`. Passing an engine name limits the operation to that engine. For FFmpeg or ImageMagick on Windows or macOS, `--manifest <path>` uses the File2X-owned reviewed-artifact workflow instead.

Calibre follows a stricter trust policy. `deps install calibre` consults only the manifest embedded in the reviewed File2X build. That entry must pin a stable version at least 9.21.0, immutable artifact identity, installer SHA-256, the canonical digest of every installed regular file, signer or package publisher, and either `pinned_artifact` or `verified_package_manifest` evidence. A local `--manifest`, PATH executable, system package, prerelease, older build, stale or revoked receipt, and modified managed payload cannot authorize execution. Before Calibre runs, File2X recomputes the installed-file digest and compares it with the embedded pin. The receipt is kept as tamper-evident evidence: it must carry the SHA-256 of the embedded manifest and the same payload digest. Hashes stored only in `current.json` are not the authority. Calibre is excluded from the no-argument install set. The current built-in entry is the official Calibre 9.21.0 portable installer for Windows amd64, artifact SHA-256 `460a2a71734c3933c033edbec0fe1e164158efe582c79127f4f1a87a452eb6f5`, payload SHA-256 `cf5d199acd2fb606ba164122741ed4011f3e77a1e48671f81aed161b35f1a552`. The recorded certificate fingerprint is Kovid Goyal SHA-256 `fb00bd64af9d346ec285b4de138161048493e5881c422b0f73ebd59f2a6c2be1`. That fingerprint was checked when the pin was reviewed. File2X does not perform an Authenticode or other signature check at install or audit time. No Calibre artifact is currently pinned for other platforms.

The verified portable installer is executed directly, never through a shell, with exactly one transaction destination argument. Its current working directory, temporary state, home, application data, all-users data, and system-drive expansion are redirected into restricted staging directories. Its acquisition-only PATH contains only the Windows System32 directory, the Windows root, and an empty staging directory because the upstream portable installer requires the Windows system path. File2X applies a ten-minute timeout, process-tree termination, a 64 KiB diagnostic-tail limit, and separate bounded download and extraction disk use. Only the exact `Calibre Portable` output directory is copied into managed storage. The extracted tree is rejected if it contains links, reparse points, special files, too many entries, excessive expansion, a missing executable, or multiple matching executables. This is controlled dependency acquisition, not an operating-system sandbox.

## External engines

MuPDF `mutool` provides PDF page probing, PNG or SVG rendering, and generated-PDF validation. Automatic setup installs the platform package and continues to invoke MuPDF as a separate process.

LibreOffice `soffice` provides DOCX, DOC, XLSX, XLS, PPTX, and PPT to PDF. Every conversion uses a temporary `UserInstallation` profile and leaves the normal user profile untouched. File2X does not redistribute LibreOffice.

Calibre `ebook-convert` provides EPUB to PDF only. File2X never invokes its viewer, server, GUI, plugin tools, templates, DRM removal, or arbitrary option interface. MuPDF must also be ready because every generated PDF is validated before publication.

System ImageMagick and LibreOffice discovery checks narrow standard Windows installation locations when the command is absent from `PATH`. LibreOffice discovery also checks Scoop's user-level application directory and the standard system and user application locations on macOS. MuPDF and FFmpeg are discovered through `PATH` or audited File2X-managed directories where applicable.

On macOS, File2X checks whether ImageMagick can render an SVG under its normal security policy. If a local policy denies `INFO` output but permits PNG, a test render to PNG can confirm SVG support. If the `PATH` build cannot render SVG or lacks a PNG encoder, File2X checks for keg-only `imagemagick-full` under the prefix of `brew` on `PATH` and in standard Homebrew locations. Run `file2x deps install imagemagick` to install that formula, which includes librsvg, without changing `PATH`. A timed-out SVG probe can be retried; conversion routes that do not read SVG skip the SVG probe and can still use working raster codecs from the `PATH` build. File2X does not relax the MVG restriction.

## Storage and commands

The default File2X root is the `file2x` directory below the operating system's user configuration directory. `FILE2X_HOME` overrides it, and `file2x deps status` reports the resolved root, managed receipts, audits, engine inventory, and available route count. The engine capability cache lives below the same root, expires after 24 hours, and is invalidated when executable identity changes.

`file2x deps remove <ffmpeg|imagemagick|calibre>` removes only the selected directory below `file2x/managed`; it does not uninstall engines installed by a system package manager. MuPDF and LibreOffice can be installed through `deps install`, but `deps remove` does not uninstall system packages.

Only `deps install` initiates installation-related network activity. Conversion, discovery, status, audit, removal, and doctor do not implement input uploads or remote conversion. The installer either delegates network access to the selected package manager, follows a user-supplied reviewed HTTPS manifest for FFmpeg or ImageMagick, or follows the built-in pinned Calibre artifact on supported platforms. File2X does not embed those engine binaries; package-manager engines and downloaded managed engines remain separate software outside the File2X executable.

## Manifest schema

The JSON schema version is 1:

```json
{
  "schema_version": 1,
  "updated": "2026-07-22",
  "entries": [
    {
      "engine": "ffmpeg",
      "version": "8.1.2",
      "os": "windows",
      "arch": "amd64",
      "url": "https://downloads.example/ffmpeg/8.1.2/ffmpeg.zip",
      "sha256": "64-lowercase-hex-characters",
      "archive": "zip",
      "executables": ["ffmpeg.exe", "ffprobe.exe"],
      "source": "https://downloads.example/ffmpeg/8.1.2",
      "license": "license identifier and notice URL",
      "redirect_hosts": ["approved-cdn.example"],
      "signer": "required for Calibre",
      "verification": "pinned_artifact or verified_package_manifest for Calibre",
      "verification_receipt": "immutable versioned HTTPS evidence or a pinned verification SHA-256",
      "payload_sha256": "required for Calibre; canonical digest of the installed files"
    }
  ]
}
```

The artifact URL and release source must use HTTPS, identify the pinned version, use the same publisher host, and contain no credentials, query, fragment, or mutable `latest` path. Redirects finish only on the publisher host or an explicitly declared redirect host.

A Calibre verification receipt must be an immutable HTTPS evidence URL containing the version, or a pinned `recorded-certificate-sha256:`, `signature-sha256:`, or `manifest-sha256:` digest. `authenticode-sha256:` is rejected. Recording only a verification method or signer name is insufficient, and none of these values means File2X performed a signature check.

The built-in manifest is trusted because it is compiled into a reviewed File2X release. Passing `--manifest` is an explicit choice to trust a local, user-reviewed FFmpeg or ImageMagick manifest. Its receipt and audit remain marked `user_reviewed`; File2X does not present it as repository approval. Calibre rejects local manifests before any download because their publisher claims are not independently authenticated by File2X.

The [Calibre 9.21.0 portable installer](https://download.calibre-ebook.com/9.21.0/calibre-portable-installer-9.21.0.exe) was reviewed on 2026-12-26. The official download and GitHub release matched the pinned SHA-256. The [published SHA-512](https://calibre-ebook.com/signatures/calibre-portable-installer-9.21.0.exe.sha512) matched and the [detached signature](https://calibre-ebook.com/signatures/calibre-portable-installer-9.21.0.exe.sig) verified with Kovid Goyal's key `3CE1780F78DD88DF45194FD706BC317B515ACE7C`. Windows validated the Authenticode signature with the previously recorded certificate. The payload digest covers the 2,091 regular files in the embedded portable archive. These publisher checks are performed during review only.

## Installation transaction

Accepted archives are ZIP and tar.gz. The installer caps downloads at 1 GiB and extraction at 4 GiB or 100,000 entries. It:

1. Validates the manifest and repository review data.
2. Downloads to a staging directory limited to the current user.
3. Checks the final redirect host and verifies the archive SHA-256.
4. Rejects absolute paths, traversal paths, links, special files, and missing declared executables.
5. Hashes every regular file in the extracted payload.
6. Commits the payload into a versioned File2X-owned directory.
7. Writes `current.json` with source, license, archive checksum, manifest trust, executables, and the complete file inventory. A Calibre receipt also stores the embedded manifest hash and the pinned payload digest.
8. Re-audits the installed directory and rolls it back if any blocking check fails.

A blocked managed receipt is omitted from File2X engine search paths, so a tampered managed engine is not selected for conversion.

## Repeat audits

`file2x deps audit [ffmpeg|imagemagick|mupdf|libreoffice|calibre]` and `file2x doctor` report:

- `verified`: the stated check passed
- `warning`: File2X has adverse or incomplete evidence that does not prove corruption
- `blocked`: a managed dependency failed a required trust or integrity check
- `unknown`: File2X lacks enough evidence, commonly for a system-installed engine

The embedded `advisories.json` file is a repository-controlled list of exact reviewed warnings and revocations. Entries match an engine, an exact version or `affected_below` floor, and optionally an exact archive SHA-256. Review data older than 45 days produces a warning. Calibre versions below 9.10.0 are blocked for CVE-2026-53511. Versions below 9.12.0 are also blocked for CVE-2026-73248 and CVE-2026-73249. Versions below 9.14.0 are blocked for the 2026-08-28 PalmDoc, FB2, and Content Server advisories, and versions below 9.15.0 are blocked for GHSA-p6rh-fpfg-37w2. Versions below 9.16.0 are blocked for GHSA-j83h-w5r3-c5gh and GHSA-p6vv-c8p7-3gq5. Versions below 9.17.0 are blocked for GHSA-gr6x-pmw6-7mv2, GHSA-j84x-7j7f-vwx9, GHSA-j37g-5m8g-28gm, GHSA-xw2w-f6fw-hpxf, and GHSA-68wg-qw9g-48j2. Versions below 9.18.0 are blocked for GHSA-jcjq-mph4-hxr5.

The 2026-12-26 review blocks versions below 9.19.0 for the [DjVu decoder advisory](https://github.com/kovidgoyal/calibre/security/advisories/GHSA-v39g-3vvj-2hqx). Versions below 9.21.0 are also blocked for the [EPUB cover](https://github.com/kovidgoyal/calibre/security/advisories/GHSA-gp53-6g94-c8m2), [DOCX linked picture](https://github.com/kovidgoyal/calibre/security/advisories/GHSA-g2xc-xvm8-fvq5) and [Content Server](https://github.com/kovidgoyal/calibre/security/advisories/GHSA-95rp-798f-9c45) advisories. The release workflow must recheck relevant advisories whenever an artifact is added or changed.

This database is not a complete or real-time CVE feed. “No matching repository review entry” is not a claim that no vulnerability exists.

## Recommended minimum versions

File2X does not refuse a system engine solely because of these floors. `file2x doctor` and `file2x deps audit` add a `minimum_recommended` warning when the reported version is below the reviewed floor, or when the version text cannot be compared. A version that meets the floor is recorded as verified for that check only. Provenance of a system package stays `unknown`. ImageMagick and LibreOffice were checked against the publishers' advisories on 2026-11-09. FFmpeg and MuPDF remain the 2026-10-27 review:

| Engine | Minimum | Basis |
| --- | --- | --- |
| ImageMagick | 7.1.2-35 | [GHSA-q66g-3m63-78mh](https://github.com/ImageMagick/ImageMagick/security/advisories/GHSA-q66g-3m63-78mh), [GHSA-xvqp-rcj6-3h2q](https://github.com/ImageMagick/ImageMagick/security/advisories/GHSA-xvqp-rcj6-3h2q), [GHSA-hpjv-7vmp-f58w](https://github.com/ImageMagick/ImageMagick/security/advisories/GHSA-hpjv-7vmp-f58w), and [GHSA-5jwm-r7f4-4m53](https://github.com/ImageMagick/ImageMagick/security/advisories/GHSA-5jwm-r7f4-4m53) were published on 2026-11-01 and are fixed in 7.1.2-35. The [ImageMagick changelog](https://imagemagick.org/changelog/) dates that release 2026-10-31. It includes the 7.1.2-34 fixes. File2X does not bundle ImageMagick, and a version below this floor warns without blocking conversion. |
| LibreOffice | 26.2.6 or 26.8.1 | [CVE-2026-76181](https://www.libreoffice.org/about-us/security/advisories/) is fixed in 26.2.6 on the 26.2 line and in 26.8.1 on the 26.8 line. 26.8.0 compares greater than 26.2.6 and is still unfixed, so doctor warns unless the reported version is at least 26.2.6 on the 26.2 line or at least 26.8.1 on the 26.8 line. Other lines warn. The October 2026 fixes remain covered by these two lines. |
| FFmpeg | 9.0.2 | [FFmpeg 9.0.2 "Lei"](https://ffmpeg.org/download.html) (2026-09-18) is the current stable upstream release. The previous stable branch's latest point release is 8.1.3 (2026-09-21). [USN-8915-1](https://ubuntu.com/security/notices/USN-8915-1) (2026-10-12) patches older Ubuntu packages and does not publish a newer upstream tarball. File2X cannot see a distribution backport, so an updated older package still warns. |
| MuPDF | 1.28.5 | [MuPDF 1.28.5](https://mupdf.com/releases/history) (2026-09-25) is the current upstream release. [CVE-2026-112036](https://www.cve.org/CVERecord?id=CVE-2026-112036) affects MuPDF through 1.28.5. Debian still lists the package as unfixed. The upstream fix is commit `3984925b660afb8a781ddf504021e91be1bc671e`, and no fixed upstream release was published as of 2026-10-27. Versions through 1.28.5 therefore also produce an `unfixed_advisory` warning. |

Calibre is not in this table. Its executable floor remains the managed stable minimum 9.21.0, which blocks older builds instead of warning.

## Maintenance workflow

Before adding or updating a built-in artifact:

1. Confirm publisher identity, exact immutable release URLs, redirect hosts, and independent checksum or signature provenance.
2. Review licensing and redistribution implications for the exact build.
3. Generate and scan an SBOM where the native distribution exposes useful package metadata.
4. Run malware scanning and File2X conversion smoke tests in release CI.
5. Run `govulncheck ./...` for File2X's own Go code.
6. Add any exact block or warning decision to `advisories.json`.
7. For Calibre, record the publisher, a verification receipt that is not presented as a runtime signature check, and the installed payload digest, and confirm the stable version is at least 9.21.0.
8. Review and ship the manifest and advisory database together.

Tools such as npm audit and Socket are useful for npm dependency trees and install-time package-manager protection. They do not directly establish the provenance or integrity of standalone FFmpeg and ImageMagick archives, so File2X does not require npm or Socket at runtime.
