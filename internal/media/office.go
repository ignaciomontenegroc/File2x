package media

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PassiveLinkPolicy controls HTTP, HTTPS, and address-only mailto hyperlinks.
// The zero value denies every external hyperlink. Format-specific preflights
// restrict exemptions to passive links and keep resource/active content denied.
type PassiveLinkPolicy struct {
	AllowHTTP   bool `json:"allow_http"`
	AllowHTTPS  bool `json:"allow_https"`
	AllowMailto bool `json:"allow_mailto"`
}

// OfficeLinkPolicy names the shared passive link policy for Office callers.
type OfficeLinkPolicy = PassiveLinkPolicy

const (
	ooxmlRelationshipsNS     = "http://schemas.openxmlformats.org/package/2006/relationships"
	ooxmlHyperlinkType       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink"
	ooxmlStrictHyperlinkType = "http://purl.oclc.org/ooxml/officeDocument/relationships/hyperlink"
	maxOfficeXMLBytes        = 16 << 20
	maxOfficeXMLTotalBytes   = 64 << 20
	maxOfficeXMLTokens       = 1_000_000
	maxOfficeXMLDepth        = 256
)

func detectOOXML(filename string, policy OfficeLinkPolicy) (Format, []string, []string, error) {
	reader, err := zip.OpenReader(filename)
	if err != nil {
		return "", nil, nil, fmt.Errorf("invalid ZIP/OOXML container: %w", err)
	}
	defer reader.Close()
	if len(reader.File) > maxOOXMLEntries {
		return "", nil, nil, fmt.Errorf("OOXML container has too many entries: %d", len(reader.File))
	}
	var total, inspected uint64
	hasContentTypes, hasWord, hasXL, hasPPT := false, false, false, false
	features, risks := []string{}, []string{}
	xmlParts, xmlExtensions := map[string]bool{}, map[string]bool{}
	contentTypesSeen := false
	for _, entry := range reader.File {
		if !strings.EqualFold(entry.Name, "[Content_Types].xml") {
			continue
		}
		if contentTypesSeen {
			return "", nil, nil, fmt.Errorf("OOXML container has duplicate or case-aliased content types")
		}
		contentTypesSeen = true
		content, readErr := readZipEntry(entry, maxRelationshipBytes)
		if readErr != nil {
			return "", nil, nil, fmt.Errorf("cannot inspect OOXML content types: %w", readErr)
		}
		typeRisks, inspectErr := inspectOfficeContentTypes(content, xmlParts, xmlExtensions)
		if inspectErr != nil {
			return "", nil, nil, fmt.Errorf("invalid OOXML content types: %w", inspectErr)
		}
		for _, risk := range typeRisks {
			features = appendUnique(features, "executable_content")
			risks = appendUnique(risks, risk)
		}
	}
	seen := map[string]bool{}
	// Inspect relationships before their owner XML, independently of ZIP order.
	// Retain bounded IDs rather than complete XML parts or every XML attribute.
	orderedEntries := make([]*zip.File, 0, len(reader.File))
	for _, entry := range reader.File {
		if strings.HasSuffix(strings.ToLower(entry.Name), ".rels") {
			orderedEntries = append(orderedEntries, entry)
		}
	}
	for _, entry := range reader.File {
		if !strings.HasSuffix(strings.ToLower(entry.Name), ".rels") {
			orderedEntries = append(orderedEntries, entry)
		}
	}
	externalHyperlinks := map[string]map[string]bool{}
	for _, entry := range orderedEntries {
		name := strings.ToLower(entry.Name)
		// Package part aliases make the consumer's selected content ambiguous.
		if strings.ContainsAny(name, "\\%:") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") || strings.Contains(name, "/./") || strings.HasPrefix(name, "./") || strings.Contains(name, "//") || path.Clean(strings.TrimSuffix(name, "/")) != strings.TrimSuffix(name, "/") {
			return "", nil, nil, fmt.Errorf("OOXML entry %q has an unsafe or ambiguous path", entry.Name)
		}
		if seen[name] {
			return "", nil, nil, fmt.Errorf("OOXML container has duplicate or case-aliased part %q", entry.Name)
		}
		seen[name] = true
		if entry.UncompressedSize64 > maxOOXMLExpandedBytes-total {
			return "", nil, nil, fmt.Errorf("OOXML declared expanded size exceeds %d bytes", maxOOXMLExpandedBytes)
		}
		total += entry.UncompressedSize64
		if entry.CompressedSize64 > 0 && entry.UncompressedSize64 > 64<<20 && entry.UncompressedSize64/entry.CompressedSize64 > 1000 {
			return "", nil, nil, fmt.Errorf("OOXML entry %q has an unsafe compression ratio", entry.Name)
		}
		switch {
		case name == "[content_types].xml":
			hasContentTypes = true
		case strings.HasPrefix(name, "word/"):
			hasWord = true
		case strings.HasPrefix(name, "xl/"):
			hasXL = true
		case strings.HasPrefix(name, "ppt/"):
			hasPPT = true
		}
		if strings.HasSuffix(name, "vbaproject.bin") || strings.Contains(name, "/macros/") || strings.Contains(name, "/macrosheets/") {
			features = appendUnique(features, "macros")
			risks = appendUnique(risks, "embedded macros are not accepted")
		}
		if strings.Contains(name, "/externallinks/") || strings.Contains(name, "/querytables/") || strings.HasSuffix(name, "/connections.xml") {
			features = appendUnique(features, "external_links")
			risks = appendUnique(risks, "Office external workbook links, data connections, and queries are not accepted; remove or flatten these resources")
		}
		if strings.Contains(name, "/activex/") || strings.Contains(name, "/embeddings/") {
			features = appendUnique(features, "executable_content")
			risks = appendUnique(risks, "Office ActiveX and embedded objects are not accepted; remove or flatten these objects")
		}
		if strings.HasSuffix(name, ".rels") {
			if entry.UncompressedSize64 > maxOfficeXMLTotalBytes-inspected {
				return "", nil, nil, fmt.Errorf("OOXML relationships exceed the total XML inspection limit")
			}
			content, readErr := readZipEntry(entry, maxRelationshipBytes)
			if readErr != nil {
				return "", nil, nil, fmt.Errorf("cannot inspect OOXML relationships: %w", readErr)
			}
			inspected += uint64(len(content))
			ids := map[string]bool{}
			external, relationshipRisks, inspectErr := inspectOOXMLRelationshipsWithHyperlinks(content, policy, ids)
			if inspectErr != nil {
				return "", nil, nil, fmt.Errorf("invalid OOXML relationship part %q: %w", entry.Name, inspectErr)
			}
			if external {
				features = appendUnique(features, "external_links")
			}
			for _, risk := range relationshipRisks {
				risks = appendUnique(risks, risk)
			}
			if len(ids) != 0 {
				owner := officeRelationshipOwner(name)
				if owner == "" {
					risks = appendUnique(risks, "Office external hyperlink relationships require an owning XML part with passive hyperlink consumers")
				} else {
					externalHyperlinks[owner] = ids
				}
			}
		} else if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".vml") || strings.HasSuffix(name, ".svg") || xmlParts[name] || xmlExtensions[strings.TrimPrefix(path.Ext(name), ".")] {
			if entry.UncompressedSize64 > maxOfficeXMLBytes || entry.UncompressedSize64 > maxOfficeXMLTotalBytes-inspected {
				return "", nil, nil, fmt.Errorf("OOXML content part %q exceeds the bounded XML inspection limit", entry.Name)
			}
			content, readErr := readZipEntry(entry, maxOfficeXMLBytes)
			if readErr != nil {
				return "", nil, nil, fmt.Errorf("cannot inspect OOXML content: %w", readErr)
			}
			inspected += uint64(len(content))
			partRisks, inspectErr := inspectOfficeContent(content, externalHyperlinks[name])
			if inspectErr != nil {
				return "", nil, nil, fmt.Errorf("invalid OOXML content part %q: %w", entry.Name, inspectErr)
			}
			delete(externalHyperlinks, name)
			for _, risk := range partRisks {
				features = appendUnique(features, "active_or_external_content")
				risks = appendUnique(risks, risk)
			}
		}
	}
	if len(externalHyperlinks) != 0 {
		risks = appendUnique(risks, "Office external hyperlink relationships have a missing or uninspectable owning XML part; remove the relationship or supply a valid XML owner")
	}
	if !hasContentTypes {
		return "", nil, nil, nil
	}
	switch {
	case hasWord && !hasXL && !hasPPT:
		return DOCX, features, risks, nil
	case hasXL && !hasWord && !hasPPT:
		return XLSX, features, risks, nil
	case hasPPT && !hasWord && !hasXL:
		return PPTX, features, risks, nil
	default:
		return "", features, risks, nil
	}
}

func officeRelationshipOwner(relationshipPart string) string {
	if relationshipPart == "_rels/.rels" || path.Base(path.Dir(relationshipPart)) != "_rels" {
		return ""
	}
	return path.Join(path.Dir(path.Dir(relationshipPart)), strings.TrimSuffix(path.Base(relationshipPart), ".rels"))
}

// Content types identify XML parts even when their ZIP names use an arbitrary
// extension. All declared XML variants are inspected, including duplicate
// declarations, so an ambiguous declaration cannot hide a resource field.
func inspectOfficeContentTypes(content []byte, parts, extensions map[string]bool) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	risks := []string{}
	depth := 0
	for tokens := 0; ; tokens++ {
		if tokens > maxRelationshipTokens {
			return nil, fmt.Errorf("content type XML token limit exceeded")
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if _, ok := token.(xml.Directive); ok {
			return nil, fmt.Errorf("content type directives are not accepted")
		}
		if _, ok := token.(xml.EndElement); ok {
			depth--
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		depth++
		if depth > maxOfficeXMLDepth {
			return nil, fmt.Errorf("content type XML depth limit exceeded")
		}
		var contentType, partName, extension string
		attributeNames := map[xml.Name]bool{}
		for _, a := range start.Attr {
			if attributeNames[a.Name] {
				return nil, fmt.Errorf("duplicate content type attribute %q", a.Name.Local)
			}
			attributeNames[a.Name] = true
			switch a.Name.Local {
			case "ContentType":
				contentType = strings.ToLower(a.Value)
			case "PartName":
				partName = strings.ToLower(strings.TrimPrefix(a.Value, "/"))
			case "Extension":
				extension = strings.ToLower(a.Value)
			}
		}
		contentType = strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0])
		if partName != "" {
			if err := validateOfficeTargetCharacters(partName); err != nil {
				return nil, fmt.Errorf("unsafe content type part name: %w", err)
			}
			decoded, err := url.PathUnescape(partName)
			if err != nil {
				return nil, fmt.Errorf("invalid content type part name")
			}
			partName = strings.ToLower(decoded)
		}
		if strings.HasSuffix(contentType, "+xml") || contentType == "application/xml" || contentType == "text/xml" {
			if partName != "" {
				parts[partName] = true
			}
			if extension != "" {
				extensions[extension] = true
			}
		}
		if strings.Contains(contentType, "macroenabled") || strings.Contains(contentType, "vbaproject") || strings.Contains(contentType, "activex") || strings.Contains(contentType, "oleobject") || strings.Contains(contentType, "macrosheet") {
			risks = appendUnique(risks, "Office macro-enabled, ActiveX, and embedded object content types are not accepted; remove or flatten the active content")
		}
	}
	return risks, nil
}

// inspectOOXMLRelationships validates the entire part before returning a policy
// result. encoding/xml alone accepts duplicate attributes and arbitrary element
// namespaces, so those constraints are enforced explicitly here.
func inspectOOXMLRelationships(content []byte, policy OfficeLinkPolicy) (bool, []string, error) {
	return inspectOOXMLRelationshipsWithHyperlinks(content, policy, nil)
}

func inspectOOXMLRelationshipsWithHyperlinks(content []byte, policy OfficeLinkPolicy, hyperlinkIDs map[string]bool) (bool, []string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	depth, tokens := 0, 0
	rootSeen, rootClosed, external := false, false, false
	risks := []string{}
	ids := map[string]bool{}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, nil, err
		}
		tokens++
		if tokens > maxRelationshipTokens {
			return false, nil, fmt.Errorf("XML token count exceeds %d", maxRelationshipTokens)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if rootClosed {
				return false, nil, fmt.Errorf("relationship XML has multiple root elements")
			}
			depth++
			if depth > maxRelationshipDepth {
				return false, nil, fmt.Errorf("XML depth exceeds %d", maxRelationshipDepth)
			}
			if value.Name.Space != ooxmlRelationshipsNS {
				return false, nil, fmt.Errorf("relationship element has an unsupported namespace %q", value.Name.Space)
			}
			attributeNames := map[xml.Name]bool{}
			for _, a := range value.Attr {
				if attributeNames[a.Name] {
					return false, nil, fmt.Errorf("relationship XML has duplicate attribute %q", a.Name.Local)
				}
				attributeNames[a.Name] = true
			}
			if depth == 1 {
				if rootSeen || value.Name.Local != "Relationships" {
					return false, nil, fmt.Errorf("relationship XML root must be Relationships")
				}
				rootSeen = true
				for _, a := range value.Attr {
					if !xmlNamespaceAttribute(a) {
						return false, nil, fmt.Errorf("Relationships has unexpected attribute %q", a.Name.Local)
					}
				}
				continue
			}
			if depth != 2 || value.Name.Local != "Relationship" {
				return false, nil, fmt.Errorf("Relationships must contain only empty Relationship elements")
			}
			attrs := map[string]string{}
			for _, a := range value.Attr {
				if xmlNamespaceAttribute(a) {
					continue
				}
				if a.Name.Space != "" {
					return false, nil, fmt.Errorf("Relationship attribute %q must not be namespaced", a.Name.Local)
				}
				switch a.Name.Local {
				case "Id", "Type", "Target", "TargetMode":
				default:
					return false, nil, fmt.Errorf("Relationship has unexpected or incorrectly cased attribute %q", a.Name.Local)
				}
				if _, exists := attrs[a.Name.Local]; exists {
					return false, nil, fmt.Errorf("Relationship has duplicate %s attributes", a.Name.Local)
				}
				attrs[a.Name.Local] = a.Value
			}
			for _, key := range []string{"Id", "Type", "Target"} {
				if attrs[key] == "" || attrs[key] != strings.TrimSpace(attrs[key]) {
					return false, nil, fmt.Errorf("Relationship requires an unambiguous nonempty %s attribute", key)
				}
			}
			if !validRelationshipID(attrs["Id"]) {
				return false, nil, fmt.Errorf("Relationship has an invalid Id")
			}
			if ids[attrs["Id"]] {
				return false, nil, fmt.Errorf("Relationship Id %q is duplicated", attrs["Id"])
			}
			ids[attrs["Id"]] = true
			if err := validateRelationshipType(attrs["Type"]); err != nil {
				return false, nil, err
			}
			for _, activeType := range []string{"vbaProject", "control", "oleObject", "package", "aFChunk"} {
				if attrs["Type"] == "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"+activeType || attrs["Type"] == "http://purl.oclc.org/ooxml/officeDocument/relationships/"+activeType {
					risks = appendUnique(risks, "Office macro, control, embedded object, and imported HTML relationships are not accepted; remove or flatten the active content")
				}
			}
			mode, modePresent := attrs["TargetMode"]
			if modePresent && mode != "Internal" && mode != "External" {
				return false, nil, fmt.Errorf("Relationship has unsupported or ambiguous TargetMode %q", mode)
			}
			if mode != "External" {
				if err := validateInternalOfficeTarget(attrs["Target"]); err != nil {
					return false, nil, fmt.Errorf("internal Relationship target is unsafe or resembles an external reference: %w", err)
				}
				continue
			}
			external = true
			if attrs["Type"] != ooxmlHyperlinkType && attrs["Type"] != ooxmlStrictHyperlinkType {
				risks = appendUnique(risks, "Office external resource relationships (including linked images, templates, and workbooks) are not accepted; remove or embed the resource; passive hyperlink permissions do not apply")
				continue
			}
			if hyperlinkIDs != nil {
				hyperlinkIDs[attrs["Id"]] = true
			}
			scheme, targetErr := validateOfficeHyperlinkTarget(attrs["Target"])
			if targetErr != nil {
				risks = appendUnique(risks, "Office external hyperlink target is not accepted: "+targetErr.Error()+"; remove or replace it with a valid HTTP/HTTPS URL or address-only mailto link")
				continue
			}
			allowed := (scheme == "http" && policy.AllowHTTP) || (scheme == "https" && policy.AllowHTTPS) || (scheme == "mailto" && policy.AllowMailto)
			if !allowed {
				risks = appendUnique(risks, fmt.Sprintf("Office %s hyperlinks are disabled; set office.allow-%s-hyperlinks=true or pass --office-allow-%s-hyperlinks to allow passive %s hyperlink relationships", strings.ToUpper(scheme), scheme, scheme, strings.ToUpper(scheme)))
			}
		case xml.EndElement:
			if depth == 1 {
				rootClosed = true
			}
			depth--
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return false, nil, fmt.Errorf("relationship XML contains unexpected character data")
			}
		case xml.Directive:
			return false, nil, fmt.Errorf("relationship XML directives and document types are not accepted")
		case xml.ProcInst:
			if value.Target != "xml" || rootSeen {
				return false, nil, fmt.Errorf("relationship XML processing instructions are not accepted")
			}
		}
	}
	if !rootSeen || !rootClosed || depth != 0 {
		return false, nil, fmt.Errorf("relationship XML is missing a complete Relationships root")
	}
	return external, risks, nil
}

func xmlNamespaceAttribute(a xml.Attr) bool {
	return a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns")
}

func validRelationshipID(id string) bool {
	for i, r := range id {
		if !(unicode.IsLetter(r) || r == '_' || (i > 0 && (unicode.IsDigit(r) || r == '-' || r == '.'))) {
			return false
		}
	}
	return id != ""
}

func validateRelationshipType(value string) error {
	u, err := url.Parse(value)
	if err != nil || u == nil || !u.IsAbs() || strings.ContainsAny(value, "\\ \t\r\n") || u.Fragment != "" || u.RawQuery != "" || u.User != nil || ((u.Scheme == "http" || u.Scheme == "https") && u.Host == "") {
		return fmt.Errorf("Relationship Type must be an unambiguous absolute URI")
	}
	return nil
}

func validateInternalOfficeTarget(target string) error {
	if err := validateOfficeTargetCharacters(target); err != nil {
		return err
	}
	u, err := url.Parse(target)
	if err != nil {
		return fmt.Errorf("invalid URI")
	}
	if u.IsAbs() || u.Host != "" || strings.HasPrefix(target, "//") || strings.Contains(u.Path, ":") || u.RawQuery != "" || u.ForceQuery {
		return fmt.Errorf("internal targets must be package paths or fragments")
	}
	return nil
}

// validateOfficeHyperlinkTarget is intentionally conservative. No network access
// occurs here, and accepting a link does not make its destination trustworthy.
func validateOfficeHyperlinkTarget(target string) (string, error) {
	if err := validateOfficeTargetCharacters(target); err != nil {
		return "", err
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("invalid URI")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
		if u.Opaque != "" || u.Host == "" || u.User != nil || !validOfficeHost(u.Hostname()) || strings.Contains(u.Host, "%") {
			return "", fmt.Errorf("HTTP/HTTPS links require an absolute host without credentials")
		}
		if strings.HasSuffix(u.Host, ":") {
			return "", fmt.Errorf("HTTP/HTTPS port is empty")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return "", fmt.Errorf("HTTP/HTTPS port is invalid")
			}
		}
		return scheme, nil
	case "mailto":
		address := u.Opaque
		if u.Host != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(target, "%?#") {
			return "", fmt.Errorf("mailto must contain one bare address without headers, body, attachments, or fragments")
		}
		parsed, err := mail.ParseAddress(address)
		at := strings.LastIndex(address, "@")
		if err != nil || parsed.Name != "" || parsed.Address != address || at <= 0 || !validOfficeHost(address[at+1:]) || strings.ContainsAny(address, "\"<>(),:;[]") {
			return "", fmt.Errorf("mailto must contain one bare email address")
		}
		return scheme, nil
	default:
		return "", fmt.Errorf("scheme %q is outside the HTTP/HTTPS/mailto passive link policy", scheme)
	}
}

func validateOfficeTargetCharacters(target string) error {
	if target == "" {
		return fmt.Errorf("empty target")
	}
	for _, r := range target {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\\' {
			return fmt.Errorf("target contains whitespace, control characters, or backslashes")
		}
	}
	for i := 0; i < len(target); i++ {
		if target[i] != '%' {
			continue
		}
		if i+2 >= len(target) {
			return fmt.Errorf("invalid percent encoding")
		}
		n, err := strconv.ParseUint(target[i+1:i+3], 16, 8)
		if err != nil {
			return fmt.Errorf("invalid percent encoding")
		}
		if n < 0x20 || n == 0x7f || strings.ContainsRune("\\/:@?#%", rune(n)) {
			return fmt.Errorf("target contains encoded controls or ambiguous URI delimiters")
		}
		i += 2
	}
	decoded, err := url.PathUnescape(target)
	if err != nil || !utf8.ValidString(decoded) {
		return fmt.Errorf("target has invalid encoded text")
	}
	for _, r := range decoded {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return fmt.Errorf("target contains encoded control or invisible formatting characters")
		}
	}
	return nil
}

func validOfficeHost(host string) bool {
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
				return false
			}
		}
	}
	return true
}

var (
	officeResourceField   = regexp.MustCompile(`(?i)\b(INCLUDEPICTURE|INCLUDETEXT|DDEAUTO|DDE|DATABASE|LINK|HYPERLINK|RD)\b`)
	officeResourceFormula = regexp.MustCompile(`(?i)(^|[^A-Z0-9_])(WEBSERVICE|HYPERLINK|IMAGE|RTD|CALL|REGISTER(\.ID)?|EXEC)\s*\(`)
	officeExternalFormula = regexp.MustCompile(`\[[^\]]+\][^!]*!`)
)

// inspectOfficeContent covers common non-relationship loading/execution channels.
// This bounded preflight is not a complete Office grammar or a runtime sandbox.
func inspectOfficeContent(content []byte, hyperlinkIDs ...map[string]bool) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	tokens, depth, roots := 0, 0, 0
	risks := []string{}
	var fields strings.Builder
	var captured strings.Builder
	captureDepth := 0
	captureKind := ""
	checkText := func(kind, text string) {
		if kind == "style" {
			if svgUnsafeCSS(text) {
				risks = appendUnique(risks, "Office embedded stylesheet resources and executable CSS are not accepted; remove or embed the resource")
			}
		} else if kind == "field" {
			fields.WriteString(text)
			if officeResourceField.MatchString(text) {
				risks = appendUnique(risks, "Office resource and hyperlink field instructions are not accepted; remove or flatten the field; passive hyperlink permissions apply only to relationship hyperlinks")
			}
		} else if officeResourceFormula.MatchString(text) || officeExternalFormula.MatchString(text) || strings.Contains(text, "|") || officeTextExternal(text) {
			risks = appendUnique(risks, "Office external or executable spreadsheet formulas are not accepted; remove or replace them with values; passive hyperlink permissions apply only to relationship hyperlinks")
		}
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		tokens++
		if tokens > maxOfficeXMLTokens {
			return nil, fmt.Errorf("XML token count exceeds %d", maxOfficeXMLTokens)
		}
		switch v := token.(type) {
		case xml.StartElement:
			depth++
			if depth > maxOfficeXMLDepth {
				return nil, fmt.Errorf("XML depth exceeds %d", maxOfficeXMLDepth)
			}
			if depth == 1 {
				roots++
				if roots > 1 {
					return nil, fmt.Errorf("XML has multiple roots")
				}
			}
			local := strings.ToLower(v.Name.Local)
			attributeNames := map[xml.Name]bool{}
			for _, attribute := range v.Attr {
				if attributeNames[attribute.Name] {
					return nil, fmt.Errorf("XML has duplicate attribute %q", attribute.Name.Local)
				}
				attributeNames[attribute.Name] = true
				if len(hyperlinkIDs) != 0 && hyperlinkIDs[0][strings.TrimSpace(attribute.Value)] &&
					!xmlNamespaceAttribute(attribute) && (!passiveOfficeHyperlinkReference(v.Name, attribute.Name) || attribute.Value != strings.TrimSpace(attribute.Value)) {
					risks = appendUnique(risks, "Office external hyperlink relationship IDs must be used only by canonical passive hyperlink elements and their relationship id attribute; linked images, embedded resources, and other consumers remain denied")
				}
			}
			switch local {
			case "instrtext", "delinstrtext":
				if captureDepth == 0 {
					captureDepth, captureKind = depth, "field"
					captured.Reset()
				}
			case "f", "definedname", "calculatedcolumnformula", "totalsrowformula", "formula":
				if captureDepth == 0 {
					captureDepth, captureKind = depth, "formula"
					captured.Reset()
				}
			case "style":
				if captureDepth == 0 {
					captureDepth, captureKind = depth, "style"
					captured.Reset()
				}
			case "script", "handler", "foreignobject", "animate", "animatemotion", "animatetransform", "animatecolor", "set", "discard", "control", "controls", "oleobject", "oleobj", "ddelink", "olelink", "externaldata", "externalbook", "connection", "connections", "querytable", "querytables", "webextension", "webpublishobject", "webpublishobjects":
				risks = appendUnique(risks, "Office executable content, linked objects, and external data are not accepted; remove or flatten these objects")
			}
			for _, a := range v.Attr {
				name := strings.ToLower(a.Name.Local)
				if svgUnsafeCSS(a.Value) {
					risks = appendUnique(risks, "Office embedded stylesheet resources and executable CSS are not accepted; remove or embed the resource")
				}
				if strings.HasPrefix(name, "on") && len(name) > 2 {
					risks = appendUnique(risks, "Office embedded executable event handlers are not accepted; remove or flatten the active content")
				}
				if local == "fldchar" && name == "fldchartype" {
					fields.WriteByte(' ')
				}
				if name == "instr" {
					checkText("field", a.Value)
				}
				inlineResource := (name == "src" || name == "href") && a.Value != "" && !strings.HasPrefix(a.Value, "#")
				otherExternal := (name == "link" || name == "source" || name == "connection" || name == "location") && officeTextExternal(a.Value)
				baseOverride := name == "base" && a.Name.Space == "http://www.w3.org/XML/1998/namespace" && a.Value != ""
				if inlineResource || otherExternal || baseOverride {
					risks = appendUnique(risks, "Office inline external resources are not accepted; remove or embed the resource; passive hyperlink permissions apply only to relationship hyperlinks")
				}
				if name == "action" && !passiveOfficePresentationAction(a.Value) {
					risks = appendUnique(risks, "Office executable or external presentation actions are not accepted; remove the action")
				}
			}
		case xml.CharData:
			if captureDepth != 0 {
				captured.Write(v)
			} else if depth == 0 && strings.TrimSpace(string(v)) != "" {
				return nil, fmt.Errorf("XML has text outside the root")
			}
		case xml.EndElement:
			if depth == captureDepth {
				checkText(captureKind, captured.String())
				captureDepth = 0
			}
			depth--
		case xml.Directive:
			return nil, fmt.Errorf("XML directives and document types are not accepted")
		case xml.ProcInst:
			if v.Target != "xml" || roots != 0 {
				return nil, fmt.Errorf("XML processing instructions are not accepted")
			}
		}
	}
	if roots != 1 || depth != 0 {
		return nil, fmt.Errorf("XML is missing a complete root")
	}
	if officeResourceField.MatchString(fields.String()) {
		risks = appendUnique(risks, "Office resource and hyperlink field instructions are not accepted; remove or flatten the field; passive hyperlink permissions apply only to relationship hyperlinks")
	}
	return risks, nil
}

func passiveOfficeHyperlinkReference(element, attribute xml.Name) bool {
	if attribute.Local != "id" || (attribute.Space != "http://schemas.openxmlformats.org/officeDocument/2006/relationships" && attribute.Space != "http://purl.oclc.org/ooxml/officeDocument/relationships") {
		return false
	}
	switch element.Space {
	case "http://schemas.openxmlformats.org/wordprocessingml/2006/main", "http://purl.oclc.org/ooxml/wordprocessingml/main":
		return element.Local == "hyperlink"
	case "http://schemas.openxmlformats.org/spreadsheetml/2006/main", "http://purl.oclc.org/ooxml/spreadsheetml/main":
		return element.Local == "hyperlink"
	case "http://schemas.openxmlformats.org/drawingml/2006/main", "http://purl.oclc.org/ooxml/drawingml/main":
		return element.Local == "hlinkClick" || element.Local == "hlinkMouseOver"
	}
	return false
}

func passiveOfficePresentationAction(action string) bool {
	switch action {
	case "", "ppaction://hlinksldjump", "ppaction://noaction", "ppaction://hlinkshowjump?jump=firstslide", "ppaction://hlinkshowjump?jump=lastslide", "ppaction://hlinkshowjump?jump=nextslide", "ppaction://hlinkshowjump?jump=previousslide", "ppaction://hlinkshowjump?jump=lastslideviewed", "ppaction://hlinkshowjump?jump=endshow":
		return true
	}
	return false
}

func officeTextExternal(text string) bool {
	value := strings.ToLower(strings.TrimSpace(text))
	return strings.Contains(value, "http:") || strings.Contains(value, "https:") || strings.Contains(value, "file:") || strings.Contains(value, "ftp:") || strings.Contains(value, "mailto:") || strings.Contains(value, "javascript:") || strings.Contains(value, "vbscript:") || strings.Contains(value, "data:") || strings.Contains(value, `\\`) || strings.HasPrefix(value, "//") || (len(value) > 2 && value[1] == ':' && (value[2] == '/' || value[2] == '\\'))
}
