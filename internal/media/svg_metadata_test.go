package media

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSVGManifestScope(t *testing.T) {
	const start = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:c2pa="http://c2pa.org/manifest" viewBox="0 0 2 2">`
	const payload = `<c2pa:manifest>QUJDRA==</c2pa:manifest>`
	const good = "<metadata>" + payload + "</metadata>"
	for _, tc := range []struct {
		name, body string
		allow      bool
	}{
		{"inert", good, true},
		{"outside", payload, false},
		{"nested", "<g>" + good + "</g>", false},
		{"sibling", "<metadata/><g>" + payload + "</g>", false},
		{"duplicate", good + good, false},
		{"invalid", "<metadata><c2pa:manifest>%</c2pa:manifest></metadata>", false},
		{"empty", "<metadata><c2pa:manifest/></metadata>", false},
		{"foreign", `<metadata><c2pa:manifest xmlns:c2pa="urn:other">QUJDRA==</c2pa:manifest></metadata>`, false},
		{"other-element", `<metadata><c2pa:camera>QUJDRA==</c2pa:camera></metadata>`, false},
		{"empty-namespace", `<metadata><manifest xmlns="">QUJDRA==</manifest></metadata>`, false},
		{"active", `<metadata><c2pa:manifest>QUJDRA==<script/></c2pa:manifest></metadata>`, false},
		{"unexpected-child", `<metadata><c2pa:manifest>QUJDRA==<rect/></c2pa:manifest></metadata>`, false},
		{"attribute", `<metadata><c2pa:manifest href="#a">QUJDRA==</c2pa:manifest></metadata>`, false},
		{"later-link", good + `<image href="https://example.test/art.png"/>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "logo.svg")
			if err := os.WriteFile(path, []byte(start+tc.body+"</svg>"), 0600); err != nil {
				t.Fatal(err)
			}
			d, err := Detect(path)
			if err != nil {
				t.Fatal(err)
			}
			if d.Format != SVG || (len(d.SecurityRisks) == 0) != tc.allow || tc.allow && !slices.Contains(d.Features, C2PAManifest) {
				t.Fatalf("unexpected preflight %+v", d)
			}
		})
	}
}
