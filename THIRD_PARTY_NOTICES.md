# Third-party notices

File2X source code is licensed under the MIT License. See `LICENSE`.

File2X source code depends on:

- Cobra v1.10.2, Apache License 2.0, https://github.com/spf13/cobra (Copyright 2013-2023 The Cobra Authors)
- pflag v1.0.10, BSD 3-Clause License, https://github.com/spf13/pflag
- mousetrap v1.1.0, Apache License 2.0, https://github.com/inconshreveable/mousetrap (Copyright 2022 Alan Shreve (@inconshreveable))

File2X release binaries are compiled with Go and include portions of the Go runtime and standard library under the Go project license in `LICENSES/Go.txt`.

File2X invokes separately installed software and does not bundle it:

- ImageMagick, https://imagemagick.org/script/license.php
- FFmpeg, https://ffmpeg.org/legal.html
- MuPDF tools, AGPLv3 or commercial license, https://mupdf.com/licensing
- LibreOffice, MPL-2.0 and secondary licenses, https://www.libreoffice.org/about-us/licenses
- Calibre, GPLv3, https://calibre-ebook.com/about#license

The precise license obligations of an engine binary depend on how that binary was built and which optional libraries it contains. Reviewed-manifest installs record their declared source and license. File2X source and release archives do not embed or bundle engine binaries. With no engine name, automatic setup delegates ImageMagick, FFmpeg, MuPDF, and LibreOffice installation to Scoop on Windows, Homebrew on macOS, or a supported native package manager on Linux. On Windows amd64, the explicit `file2x deps install calibre` command downloads the official Calibre portable installer identified by the built-in manifest, verifies its pinned artifact and publisher identity, and installs Calibre into separate File2X-managed storage. Calibre remains third-party software under its own license and is not part of the File2X executable or release archive.
