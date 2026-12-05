package media

import (
	"archive/zip"
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func officeRelationships(body string) string {
	return `<Relationships xmlns="` + ooxmlRelationshipsNS + `">` + body + `</Relationships>`
}

func officeLink(kind, target string) string {
	target = strings.ReplaceAll(strings.ReplaceAll(target, "&", "&amp;"), `"`, "&quot;")
	return officeRelationships(`<Relationship Id="rId1" Type="` + kind + `" TargetMode="External" Target="` + target + `"/>`)
}

func officeFixture(t *testing.T, format Format, relationships, content string) string {
	t.Helper()
	filename := filepath.Join(t.TempDir(), "fixture."+string(format))
	main, rel := "word/document.xml", "word/_rels/document.xml.rels"
	if format == XLSX {
		main, rel = "xl/workbook.xml", "xl/_rels/workbook.xml.rels"
	}
	if format == PPTX {
		main, rel = "ppt/presentation.xml", "ppt/_rels/presentation.xml.rels"
	}
	writeZipFixture(t, filename, map[string]string{"[Content_Types].xml": "<Types/>", main: content, rel: relationships})
	return filename
}

func TestOfficeHyperlinkPolicyPerFormatAndScheme(t *testing.T) {
	for _, format := range []Format{DOCX, XLSX, PPTX} {
		for _, typ := range []string{ooxmlHyperlinkType, ooxmlStrictHyperlinkType} {
			for _, scheme := range []string{"http", "https", "mailto"} {
				t.Run(string(format)+"/"+typ+"/"+scheme, func(t *testing.T) {
					target := scheme + "://example.test/guide?view=1&lang=en#part"
					if scheme == "mailto" {
						target = "mailto:person+label@example.test"
					}
					filename := officeFixture(t, format, officeLink(typ, target), "<document/>")
					for _, allow := range []string{"none", "http", "https", "mailto", "all"} {
						p := OfficeLinkPolicy{AllowHTTP: allow == "http" || allow == "all", AllowHTTPS: allow == "https" || allow == "all", AllowMailto: allow == "mailto" || allow == "all"}
						detection, err := DetectWithOptions(filename, DetectOptions{Office: p})
						if err != nil {
							t.Fatal(err)
						}
						wantAllowed := allow == scheme || allow == "all"
						if detection.Format != format || !slices.Contains(detection.Features, "external_links") || (len(detection.SecurityRisks) == 0) != wantAllowed {
							t.Fatalf("allow=%s: %+v", allow, detection)
						}
						if !wantAllowed {
							message := strings.Join(detection.SecurityRisks, " ")
							if !strings.Contains(message, "office.allow-"+scheme+"-hyperlinks") || !strings.Contains(message, "--office-allow-"+scheme+"-hyperlinks") {
								t.Fatalf("missing actionable category: %s", message)
							}
						}
					}
				})
			}
		}
	}
}

func TestOfficeHyperlinkUnsafeTargetsRemainDenied(t *testing.T) {
	for _, target := range []string{
		"file:///C:/secret.txt", `\\server\share\file`, "//example.test/a", "javascript:alert(1)", "data:text/html,test", "ftp://example.test/a", "http:example.test", "https:///missing-host",
		"https://user:secret@example.test/a", "https://example.test\\@evil.test/a", " https://example.test", "https://example.test/space here", "https://example.test/\npath", "https://example.test/%0aevil", "https://example.test/%0Devil", "https://example.test/%5cevil", "https://example.test/%255cevil", "https://example.test/%2f%2fevil", "https://example.test/%", "https://example.test:", "https://example.test:65536", "https://example.test:abc", "https://[not-ip]/a", "https://.example.test", "https://-example.test", "https://exa_mple.test",
		"mailto:person@example.test?subject=hi", "mailto:person@example.test?body=hi", "mailto:person@example.test?attach=file:///secret", "mailto:person@example.test?", "mailto:person@example.test#part", "mailto:person@example.test#", "mailto:person%40example.test", "mailto:person@example.test%0d%0abcc:other@example.test", "mailto:one@example.test,two@example.test", "mailto://person@example.test", "mailto:Person <person@example.test>", "mailto:",
	} {
		t.Run(target, func(t *testing.T) {
			filename := officeFixture(t, DOCX, officeLink(ooxmlHyperlinkType, target), "<document/>")
			detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
			if err == nil && len(detection.SecurityRisks) == 0 {
				t.Fatalf("unsafe target accepted: %q", target)
			}
		})
	}
}

func TestOfficeHyperlinkValidTargets(t *testing.T) {
	for _, target := range []string{"HTTPS://example.test/path", "http://localhost:8080/", "https://127.0.0.1/", "https://[2001:db8::1]:443/path", "https://xn--bcher-kva.example/a%20b", "https://example.test/caf%C3%A9", "mailto:a.b+tag@example.test"} {
		if _, err := validateOfficeHyperlinkTarget(target); err != nil {
			t.Errorf("valid target %q: %v", target, err)
		}
	}
}

func TestOfficeExternalResourcesNeverUseHyperlinkExemption(t *testing.T) {
	for _, kind := range []string{"image", "attachedTemplate", "externalLinkPath", "oleObject", "package", "audio", "video", "worksheet", "styles", "hyperlink/", "Hyperlink"} {
		for _, format := range []Format{DOCX, XLSX, PPTX} {
			t.Run(string(format)+"/"+kind, func(t *testing.T) {
				typ := strings.TrimSuffix(ooxmlHyperlinkType, "hyperlink") + kind
				if kind == "oleObject" {
					// Native Office scanners may intercept OLE ZIP fixtures before
					// the parser opens them, so exercise this relationship in memory.
					_, risks, err := inspectOOXMLRelationships([]byte(officeLink(typ, "https://example.test/resource")), OfficeLinkPolicy{true, true, true})
					if err != nil || !strings.Contains(strings.Join(risks, " "), "external resource relationships") {
						t.Fatalf("resource exemption: %v, %v", risks, err)
					}
					return
				}
				filename := officeFixture(t, format, officeLink(typ, "https://example.test/resource"), "<document/>")
				detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(strings.Join(detection.SecurityRisks, " "), "external resource relationships") {
					t.Fatalf("resource exemption: %+v", detection)
				}
			})
		}
	}
}

func TestOfficeRelationshipsFailClosed(t *testing.T) {
	valid := `<Relationship Id="rId1" Type="` + ooxmlHyperlinkType + `" TargetMode="External" Target="https://example.test"/>`
	cases := map[string]string{
		"no namespace":                        `<Relationships>` + valid + `</Relationships>`,
		"wrong namespace":                     `<Relationships xmlns="urn:fake">` + valid + `</Relationships>`,
		"wrong child namespace":               officeRelationships(`<Relationship xmlns="urn:fake" Id="rId1" Type="` + ooxmlHyperlinkType + `" Target="styles.xml"/>`),
		"non-OPC package namespace":           `<Relationships xmlns="http://purl.oclc.org/ooxml/package/relationships">` + valid + `</Relationships>`,
		"non-OPC child namespace":             officeRelationships(`<Relationship xmlns="http://purl.oclc.org/ooxml/package/relationships" Id="rId1" Type="` + ooxmlStrictHyperlinkType + `" Target="styles.xml"/>`),
		"OPC namespace lookalike":             `<Relationships xmlns="` + ooxmlRelationshipsNS + `/">` + valid + `</Relationships>`,
		"missing id":                          officeRelationships(strings.Replace(valid, ` Id="rId1"`, "", 1)),
		"invalid id":                          officeRelationships(strings.Replace(valid, `Id="rId1"`, `Id="1bad"`, 1)),
		"missing type":                        officeRelationships(strings.Replace(valid, ` Type="`+ooxmlHyperlinkType+`"`, "", 1)),
		"relative type":                       officeRelationships(strings.Replace(valid, ooxmlHyperlinkType, "hyperlink", 1)),
		"type whitespace":                     officeRelationships(strings.Replace(valid, ooxmlHyperlinkType, " "+ooxmlHyperlinkType, 1)),
		"missing target":                      officeRelationships(strings.Replace(valid, ` Target="https://example.test"`, "", 1)),
		"empty target":                        officeRelationships(strings.Replace(valid, "https://example.test", "", 1)),
		"duplicate type":                      officeRelationships(strings.Replace(valid, ` Id=`, ` Type="urn:other" Id=`, 1)),
		"duplicate target":                    officeRelationships(strings.Replace(valid, ` Id=`, ` Target="styles.xml" Id=`, 1)),
		"duplicate mode":                      officeRelationships(strings.Replace(valid, ` Id=`, ` TargetMode="Internal" Id=`, 1)),
		"namespaced mode":                     officeRelationships(strings.Replace(valid, `TargetMode=`, `xmlns:x="urn:fake" x:TargetMode=`, 1)),
		"namespaced type":                     officeRelationships(strings.Replace(valid, `Type=`, `xmlns:x="urn:fake" x:Type=`, 1)),
		"namespaced target":                   officeRelationships(strings.Replace(valid, `Target=`, `xmlns:x="urn:fake" x:Target=`, 1)),
		"wrong mode case":                     officeRelationships(strings.Replace(valid, "External", "eXtErNaL", 1)),
		"mode whitespace":                     officeRelationships(strings.Replace(valid, "External", " External ", 1)),
		"empty mode":                          officeRelationships(strings.Replace(valid, "External", "", 1)),
		"case variant attribute":              officeRelationships(strings.Replace(valid, "TargetMode", "targetmode", 1)),
		"duplicate id across relationships":   officeRelationships(valid + valid),
		"external target implicit internal":   officeRelationships(strings.Replace(valid, ` TargetMode="External"`, "", 1)),
		"external target explicit internal":   officeRelationships(strings.Replace(valid, "External", "Internal", 1)),
		"network path implicit internal":      officeRelationships(strings.Replace(strings.Replace(valid, ` TargetMode="External"`, "", 1), "https://example.test", "//example.test/a", 1)),
		"encoded internal external lookalike": officeRelationships(`<Relationship Id="rId1" Type="urn:image" Target="%2f%2fserver/share"/>`),
		"internal windows path":               officeRelationships(`<Relationship Id="rId1" Type="urn:image" Target="C:/secret.txt"/>`),
		"internal backslash":                  officeRelationships(`<Relationship Id="rId1" Type="urn:image" Target="\\server\share"/>`),
		"xml directive":                       `<!DOCTYPE Relationships>` + officeRelationships(valid),
		"processing instruction":              officeRelationships(`<?load external?>` + valid),
		"nested relationship":                 officeRelationships(strings.TrimSuffix(valid, "/>") + `><nested/></Relationship>`),
	}
	for name, relationships := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := inspectOOXMLRelationships([]byte(relationships), OfficeLinkPolicy{true, true, true}); err == nil {
				t.Fatal("ambiguous relationship accepted")
			}
		})
	}
}

func TestStrictOOXMLDocuments(t *testing.T) {
	for _, format := range []Format{DOCX, XLSX, PPTX} {
		t.Run(string(format), func(t *testing.T) {
			filename := filepath.Join("testdata", "strict", "hyperlink."+string(format))
			archive, err := zip.OpenReader(filename)
			if err != nil {
				t.Fatal(err)
			}
			defer archive.Close()
			relationshipParts := 0
			for _, part := range archive.File {
				if strings.HasPrefix(part.Name, "docProps/thumbnail.") || strings.HasPrefix(part.Name, "ppt/printerSettings/") {
					t.Errorf("fixture contains unused template part %s", part.Name)
				}
				switch part.Name {
				case "[Content_Types].xml", "docProps/core.xml", "docProps/app.xml":
					content, err := readZipEntry(part, maxRelationshipBytes)
					if err != nil {
						t.Fatal(err)
					}
					if part.Name == "[Content_Types].xml" {
						if strings.Contains(string(content), "image/jpeg") || strings.Contains(string(content), "printerSettings") {
							t.Error("fixture declares an unused template content type")
						}
						continue
					}
					var properties struct {
						Creator        string `xml:"creator"`
						LastModifiedBy string `xml:"lastModifiedBy"`
						Company        string `xml:"Company"`
						Manager        string `xml:"Manager"`
					}
					if err := xml.Unmarshal(content, &properties); err != nil {
						t.Fatal(err)
					}
					if part.Name == "docProps/core.xml" && (properties.Creator != "File2x Test Fixture" || properties.LastModifiedBy != "File2x Test Fixture") {
						t.Error("fixture must use synthetic author and last editor metadata")
					}
					if properties.Company != "" || properties.Manager != "" {
						t.Error("fixture contains company or manager metadata")
					}
				}
				if !strings.HasSuffix(part.Name, ".rels") {
					continue
				}
				relationshipParts++
				content, err := readZipEntry(part, maxRelationshipBytes)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(content), `xmlns="`+ooxmlRelationshipsNS+`"`) || strings.Contains(string(content), "http://purl.oclc.org/ooxml/package/relationships") || strings.Contains(string(content), "http://schemas.openxmlformats.org/officeDocument/2006/relationships") {
					t.Fatalf("fixture relationship part %s must use OPC elements and Strict relationship types", part.Name)
				}
				if strings.Contains(string(content), "/thumbnail") || strings.Contains(string(content), "/printerSettings") {
					t.Errorf("fixture relationship part %s references an unused template part", part.Name)
				}
			}
			if relationshipParts < 2 {
				t.Fatal("fixture is missing package or document relationships")
			}
			before, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{AllowHTTPS: true}})
			if err != nil || detection.Format != format || !detection.SignatureMatch || !slices.Contains(detection.Features, "external_links") || len(detection.SecurityRisks) != 0 {
				t.Fatalf("Strict document was rejected: %+v, %v", detection, err)
			}
			denied, err := Detect(filename)
			if err != nil || !strings.Contains(strings.Join(denied.SecurityRisks, " "), "office.allow-https-hyperlinks") {
				t.Fatalf("Strict document bypassed link policy: %+v, %v", denied, err)
			}
			after, err := os.ReadFile(filename)
			if err != nil || string(before) != string(after) {
				t.Fatal("inspection changed the Strict fixture")
			}
		})
	}
}

func TestOfficeNonRelationshipResourceChannelsRemainDenied(t *testing.T) {
	cases := map[string]string{
		"split field":                   `<document><instrText>INCLUDE</instrText><instrText>PICTURE "https://example.test/image"</instrText></document>`,
		"embedded event handler":        `<svg onload="execute()"/>`,
		"embedded remote css":           `<svg><style>.x { fill: url(https://example.test/pixel); }</style></svg>`,
		"embedded escaped css":          `<svg><style>@im\port "https://example.test/style";</style></svg>`,
		"embedded remote css attribute": `<svg><rect fill="url(https://example.test/pixel)"/></svg>`,
		"embedded animated href":        `<svg><animate attributeName="href" values="https://example.test/pixel"/></svg>`,
		"simple field":                  `<document><fldSimple instr='INCLUDEPICTURE "https://example.test/image"'/></document>`,
		"field link":                    `<document><instrText>HYPERLINK "https://example.test"</instrText></document>`,
		"dde field":                     `<document><instrText>DDEAUTO cmd shell</instrText></document>`,
		"external workbook formula":     `<worksheet><c><f>'[remote.xlsx]Sheet1'!A1</f></c></worksheet>`,
		"data formula":                  `<worksheet><c><f>WEBSERVICE("https://example.test")</f></c></worksheet>`,
		"dynamic hyperlink formula":     `<worksheet><c><f>HYPERLINK(A1,B1)</f></c></worksheet>`,
		"defined name external formula": `<workbook><definedNames><definedName>WEBSERVICE(A1)</definedName></definedNames></workbook>`,
		"dde spreadsheet formula":       `<worksheet><c><f>cmd|' /C calc'!A0</f></c></worksheet>`,
		"vml image":                     `<xml><imagedata src="https://example.test/pixel"/></xml>`,
		"relative svg image":            `<svg xmlns="http://www.w3.org/2000/svg"><image href="../../outside.png"/></svg>`,
		"relative vml image":            `<xml xmlns:v="urn:schemas-microsoft-com:vml"><v:imagedata src="relative.png"/></xml>`,
		"external base fragment":        `<svg xmlns="http://www.w3.org/2000/svg" xml:base="https://example.test/image.svg"><use href="#shape"/></svg>`,
		"ppt program action":            `<presentation><hlinkClick action="ppaction://program"/></presentation>`,
		"ppt macro action":              `<presentation><hlinkClick action="ppaction://macro?name=Run"/></presentation>`,
		"ppt ambiguous slide action":    `<presentation><hlinkClick action="ppaction://hlinkshowjump?jump=nextslide&amp;program=run"/></presentation>`,
		"linked object":                 `<document><oleObject/></document>`,
		"external data":                 `<chart><externalData/></chart>`,
		"embedded script":               `<svg><script>alert(1)</script></svg>`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			filename := officeFixture(t, DOCX, officeLink(ooxmlHyperlinkType, "https://example.test"), content)
			detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
			if err != nil {
				t.Fatal(err)
			}
			if len(detection.SecurityRisks) == 0 {
				t.Fatalf("resource/active content accepted: %s", content)
			}
		})
	}
	for _, content := range []string{`<document><instrText> PAGE </instrText></document>`, `<worksheet><c><f>SUM(Table1[Price])</f></c></worksheet>`, `<presentation><hlinkClick action="ppaction://hlinksldjump"/></presentation>`} {
		if risks, err := inspectOfficeContent([]byte(content)); err != nil || len(risks) != 0 {
			t.Fatalf("benign content rejected: %s, %v, %v", content, risks, err)
		}
	}
}

func TestOfficeContentTypeDeclaredXMLAndActiveContent(t *testing.T) {
	for _, declaration := range []string{
		`<Override PartName="/word/content.part" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`,
		`<Default Extension="part" ContentType="application/xml"/>`,
		`<Override PartName="/%77ord/content.part" ContentType="application/xml;charset=utf-8"/>`,
	} {
		filename := filepath.Join(t.TempDir(), "renamed-xml.docx")
		writeZipFixture(t, filename, map[string]string{
			"[Content_Types].xml": "<Types>" + declaration + "</Types>",
			"word/content.part":   `<document><instrText>INCLUDEPICTURE "https://example.test/pixel"</instrText></document>`,
		})
		detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
		if err != nil || len(detection.SecurityRisks) == 0 {
			t.Fatalf("renamed XML resource channel accepted: %+v, %v", detection, err)
		}
	}
	for _, typ := range []string{"application/vnd.ms-office.vbaProject", "application/vnd.ms-excel.sheet.macroEnabled.main+xml", "application/vnd.ms-office.activeX+xml", "application/vnd.openxmlformats-officedocument.oleObject"} {
		risks, err := inspectOfficeContentTypes([]byte(`<Types><Override PartName="/word/content.part" ContentType="`+typ+`"/></Types>`), map[string]bool{}, map[string]bool{})
		if err != nil || len(risks) == 0 {
			t.Fatalf("active content type accepted: %s, %v, %v", typ, risks, err)
		}
	}
	for _, typ := range []string{"vbaProject", "control", "oleObject", "package", "aFChunk"} {
		rels := officeRelationships(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/` + typ + `" Target="content.part"/>`)
		_, risks, err := inspectOOXMLRelationships([]byte(rels), OfficeLinkPolicy{true, true, true})
		if err != nil || len(risks) == 0 {
			t.Fatalf("internal active relationship accepted: %s, %v, %v", typ, risks, err)
		}
	}
}

func TestOfficeDuplicateAndAliasedPartsDenied(t *testing.T) {
	for _, duplicate := range []string{"word/document.xml", "WORD/document.xml", "word/./document.xml", "word/%64ocument.xml", `word\document.xml`} {
		t.Run(duplicate, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "duplicate.docx")
			f, err := os.Create(filename)
			if err != nil {
				t.Fatal(err)
			}
			w := zip.NewWriter(f)
			for _, name := range []string{"[Content_Types].xml", "word/document.xml", duplicate} {
				e, err := w.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = e.Write([]byte("<document/>")); err != nil {
					t.Fatal(err)
				}
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err = DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}}); err == nil {
				t.Fatal("ambiguous package accepted")
			}
		})
	}
}

func TestOfficeContentInspectionBoundedAndStrict(t *testing.T) {
	for name, content := range map[string]string{
		"oversize":   "<document>" + strings.Repeat(" ", maxOfficeXMLBytes) + "</document>",
		"depth":      strings.Repeat("<n>", maxOfficeXMLDepth+1) + strings.Repeat("</n>", maxOfficeXMLDepth+1),
		"tokens":     "<document>" + strings.Repeat("<!--x-->", maxOfficeXMLTokens) + "</document>",
		"doctype":    `<!DOCTYPE document><document/>`,
		"mismatched": `<document><n></document>`,
	} {
		t.Run(name, func(t *testing.T) {
			filename := officeFixture(t, DOCX, officeRelationships(""), content)
			if _, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}}); err == nil {
				t.Fatal("uninspectable XML accepted")
			}
		})
	}
}

func TestLegacyOfficeLinkPermissionsDoNotApply(t *testing.T) {
	for _, stream := range []string{"WordDocument", "Workbook", "PowerPoint Document"} {
		// Directory-level detection deliberately stays strict for legacy binary
		// containers; their link markers cannot be classified as passive OOXML.
		filename := filepath.Join(t.TempDir(), "legacy.bin")
		writeCompoundFixture(t, filename, stream+" LinkInfo")
		detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
		if err != nil || !strings.Contains(strings.Join(detection.SecurityRisks, " "), "apply only to OOXML") {
			t.Fatalf("legacy strict boundary missing: %+v, %v", detection, err)
		}
	}
}

func TestOfficeExternalHyperlinkConsumersArePassive(t *testing.T) {
	for _, strict := range []bool{false, true} {
		relNS := "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
		wordNS := "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
		sheetNS := "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
		drawingNS := "http://schemas.openxmlformats.org/drawingml/2006/main"
		typ := ooxmlHyperlinkType
		if strict {
			relNS = "http://purl.oclc.org/ooxml/officeDocument/relationships"
			wordNS = "http://purl.oclc.org/ooxml/wordprocessingml/main"
			sheetNS = "http://purl.oclc.org/ooxml/spreadsheetml/main"
			drawingNS = "http://purl.oclc.org/ooxml/drawingml/main"
			typ = ooxmlStrictHyperlinkType
		}
		for _, format := range []Format{DOCX, XLSX, PPTX} {
			prefix := `<root xmlns:r="` + relNS + `" xmlns:w="` + wordNS + `" xmlns:s="` + sheetNS + `" xmlns:a="` + drawingNS + `" xmlns:v="urn:schemas-microsoft-com:vml" xmlns:fake="urn:fake">`
			for _, element := range []string{`<w:hyperlink r:id="rId1"/>`, `<s:hyperlink r:id="rId1"/>`, `<a:hlinkClick r:id="rId1"/>`, `<a:hlinkMouseOver r:id="rId1"/>`} {
				filename := officeFixture(t, format, officeLink(typ, "https://example.test"), prefix+element+`</root>`)
				detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
				if err != nil || len(detection.SecurityRisks) != 0 {
					t.Fatalf("passive %s consumer %s: %+v, %v", format, element, detection, err)
				}
			}
			for _, element := range []string{
				`<a:blip r:link="rId1"/>`, `<a:blip r:embed="rId1"/>`, `<v:imagedata r:id="rId1"/>`, `<w:attachedTemplate r:id="rId1"/>`,
				`<fake:hyperlink r:id="rId1"/>`, `<hyperlink r:id="rId1"/>`, `<a:hlinkHover r:id="rId1"/>`, `<a:HlinkClick r:id="rId1"/>`,
				`<w:hyperlink r:link="rId1"/>`, `<w:hyperlink fake:id="rId1"/>`, `<w:hyperlink id="rId1"/>`, `<w:hyperlink r:id=" rId1 "/>`,
				`<w:hyperlink r:id="rId1"/><a:blip r:link="rId1"/>`,
			} {
				filename := officeFixture(t, format, officeLink(typ, "https://example.test"), prefix+element+`</root>`)
				detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(strings.Join(detection.SecurityRisks, " "), "relationship IDs must be used only") {
					t.Fatalf("non-passive %s consumer accepted: %s, %+v", format, element, detection)
				}
			}
		}
	}
}

func TestOfficeExternalHyperlinkIDsAreScopedToOwner(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "scoped.docx")
	writeZipFixture(t, filename, map[string]string{
		"[Content_Types].xml":          `<Types/>`,
		"word/document.xml":            `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:hyperlink r:id="rId1"/></w:document>`,
		"word/_rels/document.xml.rels": officeLink(ooxmlHyperlinkType, "https://example.test"),
		"word/header1.xml":             `<root xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><a:blip r:link="rId1"/></root>`,
		"word/_rels/header1.xml.rels":  officeRelationships(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image.png"/>`),
	})
	detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
	if err != nil || len(detection.SecurityRisks) != 0 {
		t.Fatalf("IDs from another owner were conflated: %+v, %v", detection, err)
	}
}

func TestOfficeExternalHyperlinksNeedInspectableOwner(t *testing.T) {
	for _, relPart := range []string{"_rels/.rels", "word/_rels/missing.xml.rels", "word/_rels/document.bin.rels", "word/nonstandard.rels"} {
		filename := filepath.Join(t.TempDir(), "owner.docx")
		writeZipFixture(t, filename, map[string]string{
			"[Content_Types].xml": `<Types/>`, "word/document.xml": `<document/>`, "word/document.bin": "not XML", relPart: officeLink(ooxmlHyperlinkType, "https://example.test"),
		})
		detection, err := DetectWithOptions(filename, DetectOptions{Office: OfficeLinkPolicy{true, true, true}})
		if err != nil || len(detection.SecurityRisks) == 0 {
			t.Fatalf("uninspectable owner accepted for %s: %+v, %v", relPart, detection, err)
		}
	}
}

func TestOfficeContentTypeAliasesRejectedBeforeSecondRead(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "aliases.zip")
	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for i, name := range []string{"[Content_Types].xml", "[content_types].XML"} {
		e, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		content := `<Types/>`
		if i == 1 {
			content = strings.Repeat("x", maxRelationshipBytes+1)
		}
		if _, err = e.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = Detect(filename); err == nil || !strings.Contains(err.Error(), "duplicate or case-aliased content types") {
		t.Fatalf("second alias was inspected instead of rejected: %v", err)
	}
}
