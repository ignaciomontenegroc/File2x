# Strict Office hyperlink fixtures

These complete DOCX, XLSX and PPTX packages each contain visible text linking to
`https://example.test/strict`. Their relationship types and document markup use
the ISO Strict namespace URIs. Package relationship elements retain the single
OPC namespace `http://schemas.openxmlformats.org/package/2006/relationships`.
Core document metadata uses the synthetic author and last editor
`File2x Test Fixture`.

`generate.py` creates the packages with python-docx, openpyxl and python-pptx,
then substitutes the Strict document namespace and relationship type URIs. The script
sets fixed metadata and ZIP timestamps. It omits the default template
thumbnails and PowerPoint printer settings, including their package references.
These Python packages are needed only to regenerate the committed fixtures;
Go tests read the files directly.

The deterministic tests inspect all three packages and exercise the settings,
CLI planning and conversion paths with an engine substitute. The opt-in
`TestLiveStrictOfficeHyperlinks` test also converts each package to PDF through
LibreOffice and checks its link, text, author metadata and source preservation.
