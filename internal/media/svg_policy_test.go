package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSVGGranularPassiveHyperlinks(t *testing.T) {
	for _, scheme := range []string{"http", "https", "mailto"} {
		for _, allowed := range []string{"", "http", "https", "mailto"} {
			t.Run(scheme+"/"+allowed, func(t *testing.T) {
				target := scheme + "://example.test/link"
				if scheme == "mailto" {
					target = "mailto:reader@example.test"
				}
				policy := OfficeLinkPolicy{AllowHTTP: allowed == "http", AllowHTTPS: allowed == "https", AllowMailto: allowed == "mailto"}
				detection := detectSVGFixture(t, `<svg xmlns="http://www.w3.org/2000/svg"><a href="`+target+`"><text>Link</text></a></svg>`, policy)
				if (len(detection.SecurityRisks) == 0) != (scheme == allowed) {
					t.Fatalf("unexpected permission: %+v", detection)
				}
				if scheme != allowed && !strings.Contains(strings.Join(detection.SecurityRisks, " "), "svg.allow-"+scheme+"-hyperlinks") {
					t.Fatalf("missing precise setting: %+v", detection)
				}
			})
		}
	}
	for _, attribute := range []string{`href`, `xlink:href`} {
		detection := detectSVGFixture(t, `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><a `+attribute+`="HTTPS://example.test/link"/></svg>`, OfficeLinkPolicy{AllowHTTPS: true})
		if len(detection.SecurityRisks) != 0 || !slicesContain(detection.Features, "external_hyperlinks=1") {
			t.Fatalf("canonical anchor rejected: %+v", detection)
		}
	}
}

func TestSVGHyperlinkPermissionsNeverAllowResourcesOrActiveContent(t *testing.T) {
	for _, body := range []string{
		`<image href="https://example.test/image.png"/>`,
		`<use href="https://example.test/image.svg#icon"/>`,
		`<image href="data:image/svg+xml;base64,PHN2Zy8+"/>`,
		`<style>.x { fill: url(https://example.test/x); }</style>`,
		`<style>.x { fill: u<![CDATA[rl(https://example.test/x)]]>; }</style>`,
		`<style>@im/**/port "https://example.test/x";</style>`,
		`<rect style="fill:u\72l(https://example.test/x)"/>`,
		`<script/>`, `<g onclick="run()"/>`,
		`<foreignObject><a xmlns="http://www.w3.org/1999/xhtml" href="https://example.test/x"/></foreignObject>`,
		`<animate attributeName="href" to="https://example.test/x"/>`,
		`<set attributeName="href" to="https://example.test/x"/>`,
		`<a href="https://example.test/x" xml:base="https://example.test/"/>`,
		`<a xmlns="urn:foreign" href="https://example.test/x"/>`,
		`<a xmlns="" href="https://example.test/x"/>`,
		`<a xmlns:bad="urn:bad" bad:href="https://example.test/x"/>`,
		`<a xmlns:xlink="http://www.w3.org/1999/xlink" href="https://example.test/x" xlink:href="https://example.test/y"/>`,
	} {
		t.Run(body, func(t *testing.T) {
			detection := detectSVGFixture(t, `<svg xmlns="http://www.w3.org/2000/svg">`+body+`</svg>`, OfficeLinkPolicy{AllowHTTP: true, AllowHTTPS: true, AllowMailto: true})
			if len(detection.SecurityRisks) == 0 {
				t.Fatalf("unsafe SVG accepted: %s", body)
			}
		})
	}
}

func TestSVGRejectsUnsafePassiveTargetsWithAllSchemesAllowed(t *testing.T) {
	for _, target := range []string{
		"//example.test/x", "file:///secret", "javascript:run()", "data:text/plain,test",
		"https://user:pass@example.test/x", "https://example.test:0/x", "https://example.test/%0dtest",
		"https://example.test/ path", "relative.svg", "mailto:reader@example.test?body=test",
	} {
		t.Run(target, func(t *testing.T) {
			detection := detectSVGFixture(t, `<svg xmlns="http://www.w3.org/2000/svg"><a href="`+target+`"/></svg>`, OfficeLinkPolicy{AllowHTTP: true, AllowHTTPS: true, AllowMailto: true})
			if len(detection.SecurityRisks) == 0 {
				t.Fatalf("unsafe target accepted: %q", target)
			}
		})
	}
}

func TestSVGStructuralAmbiguityFailsClosed(t *testing.T) {
	for _, body := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"/><svg xmlns="http://www.w3.org/2000/svg"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><a href="https://example.test/x" href="https://example.test/y"/></svg>`,
		`<?xml-stylesheet href="https://example.test/style"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<g>", maxEPUBXMLDepth) + strings.Repeat("</g>", maxEPUBXMLDepth) + `</svg>`,
	} {
		path := filepath.Join(t.TempDir(), "ambiguous.svg")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := DetectWithOptions(path, DetectOptions{SVG: OfficeLinkPolicy{AllowHTTPS: true}}); err == nil {
			t.Fatalf("ambiguous structure accepted: %.100s", body)
		}
	}
}

func detectSVGFixture(t *testing.T, body string, policy OfficeLinkPolicy) Detection {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.svg")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	detection, err := DetectWithOptions(path, DetectOptions{SVG: policy})
	if err != nil {
		t.Fatal(err)
	}
	if detection.Format != SVG {
		t.Fatalf("SVG was not detected: %+v", detection)
	}
	return detection
}
