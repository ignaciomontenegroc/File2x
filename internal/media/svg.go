package media

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
)

const svgNamespace = "http://www.w3.org/2000/svg"
const xlinkNamespace = "http://www.w3.org/1999/xlink"
const c2paNamespace = "http://c2pa.org/manifest"
const C2PAManifest = "c2pa_manifest"

func inspectSVG(path string) ([]string, []string, error) {
	return inspectSVGWithOptions(path, nil)
}

// inspectSVGWithOptions inspects the entire bounded input. Allowing a passive
// anchor never permits resource loading or executable content.
func inspectSVGWithOptions(path string, policy *OfficeLinkPolicy) ([]string, []string, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("SVG input must be a regular file")
	}
	if before.Size() > maxSVGInputBytes || before.Size() > maxSVGInspectionBytes {
		return nil, nil, fmt.Errorf("SVG exceeds the %d-byte complete inspection limit", maxSVGInspectionBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, nil, fmt.Errorf("SVG input changed before inspection")
	}
	content, err := io.ReadAll(io.LimitReader(file, maxSVGInspectionBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(content) > maxSVGInspectionBytes || int64(len(content)) != before.Size() {
		return nil, nil, fmt.Errorf("SVG changed or exceeded the complete inspection limit")
	}
	features, risks := []string{}, []string{}
	addRisk := func(feature, message string) {
		features = appendUnique(features, feature)
		risks = appendUnique(risks, message)
	}
	styleDepth, hyperlinks := 0, 0
	var styleContent strings.Builder
	var rootMetadata, inManifest, seenManifest bool
	var manifest strings.Builder
	err = scanBoundedXMLWithText(content, maxEPUBXMLDepth, maxSVGInspectionBytes,
		func(start xml.StartElement, depth int) error {
			name := strings.ToLower(start.Name.Local)
			// Only the literal, non-rendering SVG metadata/manifest location is
			// allowed. Never exempt its descendants from normal security checks.
			if depth == 2 {
				rootMetadata = start.Name == (xml.Name{Space: svgNamespace, Local: "metadata"})
			}
			if depth <= 3 {
				inManifest = depth == 3 && rootMetadata && start.Name == (xml.Name{Space: c2paNamespace, Local: "manifest"})
			}
			if inManifest {
				if depth != 3 || seenManifest {
					addRisk("ambiguous_content", "SVG Content Credentials must be a single text-only manifest")
				}
				seenManifest = true
				for _, attr := range start.Attr {
					if attr.Name.Space != "xmlns" && !(attr.Name.Space == "" && attr.Name.Local == "xmlns") {
						addRisk("ambiguous_content", "SVG Content Credentials must not contain manifest attributes")
					}
				}
			}
			if styleDepth > 0 && depth > styleDepth {
				addRisk("ambiguous_content", "SVG stylesheet child elements are not accepted")
			}
			if depth <= styleDepth {
				styleDepth = 0
			}
			if depth == 1 && (start.Name.Local != "svg" || start.Name.Space != svgNamespace) {
				addRisk("ambiguous_content", "SVG root must use the SVG namespace")
			}
			switch name {
			case "script", "handler", "foreignobject", "animate", "animatemotion", "animatetransform", "animatecolor", "set", "discard":
				addRisk("executable_content", "SVG executable script, foreign content, and animation elements are not accepted")
			}
			if start.Name.Space != svgNamespace && !(inManifest && depth == 3) {
				addRisk("ambiguous_content", "SVG foreign or unqualified element namespaces are not accepted")
			}
			if name == "style" {
				styleDepth = depth
				styleContent.WriteByte(';')
			}
			hrefCount := 0
			for _, attr := range start.Attr {
				if strings.EqualFold(attr.Name.Local, "href") {
					hrefCount++
				}
			}
			if hrefCount > 1 {
				addRisk("ambiguous_content", "SVG multiple href attributes on one element are not accepted")
			}
			for _, attr := range start.Attr {
				attrName := strings.ToLower(attr.Name.Local)
				if strings.HasPrefix(attrName, "on") || attrName == "base" || attrName == "srcdoc" {
					addRisk("executable_content", "SVG event handlers, base overrides, and active attributes are not accepted")
				}
				if attrName == "href" || attrName == "src" {
					passiveAnchor := start.Name.Local == "a" && start.Name.Space == svgNamespace &&
						attr.Name.Local == "href" && (attr.Name.Space == "" || attr.Name.Space == xlinkNamespace) && hrefCount == 1
					if validSVGFragment(attr.Value) {
						if attr.Name.Space != "" && attr.Name.Space != xlinkNamespace {
							addRisk("ambiguous_content", "SVG reference attribute has an unsupported namespace")
						}
						continue
					}
					if passiveAnchor {
						scheme, targetErr := validateOfficeHyperlinkTarget(attr.Value)
						if targetErr != nil {
							addRisk("unsafe_hyperlinks", fmt.Sprintf("SVG unsafe passive hyperlink: %v", targetErr))
							continue
						}
						allowed := policy != nil && (scheme == "http" && policy.AllowHTTP || scheme == "https" && policy.AllowHTTPS || scheme == "mailto" && policy.AllowMailto)
						if !allowed {
							addRisk("external_hyperlinks", fmt.Sprintf("SVG denied passive %s hyperlink; enable svg.allow-%s-hyperlinks or --svg-allow-%s-hyperlinks", scheme, scheme, scheme))
						} else {
							hyperlinks++
						}
					} else if attr.Value != "" {
						addRisk("external_resources", "SVG external rendering resources and non-passive references are not accepted")
					}
				}
				if attrName != "href" && attrName != "src" && svgUnsafeCSS(attr.Value) {
					addRisk("external_resources", "SVG external resources, CSS imports, and executable CSS are not accepted")
				}
			}
			return nil
		},
		func(text string, depth int) error {
			if inManifest && depth == 3 {
				for i := range len(text) {
					switch text[i] {
					case ' ', '\t', '\r', '\n':
					default:
						manifest.WriteByte(text[i])
					}
				}
			}
			if styleDepth > 0 && depth >= styleDepth {
				styleContent.WriteString(text)
			}
			return nil
		},
		func(_ string, _ int) error {
			addRisk("xml_entities", "SVG document types and entities are not accepted")
			return nil
		})
	if err != nil {
		return nil, nil, fmt.Errorf("invalid SVG XML: %s", strings.ReplaceAll(err.Error(), "EPUB", "SVG"))
	}
	if seenManifest {
		// Check the encoding, without interpreting or trusting the credentials.
		reader := base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(manifest.String()))
		if n, err := io.Copy(io.Discard, reader); err != nil || n == 0 {
			addRisk("ambiguous_content", "SVG Content Credentials must contain Base64 data")
		} else {
			features = appendUnique(features, C2PAManifest)
		}
	}
	if svgUnsafeCSS(styleContent.String()) {
		addRisk("external_resources", "SVG external resources, CSS imports, and executable CSS are not accepted")
	}
	if hyperlinks > 0 {
		features = append(features, fmt.Sprintf("external_hyperlinks=%d", hyperlinks))
	}
	return features, risks, nil
}

func validSVGFragment(value string) bool {
	return strings.HasPrefix(value, "#") && !containsURLControl(value) && !containsURLWhitespace(value) && !strings.ContainsAny(value, "\\%")
}

func svgUnsafeCSS(css string) bool {
	cleaned, err := stripCSSComments(css)
	if err != nil || strings.Contains(cleaned, "\\") {
		return true
	}
	compact := strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, cleaned))
	for _, token := range []string{"@import", "expression(", "javascript:", "behavior:", "-moz-binding:"} {
		if strings.Contains(compact, token) {
			return true
		}
	}
	for {
		index := strings.Index(compact, "url(")
		if index < 0 {
			return false
		}
		compact = compact[index+4:]
		end := strings.IndexByte(compact, ')')
		if end < 0 || !validSVGFragment(strings.Trim(compact[:end], "\"'")) {
			return true
		}
		compact = compact[end+1:]
	}
}
