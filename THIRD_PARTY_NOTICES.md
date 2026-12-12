# Third-party notices

File2X source code is licensed under the MIT License. See `LICENSE`.

File2X source code depends on:

- Cobra v1.10.2, Apache License 2.0, https://github.com/spf13/cobra (Copyright 2013-2023 The Cobra Authors)
- pflag v1.0.10, BSD 3-Clause License, https://github.com/spf13/pflag
- mousetrap v1.1.0, Apache License 2.0, https://github.com/inconshreveable/mousetrap (Copyright 2022 Alan Shreve (@inconshreveable))

File2X release binaries are compiled with Go and include portions of the Go runtime and standard library under the Go project license in `LICENSES/Go.txt`.

File2X performs conversions using its own source code and the Go standard library. Cobra, pflag and mousetrap provide the command-line interface. The release executable does not include third-party conversion libraries or conversion executables.

Source-only reference tests may invoke separately installed software, including ImageMagick, FFmpeg, MuPDF, LibreOffice and Calibre. These programs are not shipped with File2X.
