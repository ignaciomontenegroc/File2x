package nativedoc

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

func expectPDF(t *testing.T, data []byte, want ...string) {
	t.Helper()
	for _, s := range want {
		if !bytes.Contains(data, []byte(s)) {
			t.Errorf("missing PDF instruction %q", s)
		}
	}
}

func TestWordParagraphStylesAndMargins(t *testing.T) {
	parts := word(`<p><pPr><pStyle val="Intro"/><ind firstLine="180"/></pPr><r><t>Opening</t><br/><t>Continuation</t><br type="page"/><t>Next</t></r></p>
 <sectPr><headerReference type="default" id="h"/><footerReference type="default" id="f"/></sectPr>`)
	parts["word/styles.xml"] = `<styles><style styleId="Parent" type="paragraph"><pPr><ind left="360"/><spacing before="120" line="480"/></pPr><rPr><sz val="28"/><b/></rPr></style><style type="paragraph" styleId="Intro"><basedOn val="Parent"/><rPr><i/><color val="FF0000"/></rPr></style></styles>`
	parts["word/_rels/document.xml.rels"] = `<Relationships><Relationship Id="h" Type="header" Target="header1.xml"/><Relationship Id="f" Type="footer" Target="footer1.xml"/></Relationships>`
	parts["word/header1.xml"] = `<hdr><p><r><t>Company</t></r></p></hdr>`
	parts["word/footer1.xml"] = `<ftr><p><pPr><jc val="right"/></pPr><r><t>Private</t></r></p></ftr>`
	data := render(t, archive(t, media.DOCX, parts), media.DOCX, 2)
	expectPDF(t, data, "/F3 140 Tf 1.0000 0.0000 0.0000 rg 990 7000 Td (Opening)", "900 6636 Td (Continuation)", "900 7060 Td (Next)", "720 7450 Td (Company)", " 393 Td (Private)")
	for _, word := range []string{"(Company)", "(Private)"} {
		if bytes.Count(data, []byte(word)) != 2 {
			t.Errorf("did not repeat %s", word)
		}
	}
}

func TestWordTableGrid(t *testing.T) {
	parts := word(`<tbl><tblPr><tblW type="dxa" w="4000"/><jc val="center"/></tblPr><tblGrid><gridCol w="1000"/><gridCol w="3000"/></tblGrid>
 <tr><trPr><trHeight val="600"/></trPr><tc><tcPr><shd fill="FF0000"/><vAlign val="bottom"/></tcPr><p><r><t>Qty</t></r></p></tc><tc><p><r><t>Description</t></r></p></tc></tr>
 <tr><tc><tcPr><gridSpan val="2"/></tcPr><p><pPr><jc val="center"/></pPr><r><t>Total</t></r></p></tc></tr></tbl>`)
	data := render(t, archive(t, media.DOCX, parts), media.DOCX, 1)
	expectPDF(t, data, "2060 6900 500 300 re f", "2560 6900 1500 300 re f", "1.0000 0.0000 0.0000 rg 2064 6904 492 292 re f", "2080 6953 Td (Qty)", "2580 7070 Td (Description)", "2060 6717 2000 183 re f", "(Total)")
}

func TestSpreadsheetStyleGeometryAndFormats(t *testing.T) {
	parts := workbookParts("")
	parts["xl/worksheets/sheet1.xml"] = `<worksheet><sheetFormatPr defaultColWidth="16"/><cols><col min="1" max="1" width="24.5" style="1"/></cols><sheetData><row ht="30.5"><c r="A1"><v>-1234.5</v></c><c r="B1" s="2"><v>45292</v></c></row><row customFormat="1" s="3"><c><v>0.12345</v></c><c s="4"><v>12345.678</v></c></row></sheetData></worksheet>`
	parts["xl/styles.xml"] = `<styleSheet>
 <numFmts><numFmt numFmtId="164" formatCode="&quot;USD &quot;#,##0.00;[Red](&quot;USD &quot;#,##0.00)"/><numFmt numFmtId="165" formatCode="yyyy-mm-dd"/><numFmt numFmtId="166" formatCode="0.0##%"/></numFmts>
 <fonts><font/><font><b/><sz val="12.5"/></font></fonts><fills><fill/><fill><patternFill patternType="solid"><fgColor theme="4"/></patternFill></fill></fills>
 <borders><border/><border><bottom style="thick"><color rgb="FF00FF00"/></bottom></border></borders>
 <cellXfs><xf/><xf fontId="1" fillId="1" borderId="1" numFmtId="164"><alignment horizontal="left" vertical="top"/></xf><xf numFmtId="165"/><xf numFmtId="166"/><xf numFmtId="4"/></cellXfs></styleSheet>`
	parts["xl/theme/theme1.xml"] = `<theme><themeElements><clrScheme><accent1><srgbClr val="0000FF"/></accent1></clrScheme></themeElements></theme>`
	data := render(t, archive(t, media.XLSX, parts), media.XLSX, 1)
	expectPDF(t, data, "300 7053 1286 305 re f", "1586 7053 840 305 re f", "0.0000 0.0000 1.0000 rg 304 7057 1278 297 re f", "0.0000 1.0000 0.0000 rg 300 7053 1286 20 re f", `/F1 125 Tf 1.0000 0.0000 0.0000 rg 320 7213 Td (\(USD 1,234.50\))`, "(2024-01-01)", "(12.345%)", "(12,345.68)")
}

func slideParts(shapes string) map[string]string {
	return map[string]string{
		"ppt/presentation.xml":            `<presentation><sldIdLst><sldId id="a"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels": `<Relationships><Relationship Id="a" Type="slide" Target="slides/one.xml"/></Relationships>`,
		"ppt/slides/one.xml":              `<sld><cSld><spTree>` + shapes + `</spTree></cSld></sld>`,
	}
}

func TestGroupedSlideAndStyledRuns(t *testing.T) {
	parts := slideParts(`<grpSp><grpSpPr><xfrm><off x="914400" y="914400"/><ext cx="3657600" cy="1828800"/><chOff x="1000" y="500"/><chExt cx="1828800" cy="914400"/></xfrm></grpSpPr>
 <sp><spPr><xfrm><off x="1000" y="500"/><ext cx="1828800" cy="914400"/></xfrm><solidFill><schemeClr val="accent1"/></solidFill></spPr>
 <txBody><bodyPr lIns="127000" tIns="63500"/><lstStyle><lvl1pPr><defRPr sz="1600" b="1"><solidFill><schemeClr val="lt1"/></solidFill></defRPr></lvl1pPr></lstStyle>
 <p><r><t>Label</t></r><r><rPr b="0" i="1" u="sng"><solidFill><srgbClr val="FFFF00"/></solidFill></rPr><t>Detail</t></r></p></txBody></sp></grpSp>`)
	parts["ppt/theme/theme1.xml"] = `<theme><themeElements><clrScheme><accent1><srgbClr val="FF0000"/></accent1></clrScheme></themeElements></theme>`
	data := render(t, archive(t, media.PPTX, parts), media.PPTX, 1)
	expectPDF(t, data, "1.0000 0.0000 0.0000 rg 720 3240 2880 1440 re f", "/F1 160 Tf 1.0000 1.0000 1.0000 rg 820 4470 Td (Label)", "/F2 160 Tf 1.0000 1.0000 0.0000 rg", "(Detail)")
}

func TestRejectUnsupportedOfficeLayouts(t *testing.T) {
	badFormat := workbookParts(`<c><v>0.125</v></c>`)
	badFormat["xl/styles.xml"] = `<styleSheet><numFmts><numFmt numFmtId="164" formatCode="# ?/?"/></numFmts><cellXfs><xf numFmtId="164"/></cellXfs></styleSheet>`
	cyclic := word(`<p><r><t>Hi</t></r></p>`)
	cyclic["word/styles.xml"] = `<styles><style styleId="A"><basedOn val="A"/></style></styles>`
	for _, tc := range []struct {
		f     media.Format
		parts map[string]string
		want  string
	}{
		{media.DOCX, cyclic, "inheritance"},
		{media.DOCX, word(`<tbl><tblGrid><gridCol w="2000"/></tblGrid><tr><tc><tcPr><gridSpan val="2"/></tcPr><p><r><t>Too wide</t></r></p></tc></tr></tbl>`), "span"},
		{media.XLSX, badFormat, "number format"},
		{media.PPTX, slideParts(`<grpSp><grpSpPr><xfrm><ext cx="914400" cy="914400"/></xfrm></grpSpPr><sp/></grpSp>`), "group bounds"},
	} {
		path := filepath.Join(t.TempDir(), "existing.pdf")
		if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		err := Write(t.Context(), archive(t, tc.f, tc.parts), path, tc.f)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q, got %v", tc.want, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
			t.Errorf("changed output on %s rejection", tc.f)
		}
	}
}

func TestSpreadsheetDisplayRounding(t *testing.T) {
	wb := workbook{formats: map[int]string{164: "00000", 165: "dd/mm/yyyy", 166: "0.0%"}}
	for _, tc := range []struct {
		id    int
		value float64
		want  string
	}{
		{1, -2.5, "-3"}, {2, 2.675, "2.68"}, {4, 999.995, "1,000.00"}, {164, 123, "00123"}, {165, 61, "01/03/1900"}, {166, 0.0125, "1.3%"},
	} {
		got, err := wb.number(&style{}, tc.id, "", tc.value)
		if err != nil || got != tc.want {
			t.Errorf("%v format %d gave %q, %v, want %q", tc.value, tc.id, got, err, tc.want)
		}
	}
	wb.date1904 = true
	if got, err := wb.number(&style{}, 165, "", 0); err != nil || got != "01/01/1904" {
		t.Errorf("1904 date system: %q, %v", got, err)
	}
}
