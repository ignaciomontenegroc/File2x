package media

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type EPUBErrorCode string

const (
	EPUBUnsupported EPUBErrorCode = "unsupported_epub"
	EPUBUnsafe      EPUBErrorCode = "unsafe_epub"
	EPUBDRM         EPUBErrorCode = "epub_drm"
	EPUBLimit       EPUBErrorCode = "limit_exceeded"
)

const (
	MaxEPUBInputBytes       int64  = 256 << 20
	MaxEPUBExpandedBytes    uint64 = 512 << 20
	MaxEPUBEntryBytes       uint64 = 64 << 20
	MaxEPUBEntries                 = 4096
	maxEPUBNameBytes               = 512
	maxEPUBSegmentBytes            = 128
	maxEPUBCompressionRatio uint64 = 100
	maxEPUBContainerBytes   int64  = 256 << 10
	maxEPUBOPFBytes         int64  = 4 << 20
	maxEPUBContentBytes     int64  = 8 << 20
	maxEPUBXMLDepth                = 64
	maxEPUBXMLTextBytes            = 8 << 20
)

type EPUBError struct {
	Code    EPUBErrorCode
	Message string
}

func (e *EPUBError) Error() string { return e.Message }

func EPUBErrorCodeOf(err error) EPUBErrorCode {
	var target *EPUBError
	if errors.As(err, &target) {
		return target.Code
	}
	return EPUBUnsupported
}

func epubError(code EPUBErrorCode, format string, args ...any) error {
	return &EPUBError{Code: code, Message: fmt.Sprintf(format, args...)}
}

type EPUBInfo struct {
	Rootfile           string
	Entries            int
	ExpandedBytes      uint64
	ExternalHyperlinks int
}

type EPUBPreflightOptions struct {
	AllowExternalHyperlinks bool
	// Hyperlinks, when nonnil, overrides the legacy aggregate permission.
	Hyperlinks *OfficeLinkPolicy
}

type passiveExternalHyperlinkKind uint8

const (
	passiveExternalNone passiveExternalHyperlinkKind = iota
	passiveExternalHTTP
	passiveExternalHTTPS
	passiveExternalMailto
)

type epubPackage struct {
	rootfile           string
	entries            map[string]*zip.File
	manifest           map[string]epubManifestItem
	spine              []string
	options            EPUBPreflightOptions
	externalHyperlinks int
}

type epubManifestItem struct {
	path      string
	mediaType string
}

func LooksLikeEPUB(filePath string) bool {
	reader, err := zip.OpenReader(filePath)
	if err != nil {
		return false
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if entry.Name == "mimetype" || entry.Name == "META-INF/container.xml" {
			return true
		}
	}
	return false
}

func PreflightEPUB(filePath string) (EPUBInfo, error) {
	return PreflightEPUBWithOptions(filePath, EPUBPreflightOptions{})
}

func PreflightEPUBWithOptions(filePath string, options EPUBPreflightOptions) (EPUBInfo, error) {
	stat, err := os.Lstat(filePath)
	if err != nil {
		return EPUBInfo{}, epubError(EPUBUnsupported, "cannot inspect EPUB: %v", err)
	}
	if !stat.Mode().IsRegular() {
		return EPUBInfo{}, epubError(EPUBUnsafe, "EPUB input must be a regular file, not a link or special file")
	}
	if stat.Size() <= 0 || stat.Size() > MaxEPUBInputBytes {
		return EPUBInfo{}, epubError(EPUBLimit, "EPUB input size %d exceeds the 1 to %d byte limit", stat.Size(), MaxEPUBInputBytes)
	}
	reader, err := zip.OpenReader(filePath)
	if err != nil {
		return EPUBInfo{}, epubError(EPUBUnsupported, "EPUB input is not a valid ZIP container: %v", err)
	}
	defer reader.Close()
	if len(reader.File) == 0 || len(reader.File) > MaxEPUBEntries {
		return EPUBInfo{}, epubError(EPUBLimit, "EPUB entry count %d exceeds the 1 to %d entry limit", len(reader.File), MaxEPUBEntries)
	}
	entries, expanded, err := validateEPUBEntries(reader.File)
	if err != nil {
		return EPUBInfo{}, err
	}
	first := reader.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store {
		return EPUBInfo{}, epubError(EPUBUnsupported, "EPUB first ZIP entry must be the stored mimetype file")
	}
	mimetype, err := readEPUBEntry(first, int64(len("application/epub+zip")))
	if err != nil || string(mimetype) != "application/epub+zip" {
		return EPUBInfo{}, epubError(EPUBUnsupported, "EPUB mimetype must be exactly application/epub+zip")
	}
	for _, drmPath := range []string{"META-INF/encryption.xml", "META-INF/rights.xml", "META-INF/license.lcpl"} {
		if _, ok := entries[strings.ToLower(drmPath)]; ok {
			return EPUBInfo{}, epubError(EPUBDRM, "EPUB contains encrypted or DRM metadata at %s", drmPath)
		}
	}
	containerEntry, ok := entries[strings.ToLower("META-INF/container.xml")]
	if !ok || containerEntry.Name != "META-INF/container.xml" {
		return EPUBInfo{}, epubError(EPUBUnsupported, "EPUB is missing canonical META-INF/container.xml")
	}
	containerXML, err := readEPUBEntry(containerEntry, maxEPUBContainerBytes)
	if err != nil {
		return EPUBInfo{}, epubError(EPUBLimit, "cannot read bounded EPUB container.xml: %v", err)
	}
	rootfile, err := parseEPUBContainer(containerXML)
	if err != nil {
		return EPUBInfo{}, err
	}
	rootEntry, ok := entries[strings.ToLower(rootfile)]
	if !ok || rootEntry.Name != rootfile {
		return EPUBInfo{}, epubError(EPUBUnsupported, "EPUB root OPF %q is missing or has non-canonical casing", rootfile)
	}
	opfXML, err := readEPUBEntry(rootEntry, maxEPUBOPFBytes)
	if err != nil {
		return EPUBInfo{}, epubError(EPUBLimit, "cannot read bounded EPUB root OPF: %v", err)
	}
	pkg := &epubPackage{rootfile: rootfile, entries: entries, manifest: map[string]epubManifestItem{}, options: options}
	if err := pkg.parseOPF(opfXML); err != nil {
		return EPUBInfo{}, err
	}
	if err := pkg.inspectManifestContent(); err != nil {
		return EPUBInfo{}, err
	}
	return EPUBInfo{Rootfile: rootfile, Entries: len(reader.File), ExpandedBytes: expanded, ExternalHyperlinks: pkg.externalHyperlinks}, nil
}

func validateEPUBEntries(files []*zip.File) (map[string]*zip.File, uint64, error) {
	entries := make(map[string]*zip.File, len(files))
	canonical := make(map[string]string, len(files))
	var expanded uint64
	for _, entry := range files {
		name := entry.Name
		if err := validateEPUBName(name); err != nil {
			return nil, 0, err
		}
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 || mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice) != 0 || entry.ExternalAttrs&0x400 != 0 {
			return nil, 0, epubError(EPUBUnsafe, "EPUB entry %q is a link, reparse point, or special file", name)
		}
		if entry.Flags&0x1 != 0 {
			return nil, 0, epubError(EPUBDRM, "EPUB entry %q is ZIP-encrypted", name)
		}
		if entry.UncompressedSize64 > MaxEPUBEntryBytes {
			return nil, 0, epubError(EPUBLimit, "EPUB entry %q exceeds the %d byte expanded limit", name, MaxEPUBEntryBytes)
		}
		if entry.UncompressedSize64 > MaxEPUBExpandedBytes-expanded {
			return nil, 0, epubError(EPUBLimit, "EPUB total declared expansion exceeds %d bytes", MaxEPUBExpandedBytes)
		}
		expanded += entry.UncompressedSize64
		if entry.UncompressedSize64 > 1<<20 {
			compressed := entry.CompressedSize64
			if compressed == 0 || entry.UncompressedSize64/compressed > maxEPUBCompressionRatio {
				return nil, 0, epubError(EPUBLimit, "EPUB entry %q exceeds the %d:1 compression ratio limit", name, maxEPUBCompressionRatio)
			}
		}
		key := strings.ToLower(strings.TrimSuffix(name, "/"))
		if prior, exists := canonical[key]; exists {
			return nil, 0, epubError(EPUBUnsafe, "EPUB entries %q and %q collide after case folding", prior, name)
		}
		canonical[key] = name
		entries[key] = entry
	}
	return entries, expanded, nil
}

func validateEPUBName(name string) error {
	if name == "" || len(name) > maxEPUBNameBytes || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "//") {
		return epubError(EPUBUnsafe, "EPUB entry %q has an unsafe or oversized path", name)
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || pathpkg.Clean(trimmed) != trimmed || strings.HasPrefix(trimmed, "../") || filepath.VolumeName(trimmed) != "" || strings.Contains(trimmed, ":") {
		return epubError(EPUBUnsafe, "EPUB entry %q is absolute, traversing, drive-qualified, or non-canonical", name)
	}
	for _, r := range trimmed {
		if r > unicode.MaxASCII {
			return epubError(EPUBUnsafe, "EPUB entry %q uses a non-ASCII name that cannot be safely normalized for collision checks", name)
		}
		if unicode.IsControl(r) {
			return epubError(EPUBUnsafe, "EPUB entry %q contains control characters", name)
		}
	}
	for _, segment := range strings.Split(trimmed, "/") {
		if segment == "" || len(segment) > maxEPUBSegmentBytes || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") || windowsReservedName(segment) {
			return epubError(EPUBUnsafe, "EPUB entry %q contains an unsafe or reserved path segment", name)
		}
	}
	return nil
}

func windowsReservedName(segment string) bool {
	base := strings.ToUpper(strings.SplitN(segment, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" {
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		value, err := strconv.Atoi(base[3:])
		return err == nil && value >= 1 && value <= 9
	}
	return false
}

func readEPUBEntry(entry *zip.File, limit int64) ([]byte, error) {
	if entry.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("entry %q exceeds %d bytes", entry.Name, limit)
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("entry %q exceeds %d bytes while reading", entry.Name, limit)
	}
	return data, nil
}

func parseEPUBContainer(data []byte) (string, error) {
	rootfile := ""
	rootSeen := false
	err := scanBoundedXML(data, maxEPUBXMLDepth, maxEPUBXMLTextBytes, func(start xml.StartElement, _ int) error {
		name := strings.ToLower(start.Name.Local)
		if !rootSeen {
			if name != "container" || start.Name.Space != "urn:oasis:names:tc:opendocument:xmlns:container" || attrValue(start, "version") != "1.0" {
				return epubError(EPUBUnsupported, "EPUB container.xml must use the OCF container namespace and version 1.0")
			}
			rootSeen = true
		}
		if name != "rootfile" || rootfile != "" {
			return nil
		}
		var mediaType string
		for _, attr := range start.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "full-path":
				rootfile = strings.TrimSpace(attr.Value)
			case "media-type":
				mediaType = strings.TrimSpace(strings.ToLower(attr.Value))
			}
		}
		if mediaType != "application/oebps-package+xml" {
			return epubError(EPUBUnsupported, "EPUB rootfile has unsupported media type %q", mediaType)
		}
		return validateEPUBName(rootfile)
	})
	if err != nil {
		return "", err
	}
	if rootfile == "" {
		return "", epubError(EPUBUnsupported, "EPUB container.xml does not declare a root OPF")
	}
	return rootfile, nil
}

func (p *epubPackage) parseOPF(data []byte) error {
	rootSeen := false
	packageVersion := ""
	var elementStack []xml.Name
	reservedPrefixOverrides := map[string]bool{}
	err := scanBoundedXML(data, maxEPUBXMLDepth, maxEPUBXMLTextBytes, func(start xml.StartElement, depth int) error {
		if len(elementStack) >= depth {
			elementStack = elementStack[:depth-1]
		}
		var parent xml.Name
		var grandparent xml.Name
		if depth > 1 && len(elementStack) == depth-1 {
			parent = elementStack[depth-2]
		}
		if depth > 2 && len(elementStack) == depth-1 {
			grandparent = elementStack[depth-3]
		}
		elementStack = append(elementStack, start.Name)

		name := strings.ToLower(start.Name.Local)
		if !rootSeen {
			version, versionFound := unqualifiedAttrValue(start, "version")
			uniqueIdentifier, uniqueIdentifierFound := unqualifiedAttrValue(start, "unique-identifier")
			if name != "package" || start.Name.Space != "http://www.idpf.org/2007/opf" || !versionFound ||
				(version != "2.0" && version != "3.0") || !uniqueIdentifierFound || strings.TrimSpace(uniqueIdentifier) == "" {
				return epubError(EPUBUnsupported, "EPUB OPF package must use the OPF namespace, version 2.0 or 3.0, and a unique-identifier")
			}
			if prefix, found := unqualifiedAttrValue(start, "prefix"); found {
				var err error
				reservedPrefixOverrides, err = opfReservedPrefixOverrides(prefix)
				if err != nil {
					return err
				}
			}
			packageVersion = version
			rootSeen = true
		}
		passiveMetadataLink := packageVersion == "3.0" && depth == 3 && start.Name.Local == "link" && start.Name.Space == "http://www.idpf.org/2007/opf" &&
			parent.Local == "metadata" && parent.Space == "http://www.idpf.org/2007/opf" &&
			grandparent.Local == "package" && grandparent.Space == "http://www.idpf.org/2007/opf"
		if passiveMetadataLink {
			if err := p.validatePassiveOPFMetadataLink(start, reservedPrefixOverrides); err != nil {
				return err
			}
		}
		for _, attr := range start.Attr {
			lowerName := strings.ToLower(attr.Name.Local)
			lowerValue := strings.ToLower(strings.TrimSpace(attr.Value))
			if name == "meta" && lowerName == "name" && strings.HasPrefix(lowerValue, "calibre:user_metadata:") {
				return epubError(EPUBUnsafe, "EPUB OPF contains calibre:user_metadata custom columns rejected as a CVE-2026-53511 defense")
			}
			if strings.Contains(lowerValue, "python:") {
				return epubError(EPUBUnsafe, "EPUB OPF contains a Python template marker")
			}
			if passiveMetadataLink && attr.Name.Space == "" && attr.Name.Local == "href" {
				continue
			}
			if (lowerName == "href" || lowerName == "src") && name != "item" && name != "reference" {
				if _, err := p.resolveReference(p.rootfile, attr.Value, true); err != nil {
					return err
				}
			}
		}
		switch name {
		case "item":
			id, href, mediaType := attrValue(start, "id"), attrValue(start, "href"), strings.ToLower(attrValue(start, "media-type"))
			if id == "" || href == "" || mediaType == "" {
				return epubError(EPUBUnsupported, "EPUB OPF manifest item requires id, href, and media-type")
			}
			if _, exists := p.manifest[id]; exists {
				return epubError(EPUBUnsupported, "EPUB OPF repeats manifest id %q", id)
			}
			resolved, err := p.resolveReference(p.rootfile, href, true)
			if err != nil {
				return err
			}
			properties := strings.Fields(strings.ToLower(attrValue(start, "properties")))
			if scriptMediaType(mediaType) || hasAnySuffix(resolved, ".js", ".mjs", ".cjs") || slicesContain(properties, "scripted") {
				return epubError(EPUBUnsafe, "EPUB manifest contains executable script %q", resolved)
			}
			p.manifest[id] = epubManifestItem{path: resolved, mediaType: mediaType}
		case "itemref":
			idref := attrValue(start, "idref")
			if idref == "" {
				return epubError(EPUBUnsupported, "EPUB spine itemref is missing idref")
			}
			p.spine = append(p.spine, idref)
		case "reference":
			if href := attrValue(start, "href"); href != "" {
				if _, err := p.resolveReference(p.rootfile, href, true); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !rootSeen || len(p.manifest) == 0 || len(p.spine) == 0 {
		return epubError(EPUBUnsupported, "EPUB OPF requires a nonempty manifest and spine")
	}
	for _, idref := range p.spine {
		item, ok := p.manifest[idref]
		if !ok {
			return epubError(EPUBUnsupported, "EPUB spine references missing manifest id %q", idref)
		}
		if item.mediaType != "application/xhtml+xml" && item.mediaType != "text/html" {
			return epubError(EPUBUnsupported, "EPUB spine item %q has unsupported media type %q", item.path, item.mediaType)
		}
	}
	return nil
}

func (p *epubPackage) validatePassiveOPFMetadataLink(element xml.StartElement, reservedPrefixOverrides map[string]bool) error {
	href, hrefFound := unqualifiedAttrValue(element, "href")
	relation, relationFound := unqualifiedAttrValue(element, "rel")
	if !hrefFound || !relationFound {
		return epubError(EPUBUnsafe, "EPUB OPF metadata link requires unqualified href and rel attributes")
	}
	if !allowedPassiveOPFMetadataRelation(relation) || reservedPrefixOverrides[strings.SplitN(relation, ":", 2)[0]] {
		return epubError(EPUBUnsafe, "EPUB OPF metadata link relation %q is not permitted", relation)
	}
	kind, err := validatePassiveExternalHyperlink(p.rootfile, href)
	if err != nil {
		return err
	}
	if kind == passiveExternalNone {
		_, err := p.resolveReference(p.rootfile, href, true)
		return err
	}
	if kind != passiveExternalHTTP && kind != passiveExternalHTTPS {
		return epubError(EPUBUnsafe, "EPUB OPF metadata link %q must use an absolute HTTP(S) URL", href)
	}
	if err := p.allowPassiveHyperlink(p.rootfile, href, kind); err != nil {
		return err
	}
	p.externalHyperlinks++
	return nil
}

func allowedPassiveOPFMetadataRelation(relation string) bool {
	if len(strings.Fields(relation)) != 1 {
		return false
	}
	switch relation {
	case "dcterms:conformsTo", "a11y:certifierReport":
		return true
	default:
		return false
	}
}

func opfReservedPrefixOverrides(value string) (map[string]bool, error) {
	canonical := map[string]string{
		"dcterms": "http://purl.org/dc/terms/",
		"a11y":    "http://www.idpf.org/epub/vocab/package/a11y/#",
	}
	overrides := map[string]bool{}
	fields := strings.Fields(value)
	if len(fields)%2 != 0 {
		return nil, epubError(EPUBUnsafe, "EPUB OPF package has malformed prefix declarations")
	}
	seen := map[string]bool{}
	for index := 0; index < len(fields); index += 2 {
		name, iri := fields[index], fields[index+1]
		if !strings.HasSuffix(name, ":") || strings.Count(name, ":") != 1 || len(name) == 1 {
			return nil, epubError(EPUBUnsafe, "EPUB OPF package has malformed prefix declaration %q", name)
		}
		name = strings.TrimSuffix(name, ":")
		if seen[name] {
			return nil, epubError(EPUBUnsafe, "EPUB OPF package repeats prefix declaration %q", name)
		}
		seen[name] = true
		if expected, reserved := canonical[name]; reserved {
			overrides[name] = iri != expected
		}
	}
	return overrides, nil
}

func (p *epubPackage) inspectManifestContent() error {
	for _, item := range p.manifest {
		entry := p.entries[strings.ToLower(item.path)]
		if entry == nil || entry.Name != item.path {
			return epubError(EPUBUnsupported, "EPUB manifest resource %q is missing or has non-canonical casing", item.path)
		}
		switch {
		case inspectableXML(item):
			data, err := readEPUBEntry(entry, maxEPUBContentBytes)
			if err != nil {
				return epubError(EPUBLimit, "cannot inspect bounded EPUB content %q: %v", item.path, err)
			}
			if err := p.inspectXMLContent(item, data); err != nil {
				return err
			}
		case item.mediaType == "text/css" || hasAnySuffix(item.path, ".css"):
			data, err := readEPUBEntry(entry, maxEPUBContentBytes)
			if err != nil {
				return epubError(EPUBLimit, "cannot inspect bounded EPUB stylesheet %q: %v", item.path, err)
			}
			if err := p.inspectCSS(item.path, string(data)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *epubPackage) inspectXMLContent(item epubManifestItem, data []byte) error {
	current := item.path
	styleDepth := 0
	htmlDoctypeSeen := false
	foreignDepths := make([]int, 0, 2)
	return scanBoundedXMLWithText(data, maxEPUBXMLDepth, maxEPUBXMLTextBytes,
		func(start xml.StartElement, depth int) error {
			name := strings.ToLower(start.Name.Local)
			if styleDepth > 0 && depth <= styleDepth {
				styleDepth = 0
			}
			for len(foreignDepths) > 0 && depth <= foreignDepths[len(foreignDepths)-1] {
				foreignDepths = foreignDepths[:len(foreignDepths)-1]
			}
			if name == "svg" || name == "math" || start.Name.Space == "http://www.w3.org/2000/svg" || start.Name.Space == "http://www.w3.org/1998/Math/MathML" {
				foreignDepths = append(foreignDepths, depth)
			}
			if name == "script" {
				return epubError(EPUBUnsafe, "EPUB content %q contains a script element", current)
			}
			if name == "base" {
				return epubError(EPUBUnsafe, "EPUB content %q contains a base element that changes reference resolution", current)
			}
			if name == "style" {
				styleDepth = depth
			}
			for _, attr := range start.Attr {
				attrName := strings.ToLower(attr.Name.Local)
				value := strings.TrimSpace(attr.Value)
				if strings.HasPrefix(attrName, "on") {
					return epubError(EPUBUnsafe, "EPUB content %q contains event handler attribute %q", current, attr.Name.Local)
				}
				if attrName == "style" {
					if err := p.inspectCSS(current, value); err != nil {
						return err
					}
				}
				if attrName == "base" {
					return epubError(EPUBUnsafe, "EPUB content %q contains an XML base attribute", current)
				}
				switch attrName {
				case "srcset", "srcdoc":
					return epubError(EPUBUnsafe, "EPUB content %q contains unsupported active reference attribute %q", current, attr.Name.Local)
				case "href", "src", "poster", "data", "action", "formaction", "cite", "longdesc", "background", "profile", "manifest", "ping", "archive", "codebase", "classid", "usemap":
					if len(foreignDepths) == 0 && attrName == "href" && attr.Name.Space == "" && isHTMLAnchor(start, item) {
						kind, err := validatePassiveExternalHyperlink(current, attr.Value)
						if err != nil {
							return err
						}
						if kind != passiveExternalNone {
							if err := p.allowPassiveHyperlink(current, attr.Value, kind); err != nil {
								return err
							}
							p.externalHyperlinks++
							continue
						}
					}
					if _, err := p.resolveContentReference(current, value); err != nil {
						return err
					}
				}
				if strings.Contains(strings.ToLower(value), "url") {
					if err := p.inspectCSS(current, value); err != nil {
						return err
					}
				}
				if name == "meta" && attrName == "http-equiv" && strings.EqualFold(value, "refresh") {
					return epubError(EPUBUnsafe, "EPUB content %q contains a refresh directive", current)
				}
			}
			return nil
		},
		func(text string, depth int) error {
			if styleDepth > 0 && depth >= styleDepth {
				return p.inspectCSS(current, text)
			}
			if depth < styleDepth {
				styleDepth = 0
			}
			return nil
		},
		func(value string, depth int) error {
			mediaType := strings.ToLower(item.mediaType)
			if !htmlDoctypeSeen && depth == 0 && (mediaType == "application/xhtml+xml" || mediaType == "text/html") && value == "DOCTYPE html" {
				htmlDoctypeSeen = true
				return nil
			}
			return epubError(EPUBUnsafe, "EPUB XML directives and document types are not accepted")
		})
}

func isHTMLAnchor(element xml.StartElement, item epubManifestItem) bool {
	if !strings.EqualFold(element.Name.Local, "a") {
		return false
	}
	switch strings.ToLower(item.mediaType) {
	case "application/xhtml+xml":
		return element.Name.Space == "http://www.w3.org/1999/xhtml"
	case "text/html":
		return element.Name.Space == "" || element.Name.Space == "http://www.w3.org/1999/xhtml"
	default:
		return false
	}
}

func validatePassiveExternalHyperlink(current, raw string) (passiveExternalHyperlinkKind, error) {
	if raw == "" || raw != strings.TrimSpace(raw) || containsURLControl(raw) || containsURLWhitespace(raw) || strings.Contains(raw, "\\") {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || containsURLControl(decoded) || containsURLWhitespace(decoded) || strings.Contains(decoded, "\\") {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
	}
	if strings.HasPrefix(raw, "//") || parsed.Host != "" && !parsed.IsAbs() {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains protocol-relative hyperlink %q", current, raw)
	}
	if !parsed.IsAbs() {
		return passiveExternalNone, nil
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "mailto" {
		if parsed.Host != "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.User != nil || strings.ContainsAny(raw, "?#") || !validBareMailtoAddress(parsed.Opaque) {
			return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed mailto hyperlink %q", current, raw)
		}
		return passiveExternalMailto, nil
	}
	if scheme != "http" && scheme != "https" {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains forbidden hyperlink scheme in %q", current, raw)
	}
	if parsed.Opaque != "" || parsed.Host == "" || parsed.Hostname() == "" {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
	}
	if !validHTTPHostname(parsed.Hostname()) {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains invalid hyperlink host in %q", current, raw)
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains malformed external hyperlink %q", current, raw)
		}
	}
	if parsed.User != nil {
		return passiveExternalNone, epubError(EPUBUnsafe, "EPUB resource %q contains credential-bearing external hyperlink %q", current, raw)
	}
	if scheme == "https" {
		return passiveExternalHTTPS, nil
	}
	return passiveExternalHTTP, nil
}

func (p *epubPackage) allowPassiveHyperlink(current, target string, kind passiveExternalHyperlinkKind) error {
	scheme, allowed := "", p.options.AllowExternalHyperlinks
	switch kind {
	case passiveExternalHTTP:
		scheme = "http"
	case passiveExternalHTTPS:
		scheme = "https"
	case passiveExternalMailto:
		scheme = "mailto"
	default:
		return nil
	}
	if policy := p.options.Hyperlinks; policy != nil {
		allowed = scheme == "http" && policy.AllowHTTP || scheme == "https" && policy.AllowHTTPS || scheme == "mailto" && policy.AllowMailto
	}
	if !allowed {
		return epubError(EPUBUnsafe, "EPUB resource %q contains a denied passive %s hyperlink %q; enable epub.allow-%s-hyperlinks or --epub-allow-%s-hyperlinks", current, scheme, target, scheme, scheme)
	}
	return nil
}

func validBareMailtoAddress(address string) bool {
	if address == "" || len(address) > 254 || strings.Contains(address, "%") || strings.Count(address, "@") != 1 {
		return false
	}
	local, domain, _ := strings.Cut(address, "@")
	if local == "" || len(local) > 64 || strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") || !strings.Contains(domain, ".") || !validDNSName(domain) {
		return false
	}
	for _, character := range local {
		if character > unicode.MaxASCII || !(unicode.IsLetter(character) || unicode.IsDigit(character) || strings.ContainsRune("!#$&'*+-/=?^_`{|}~.", character)) {
			return false
		}
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, character := range label {
			if character > unicode.MaxASCII || !(unicode.IsLetter(character) || unicode.IsDigit(character) || character == '-') {
				return false
			}
		}
	}
	return true
}

func validHTTPHostname(hostname string) bool {
	if net.ParseIP(hostname) != nil {
		return true
	}
	if strings.Contains(hostname, ":") || isDottedNumericHostname(hostname) {
		return false
	}
	return validDNSName(hostname)
}

func validDNSName(hostname string) bool {
	if hostname == "" || len(hostname) > 253 || strings.HasSuffix(hostname, ".") {
		return false
	}
	for _, label := range strings.Split(hostname, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, character := range label {
			if character > unicode.MaxASCII || !(unicode.IsLetter(character) || unicode.IsDigit(character) || character == '-') {
				return false
			}
		}
	}
	return true
}

func isDottedNumericHostname(hostname string) bool {
	if !strings.Contains(hostname, ".") {
		return false
	}
	for _, character := range hostname {
		if character != '.' && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func containsURLControl(value string) bool {
	for _, character := range value {
		if unicode.IsControl(character) {
			return true
		}
	}
	return false
}

func containsURLWhitespace(value string) bool {
	for _, character := range value {
		if unicode.IsSpace(character) {
			return true
		}
	}
	return false
}

func (p *epubPackage) inspectCSS(current, css string) error {
	cleaned, err := stripCSSComments(css)
	if err != nil {
		return epubError(EPUBUnsupported, "EPUB stylesheet %q contains a malformed comment", current)
	}
	if strings.Contains(cleaned, "\\") {
		return epubError(EPUBUnsafe, "EPUB stylesheet %q contains an escaped token that cannot be inspected safely", current)
	}
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, cleaned)
	lowerCompact := strings.ToLower(compact)
	if strings.Contains(lowerCompact, "@import") || strings.Contains(lowerCompact, "expression(") || strings.Contains(lowerCompact, "javascript:") || strings.Contains(lowerCompact, "behavior:") || strings.Contains(lowerCompact, "-moz-binding:") {
		return epubError(EPUBUnsafe, "EPUB stylesheet %q contains import or executable CSS", current)
	}
	for offset := 0; ; {
		index := indexASCIIFold(compact[offset:], "url(")
		if index < 0 {
			break
		}
		start := offset + index + len("url(")
		end := strings.IndexByte(compact[start:], ')')
		if end < 0 {
			return epubError(EPUBUnsupported, "EPUB stylesheet %q has a malformed url()", current)
		}
		value := strings.Trim(strings.TrimSpace(compact[start:start+end]), "\"'")
		if _, err := p.resolveContentReference(current, value); err != nil {
			return err
		}
		offset = start + end + 1
	}
	return nil
}

func indexASCIIFold(value, needle string) int {
	for offset := 0; offset+len(needle) <= len(value); offset++ {
		matched := true
		for index := range needle {
			left, right := value[offset+index], needle[index]
			if left >= 'A' && left <= 'Z' {
				left += 'a' - 'A'
			}
			if right >= 'A' && right <= 'Z' {
				right += 'a' - 'A'
			}
			if left != right {
				matched = false
				break
			}
		}
		if matched {
			return offset
		}
	}
	return -1
}

func (p *epubPackage) resolveContentReference(current, raw string) (string, error) {
	resolved, err := p.resolveReference(current, raw, false)
	if err != nil {
		return "", err
	}
	for _, item := range p.manifest {
		if item.path == resolved {
			return resolved, nil
		}
	}
	return "", epubError(EPUBUnsafe, "EPUB resource %q references unmanifested package path %q", current, raw)
}

func stripCSSComments(css string) (string, error) {
	var result strings.Builder
	result.Grow(len(css))
	for offset := 0; offset < len(css); {
		start := strings.Index(css[offset:], "/*")
		if start < 0 {
			result.WriteString(css[offset:])
			return result.String(), nil
		}
		start += offset
		result.WriteString(css[offset:start])
		end := strings.Index(css[start+2:], "*/")
		if end < 0 {
			return "", errors.New("unterminated CSS comment")
		}
		offset = start + 2 + end + 2
	}
	return result.String(), nil
}

func inspectableXML(item epubManifestItem) bool {
	mediaType := strings.ToLower(item.mediaType)
	return mediaType == "text/html" || mediaType == "application/xml" || mediaType == "text/xml" || strings.HasSuffix(mediaType, "+xml") ||
		hasAnySuffix(item.path, ".xhtml", ".html", ".htm", ".svg", ".xml", ".ncx", ".smil", ".opf")
}

func scriptMediaType(mediaType string) bool {
	mediaType = strings.ToLower(mediaType)
	return strings.Contains(mediaType, "javascript") || strings.Contains(mediaType, "ecmascript") || mediaType == "text/jscript"
}

func hasAnySuffix(value string, suffixes ...string) bool {
	value = strings.ToLower(value)
	for _, suffix := range suffixes {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}

func slicesContain(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (p *epubPackage) resolveReference(current, raw string, requireTarget bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return current, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", epubError(EPUBUnsafe, "EPUB resource %q has malformed reference %q", current, raw)
	}
	if parsed.IsAbs() || parsed.Host != "" || strings.HasPrefix(raw, "//") {
		return "", epubError(EPUBUnsafe, "EPUB resource %q contains remote or external reference %q", current, raw)
	}
	ref, err := url.PathUnescape(parsed.Path)
	if err != nil || ref == "" {
		return "", epubError(EPUBUnsafe, "EPUB resource %q contains malformed reference %q", current, raw)
	}
	if strings.HasPrefix(ref, "/") || strings.Contains(ref, "\\") || strings.Contains(ref, ":") {
		return "", epubError(EPUBUnsafe, "EPUB resource %q contains absolute or platform-specific reference %q", current, raw)
	}
	resolved := pathpkg.Clean(pathpkg.Join(pathpkg.Dir(current), ref))
	if resolved == "." || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return "", epubError(EPUBUnsafe, "EPUB resource %q references outside the package with %q", current, raw)
	}
	entry, ok := p.entries[strings.ToLower(resolved)]
	if requireTarget || parsed.Path != "" {
		if !ok || entry.Name != resolved {
			return "", epubError(EPUBUnsafe, "EPUB resource %q references missing or case-mismatched package path %q", current, raw)
		}
	}
	return resolved, nil
}

func scanBoundedXML(data []byte, maxDepth, maxText int, start func(xml.StartElement, int) error) error {
	return scanBoundedXMLWithText(data, maxDepth, maxText, start, nil, nil)
}

func scanBoundedXMLWithText(data []byte, maxDepth, maxText int, start func(xml.StartElement, int) error, text func(string, int) error, directive func(string, int) error) error {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	depth, textBytes := 0, 0
	rootSeen, rootClosed, xmlDeclarationSeen, priorTokenSeen := false, false, false, false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			if depth != 0 {
				return epubError(EPUBUnsupported, "EPUB XML has unbalanced elements")
			}
			if !rootSeen {
				return epubError(EPUBUnsupported, "EPUB XML does not contain a document root")
			}
			return nil
		}
		if err != nil {
			return epubError(EPUBUnsupported, "EPUB contains malformed XML: %v", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if rootSeen || rootClosed {
					return epubError(EPUBUnsupported, "EPUB XML contains multiple document roots")
				}
				rootSeen = true
			}
			if err := rejectDuplicateXMLAttributes(value); err != nil {
				return err
			}
			depth++
			if depth > maxDepth {
				return epubError(EPUBLimit, "EPUB XML exceeds depth limit %d", maxDepth)
			}
			if start != nil {
				if err := start(value, depth); err != nil {
					return err
				}
			}
		case xml.EndElement:
			depth--
			if depth < 0 {
				return epubError(EPUBUnsupported, "EPUB XML has unbalanced elements")
			}
			if depth == 0 {
				rootClosed = true
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(value)) > 0 {
				return epubError(EPUBUnsupported, "EPUB XML contains text outside its document root")
			}
			textBytes += len(value)
			if textBytes > maxText {
				return epubError(EPUBLimit, "EPUB XML exceeds text limit %d", maxText)
			}
			if text != nil && len(bytes.TrimSpace(value)) > 0 {
				if err := text(string(value), depth); err != nil {
					return err
				}
			}
		case xml.Directive:
			if directive == nil || depth != 0 || rootSeen || rootClosed {
				return epubError(EPUBUnsafe, "EPUB XML directives and document types are not accepted")
			}
			if err := directive(string(value), depth); err != nil {
				return err
			}
		case xml.ProcInst:
			if !strings.EqualFold(value.Target, "xml") || depth != 0 || rootSeen || rootClosed || xmlDeclarationSeen || priorTokenSeen {
				return epubError(EPUBUnsafe, "EPUB XML processing instruction %q is not accepted", value.Target)
			}
			xmlDeclarationSeen = true
		}
		priorTokenSeen = true
	}
}

func rejectDuplicateXMLAttributes(element xml.StartElement) error {
	seen := map[xml.Name]bool{}
	for _, attr := range element.Attr {
		if seen[attr.Name] {
			return epubError(EPUBUnsafe, "EPUB XML element %q repeats attribute %q", element.Name.Local, attr.Name.Local)
		}
		seen[attr.Name] = true
	}
	return nil
}

func attrValue(element xml.StartElement, local string) string {
	for _, attr := range element.Attr {
		if strings.EqualFold(attr.Name.Local, local) {
			return strings.TrimSpace(attr.Value)
		}
	}
	return ""
}

func unqualifiedAttrValue(element xml.StartElement, local string) (string, bool) {
	for _, attr := range element.Attr {
		if attr.Name.Space == "" && attr.Name.Local == local {
			return attr.Value, true
		}
	}
	return "", false
}
