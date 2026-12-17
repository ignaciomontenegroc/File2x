# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

## 1.0.0 - 2026-12-17

### Security

- Require Go 1.27.4, the 2026-11-10 security release that fixes standard library and toolchain vulnerabilities (#20).
- Pin sigstore/cosign-installer to v4.1.3, which installs Cosign v3.1.4 by default.
- Pin Calibre 9.18.0 for GHSA-jcjq-mph4-hxr5, raise the ImageMagick doctor floor to 7.1.2-35, and warn for LibreOffice unless it is 26.2.6 or newer on the 26.2 line or 26.8.1 or newer on the 26.8 line.
- Harden File2X from security audit findings (#5).
- Refresh the toolchain, actions, and Calibre pin (#14).
- Restrict FFmpeg and ffprobe to the file protocol and a demuxer chosen from the detected signature.
- Warn in `file2x doctor` when ImageMagick, LibreOffice, FFmpeg, or MuPDF is older than the reviewed minimum.
- Cap FFmpeg and LibreOffice conversion disk use.
- Re-check managed Calibre against the manifest embedded in File2X, and bind the receipt to that manifest and payload digest.
- Stop presenting the stored Calibre publisher pin as an Authenticode or official-signature check.
- Cap MuPDF output at 1 GiB and reject raster sizes above 8192 pixels on a side or 32 million pixels.
- Inspect every accepted SVG byte, using one 64 MiB limit for acceptance and inspection.
- Create Windows temporary and cache directories with an owner-only ACL.

### Added

- Add a self-update command for File2X (#6).
- Document self-update behavior and the security contract (#7).
- Expose the File2X public version 1.0 (#9).
- Add Dependabot configuration, this changelog, and a root security policy.
- Add a gitleaks job and stop CI checkouts from persisting credentials.
- Add MP4 to MP3 and MOV to MP3 audio extraction through the restricted FFmpeg demuxer (#12).
- Add MP4 to WAV and MOV to WAV audio extraction through FFmpeg.
- Add per-format hyperlink permissions for Office, EPUB, and SVG, with a loopback-only `file2x settings` page and `file2x config set` (#13).

### Changed

- Allow passive EPUB accessibility metadata links (#8).
- Harden open-source release readiness (#10, #11).

### Fixed

- Preserve transparent backgrounds when converting SVG to PNG.
- Detect Homebrew's `imagemagick-full` for SVG conversion on macOS without relaxing ImageMagick security restrictions.
- Report `development_build` from `file2x update --check` on source, prerelease and dirty builds instead of failing, and explain how to update a build made from source when `file2x update` refuses one.

## 0.1.0 - 2026-08-02 (pre-public)

This historical release is not distributed in the public repository. Change numbers in this log refer to the earlier development history.

### Added

- Add secure EPUB conversion and accelerate core routes (#1).
- Add realistic conversion completion estimates (#2).
- Add deterministic and live verification suites (#3).
- Prepare the File2X v0.1.0 release (#4).
