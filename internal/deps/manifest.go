package deps

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
)

//go:embed manifests/dependencies.json
var builtInManifest []byte

type Manifest struct {
	SchemaVersion int     `json:"schema_version"`
	Updated       string  `json:"updated"`
	Entries       []Entry `json:"entries"`
	trust         ManifestTrust
}

type ManifestTrust string

const (
	TrustRepository   ManifestTrust = "repository"
	TrustUserReviewed ManifestTrust = "user_reviewed"
)

type Entry struct {
	Engine              string   `json:"engine"`
	Version             string   `json:"version"`
	OS                  string   `json:"os"`
	Arch                string   `json:"arch"`
	URL                 string   `json:"url"`
	SHA256              string   `json:"sha256"`
	Archive             string   `json:"archive"`
	Executables         []string `json:"executables"`
	Source              string   `json:"source"`
	License             string   `json:"license"`
	RedirectHosts       []string `json:"redirect_hosts,omitempty"`
	Signer              string   `json:"signer,omitempty"`
	Verification        string   `json:"verification,omitempty"`
	VerificationReceipt string   `json:"verification_receipt,omitempty"`
	// PayloadSHA256 is the canonical digest of every installed regular file.
	// Calibre execution trusts this embedded value, not the receipt copy.
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

func LoadManifest(path string) (Manifest, error) {
	data := builtInManifest
	trust := TrustRepository
	if path != "" {
		var err error
		data, err = os.ReadFile(path)
		if err != nil {
			return Manifest{}, err
		}
		trust = TrustUserReviewed
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, err
	}
	if manifest.SchemaVersion != 1 {
		return Manifest{}, fmt.Errorf("unsupported manifest schema %d", manifest.SchemaVersion)
	}
	manifest.trust = trust
	return manifest, nil
}
