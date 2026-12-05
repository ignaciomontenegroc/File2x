package deps

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed manifests/advisories.json
var builtInAdvisories []byte

type AuditStatus string

const (
	AuditVerified AuditStatus = "verified"
	AuditWarning  AuditStatus = "warning"
	AuditBlocked  AuditStatus = "blocked"
	AuditUnknown  AuditStatus = "unknown"
)

type AuditFinding struct {
	Check    string            `json:"check"`
	Status   AuditStatus       `json:"status"`
	Message  string            `json:"message"`
	Evidence map[string]string `json:"evidence,omitempty"`
}

type AuditReport struct {
	Engine              string         `json:"engine"`
	Version             string         `json:"version,omitempty"`
	Path                string         `json:"path,omitempty"`
	Managed             bool           `json:"managed"`
	Status              AuditStatus    `json:"status"`
	CheckedAt           string         `json:"checked_at"`
	AdvisoryDataUpdated string         `json:"advisory_data_updated,omitempty"`
	Findings            []AuditFinding `json:"findings"`
}

type ExternalEngine struct {
	Path    string
	Version string
	Managed bool
}

type advisoryDatabase struct {
	SchemaVersion int        `json:"schema_version"`
	Updated       string     `json:"updated"`
	Entries       []Advisory `json:"entries"`
}

type Advisory struct {
	ID            string `json:"id"`
	Engine        string `json:"engine"`
	Version       string `json:"version,omitempty"`
	AffectedBelow string `json:"affected_below,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	Action        string `json:"action"`
	Severity      string `json:"severity"`
	Summary       string `json:"summary"`
	URL           string `json:"url"`
}

func loadAdvisories(data []byte) (advisoryDatabase, error) {
	var database advisoryDatabase
	if err := json.Unmarshal(data, &database); err != nil {
		return advisoryDatabase{}, err
	}
	if database.SchemaVersion != 1 {
		return advisoryDatabase{}, fmt.Errorf("unsupported advisory schema %d", database.SchemaVersion)
	}
	if _, err := time.Parse("2006-01-02", database.Updated); err != nil {
		return advisoryDatabase{}, fmt.Errorf("invalid advisory update date: %w", err)
	}
	seen := map[string]bool{}
	for _, entry := range database.Entries {
		if entry.ID == "" || seen[entry.ID] {
			return advisoryDatabase{}, errors.New("advisory IDs must be non-empty and unique")
		}
		seen[entry.ID] = true
		if !validManagedEngine(entry.Engine) {
			return advisoryDatabase{}, fmt.Errorf("advisory %s has an unsupported engine", entry.ID)
		}
		if (entry.Version == "") == (entry.AffectedBelow == "") || entry.Summary == "" {
			return advisoryDatabase{}, fmt.Errorf("advisory %s requires exactly one version selector and a summary", entry.ID)
		}
		if entry.AffectedBelow != "" && !validVersion(entry.AffectedBelow) {
			return advisoryDatabase{}, fmt.Errorf("advisory %s has an invalid affected_below version", entry.ID)
		}
		if entry.Action != "block" && entry.Action != "warn" {
			return advisoryDatabase{}, fmt.Errorf("advisory %s has an unsupported action", entry.ID)
		}
		if entry.SHA256 != "" && !validSHA256(entry.SHA256) {
			return advisoryDatabase{}, fmt.Errorf("advisory %s has an invalid SHA-256", entry.ID)
		}
		parsed, err := url.Parse(entry.URL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return advisoryDatabase{}, fmt.Errorf("advisory %s URL must use HTTPS", entry.ID)
		}
	}
	return database, nil
}

func (m *Manager) Audit(engine string, external ExternalEngine) AuditReport {
	now := m.now().UTC()
	report := AuditReport{
		Engine:    engine,
		Managed:   external.Managed,
		Status:    AuditUnknown,
		CheckedAt: now.Format(time.RFC3339),
		Findings:  []AuditFinding{},
	}
	if m.advisoryErr != nil {
		report.add("advisory_data", AuditBlocked, "Repository-controlled advisory data could not be validated.", map[string]string{"error": m.advisoryErr.Error()})
	} else {
		report.AdvisoryDataUpdated = m.advisories.Updated
	}

	if validManagedEngine(engine) {
		receipt, err := m.readReceipt(engine)
		if err == nil {
			report.Managed = true
			if report.Status != AuditBlocked {
				report.Status = AuditVerified
			}
			m.auditReceipt(&report, receipt, now)
			return report
		}
		if !errors.Is(err, os.ErrNotExist) {
			report.Managed = true
			report.add("receipt", AuditBlocked, "The managed dependency receipt is missing or malformed.", map[string]string{"error": err.Error()})
			return report
		}
	}

	report.Path = external.Path
	report.Version = external.Version
	if external.Managed {
		report.add("receipt", AuditBlocked, "The engine is marked as File2X-managed but has no readable receipt.", nil)
		return report
	}
	if external.Path == "" {
		report.add("availability", AuditUnknown, "The engine was not detected, so its origin and integrity cannot be audited.", nil)
		return report
	}
	info, statErr := os.Lstat(external.Path)
	if statErr != nil {
		report.add("availability", AuditUnknown, "The detected system engine path could not be inspected.", map[string]string{"error": statErr.Error()})
		return report
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		report.add("path", AuditWarning, "The detected system engine is not a regular file.", map[string]string{"path": external.Path})
	} else {
		report.add("path", AuditVerified, "The detected system engine path exists.", map[string]string{"path": external.Path})
	}
	report.add("provenance", AuditUnknown, "System-installed engines are outside File2X's receipt and checksum trust boundary.", map[string]string{"version_reported": external.Version})
	report.add("advisory_scope", AuditUnknown, "The repository review database identifies exact File2X-managed builds and cannot map this system installation reliably.", nil)
	auditRecommendedMinimum(&report, external.Version)
	return report
}

func (m *Manager) AuditAll(external map[string]ExternalEngine) []AuditReport {
	reports := make([]AuditReport, 0, 5)
	for _, engine := range []string{"ffmpeg", "imagemagick", "calibre", "libreoffice", "mupdf"} {
		reports = append(reports, m.Audit(engine, external[engine]))
	}
	return reports
}

type recommendedMinimum struct {
	version string
	lines   []string
	below   string
	meets   string
}

// ImageMagick and LibreOffice were reviewed on 2026-11-09. FFmpeg and MuPDF remain the 2026-10-27 review.
// ImageMagick 7.1.2-35, released 2026-10-31, fixes the advisories published on 2026-11-01.
// LibreOffice CVE-2026-76181 is fixed in 26.2.6 on the 26.2 line and 26.8.1 on the 26.8 line. 26.8.0 is still unfixed.
// FFmpeg 9.0.2, released 2026-09-18, is the current stable upstream release.
// MuPDF 1.28.5, released 2026-09-25, is the current upstream release and remains affected by CVE-2026-112036.
var recommendedMinimums = map[string]recommendedMinimum{
	"imagemagick": {
		version: "7.1.2-35",
		below:   "ImageMagick is older than 7.1.2-35. That release, published on 2026-10-31, fixes the advisories published on 2026-11-01: GHSA-q66g-3m63-78mh, GHSA-xvqp-rcj6-3h2q, GHSA-hpjv-7vmp-f58w, and GHSA-5jwm-r7f4-4m53. It includes the 7.1.2-34 fixes for GHSA-x48p-6655-8qgv and GHSA-g5j8-ff59-wp88. Install ImageMagick 7.1.2-35 or newer.",
		meets:   "The reported ImageMagick version meets the recommended minimum 7.1.2-35.",
	},
	"libreoffice": {
		version: "26.2.6 or 26.8.1",
		lines:   []string{"26.2.6", "26.8.1"},
		below:   "LibreOffice is not a fixed build. CVE-2026-76181 is fixed in 26.2.6 on the 26.2 line and in 26.8.1 on the 26.8 line. 26.8.0 is newer than 26.2.6 and is still unfixed. Install LibreOffice 26.2.6 or newer on the 26.2 line, or 26.8.1 or newer on the 26.8 line.",
		meets:   "The reported LibreOffice version is at least 26.2.6 on the 26.2 line or at least 26.8.1 on the 26.8 line.",
	},
	"ffmpeg": {
		version: "9.0.2",
		below:   "FFmpeg is older than 9.0.2, the current stable upstream release published on 2026-09-18. Install FFmpeg 9.0.2 or newer. A distribution package can backport fixes such as USN-8915-1 onto an older version number that File2X cannot recognize.",
		meets:   "The reported FFmpeg version meets the current stable minimum 9.0.2.",
	},
	"mupdf": {
		version: "1.28.5",
		below:   "MuPDF is older than 1.28.5, the current upstream release published on 2026-09-25. That release is still affected by CVE-2026-112036. Install MuPDF 1.28.5 or newer, and prefer a distribution package that includes commit 3984925b.",
		meets:   "The reported MuPDF version meets the current upstream minimum 1.28.5.",
	},
}

const mupdfUnfixedAdvisory = "MuPDF 1.28.5, released on 2026-09-25, is the current upstream release and is affected by CVE-2026-112036, a double-free in signature locking. The upstream fix is commit 3984925b and no fixed upstream release was published as of 2026-10-27. Prefer a distribution package that includes that commit."

var versionToken = regexp.MustCompile(`(?:^|[^0-9])([0-9]+(?:\.[0-9]+){1,3}(?:-[0-9]+)?)`)

func auditRecommendedMinimum(report *AuditReport, versionText string) {
	floor, ok := recommendedMinimums[report.Engine]
	if !ok {
		return
	}
	reported, reportedOK := versionComponents(versionText)
	meets, comparable := meetsRecommendedFloor(reported, reportedOK, floor)
	evidence := map[string]string{"version_reported": versionText, "minimum": floor.version}
	if !comparable {
		report.add("minimum_recommended", AuditWarning, fmt.Sprintf("File2X could not compare the reported %s version with the recommended minimum %s.", report.Engine, floor.version), evidence)
		return
	}
	if !meets {
		report.add("minimum_recommended", AuditWarning, floor.below, evidence)
		return
	}
	report.add("minimum_recommended", AuditVerified, floor.meets, evidence)
	if report.Engine == "mupdf" {
		current, _ := versionComponents("1.28.5")
		if compareVersionComponents(reported, current) <= 0 {
			report.add("unfixed_advisory", AuditWarning, mupdfUnfixedAdvisory, map[string]string{"id": "CVE-2026-112036", "fixed_by": "3984925b660afb8a781ddf504021e91be1bc671e", "version_reported": versionText})
		}
	}
}

// meetsRecommendedFloor reports whether a parsed version satisfies the floor.
// A lines entry matches only the same major.minor release line at or above
// that line's version. One numeric comparison would treat 26.8.0 as newer
// than 26.2.6 even though that 26.8 build is still unfixed.
func meetsRecommendedFloor(reported []int, reportedOK bool, floor recommendedMinimum) (bool, bool) {
	if len(floor.lines) == 0 {
		minimum, minimumOK := versionComponents(floor.version)
		if !reportedOK || !minimumOK {
			return false, false
		}
		return compareVersionComponents(reported, minimum) >= 0, true
	}
	if !reportedOK || len(reported) < 2 {
		return false, false
	}
	comparable := false
	for _, raw := range floor.lines {
		line, ok := versionComponents(raw)
		if !ok || len(line) < 2 {
			continue
		}
		comparable = true
		if reported[0] != line[0] || reported[1] != line[1] {
			continue
		}
		if compareVersionComponents(reported, line) >= 0 {
			return true, true
		}
	}
	return false, comparable
}

func versionComponents(value string) ([]int, bool) {
	match := versionToken.FindStringSubmatch(value)
	if match == nil {
		return nil, false
	}
	parts := strings.FieldsFunc(match[1], func(r rune) bool { return r == '.' || r == '-' })
	components := make([]int, 0, len(parts))
	for _, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		components = append(components, number)
	}
	if len(components) < 2 {
		return nil, false
	}
	return components, true
}

func compareVersionComponents(left, right []int) int {
	count := len(left)
	if len(right) > count {
		count = len(right)
	}
	for index := 0; index < count; index++ {
		var leftValue, rightValue int
		if index < len(left) {
			leftValue = left[index]
		}
		if index < len(right) {
			rightValue = right[index]
		}
		if leftValue < rightValue {
			return -1
		}
		if leftValue > rightValue {
			return 1
		}
	}
	return 0
}

func (m *Manager) readReceipt(engine string) (Receipt, error) {
	if !validManagedEngine(engine) {
		return Receipt{}, errors.New("unknown managed engine")
	}
	path := filepath.Join(m.root, "managed", engine, "current.json")
	info, err := os.Lstat(path)
	if err != nil {
		return Receipt{}, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
		return Receipt{}, errors.New("receipt must be a regular non-symlink file")
	}
	if info.Size() > 16<<20 {
		return Receipt{}, errors.New("receipt exceeds 16 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Receipt{}, err
	}
	var receipt Receipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

func (m *Manager) auditReceipt(report *AuditReport, receipt Receipt, now time.Time) {
	report.Version = receipt.Version
	report.Path = filepath.Join(m.root, "managed", receipt.Engine, receipt.Version)
	if receipt.Engine != report.Engine {
		report.add("receipt", AuditBlocked, "The receipt engine does not match its managed directory.", nil)
		return
	}
	if !validVersion(receipt.Version) {
		report.add("receipt", AuditBlocked, "The receipt contains an invalid version.", nil)
		return
	}
	if !validSHA256(receipt.SHA256) {
		report.add("receipt", AuditBlocked, "The receipt contains an invalid archive checksum.", nil)
	}
	if _, err := time.Parse(time.RFC3339, receipt.InstalledAt); err != nil {
		report.add("receipt", AuditWarning, "The receipt installation timestamp is missing or invalid.", nil)
	}
	switch receipt.ManifestTrust {
	case TrustRepository:
		report.add("manifest_trust", AuditVerified, "The artifact was selected by the manifest embedded in this File2X build.", nil)
	case TrustUserReviewed:
		report.add("manifest_trust", AuditWarning, "The artifact was selected by an explicitly supplied user-reviewed manifest, not the repository manifest.", nil)
	default:
		report.add("manifest_trust", AuditWarning, "The receipt predates manifest trust recording or contains an unknown trust value.", nil)
	}
	var pinnedCalibre Entry
	if receipt.Engine == "calibre" {
		manifest, raw, err := pinnedManifestLoader()
		if err != nil {
			report.add("manifest_binding", AuditBlocked, "The build-embedded dependency manifest could not be validated.", map[string]string{"error": err.Error()})
			return
		}
		entry, ok := enforceCalibrePin(report, manifest, raw, receipt)
		if !ok {
			return
		}
		pinnedCalibre = entry
	}
	if err := validateImmutableSource(receipt.ArtifactURL, receipt.Source, receipt.Version); err != nil {
		report.add("source", AuditBlocked, "The recorded artifact source does not satisfy the immutable source policy.", map[string]string{"error": err.Error()})
	} else {
		report.add("source", AuditVerified, "The recorded artifact and release sources satisfy the immutable HTTPS policy.", map[string]string{"artifact_url": receipt.ArtifactURL, "release_url": receipt.Source})
	}

	finalDir := filepath.Join(m.root, "managed", receipt.Engine, receipt.Version)
	if !safeChild(filepath.Join(m.root, "managed", receipt.Engine), finalDir) {
		report.add("path", AuditBlocked, "The managed version path escapes the engine directory.", nil)
		return
	}
	if len(receipt.Executables) == 0 {
		report.add("files", AuditBlocked, "The receipt declares no executables.", nil)
		return
	}
	if len(receipt.Files) == 0 {
		report.add("files", AuditBlocked, "The receipt has no installed-file checksums, so File2X will not use this managed engine.", nil)
	} else {
		expected := make(map[string]string, len(receipt.Files))
		problems := []string{}
		for _, file := range receipt.Files {
			target := filepath.Join(finalDir, file.Path)
			if file.Path == "" || !safeChild(finalDir, target) || !validSHA256(file.SHA256) {
				problems = appendLimited(problems, "invalid receipt entry: "+file.Path)
				continue
			}
			if _, duplicate := expected[file.Path]; duplicate {
				problems = appendLimited(problems, "duplicate receipt entry: "+file.Path)
				continue
			}
			expected[file.Path] = strings.ToLower(file.SHA256)
		}
		for _, executable := range receipt.Executables {
			if _, ok := expected[executable]; !ok {
				problems = appendLimited(problems, "executable missing from file inventory: "+executable)
			}
		}
		actualFiles, err := collectFileReceipts(finalDir)
		if err != nil {
			problems = appendLimited(problems, "cannot inventory installed payload: "+err.Error())
		} else {
			actual := make(map[string]string, len(actualFiles))
			for _, file := range actualFiles {
				actual[file.Path] = file.SHA256
				digest, ok := expected[file.Path]
				if !ok {
					problems = appendLimited(problems, "unrecorded installed file: "+file.Path)
					continue
				}
				if !strings.EqualFold(digest, file.SHA256) {
					problems = appendLimited(problems, "checksum mismatch: "+file.Path)
				}
			}
			for path := range expected {
				if _, ok := actual[path]; !ok {
					problems = appendLimited(problems, "missing installed file: "+path)
				}
			}
		}
		if len(problems) > 0 {
			report.add("files", AuditBlocked, "The installed payload does not match its complete file inventory.", map[string]string{"problems": strings.Join(problems, "; ")})
		} else if receipt.Engine == "calibre" {
			if err := verifyCalibrePayloadPin(pinnedCalibre, receipt, actualFiles); err != nil {
				report.add("files", AuditBlocked, "Installed Calibre files do not match the pinned manifest.", map[string]string{"error": err.Error()})
			} else {
				report.add("files", AuditVerified, "Every installed Calibre file matches the pinned manifest.", map[string]string{"file_count": fmt.Sprintf("%d", len(actualFiles)), "payload_sha256": strings.ToLower(pinnedCalibre.PayloadSHA256)})
			}
		} else {
			report.add("files", AuditVerified, "Every installed regular file matches the installation receipt.", map[string]string{"file_count": fmt.Sprintf("%d", len(expected))})
		}
	}
	if m.advisoryErr != nil {
		return
	}
	updated, _ := time.Parse("2006-01-02", m.advisories.Updated)
	if now.Sub(updated) > 45*24*time.Hour {
		report.add("advisory_freshness", AuditWarning, "The repository-controlled review data is older than 45 days.", map[string]string{"updated": m.advisories.Updated})
	}
	matches := make([]Advisory, 0)
	for _, advisory := range m.advisories.Entries {
		if advisory.Engine != receipt.Engine || !advisoryMatchesVersion(advisory, receipt.Version) {
			continue
		}
		if advisory.SHA256 != "" && !strings.EqualFold(advisory.SHA256, receipt.SHA256) {
			continue
		}
		matches = append(matches, advisory)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].ID < matches[j].ID })
	if len(matches) == 0 {
		report.add("repository_review", AuditVerified, "No matching warning or revocation exists in File2X's repository-controlled review data.", map[string]string{"updated": m.advisories.Updated})
		return
	}
	for _, advisory := range matches {
		status := AuditWarning
		if advisory.Action == "block" {
			status = AuditBlocked
		}
		report.add("repository_review", status, advisory.Summary, map[string]string{"id": advisory.ID, "severity": advisory.Severity, "url": advisory.URL})
	}
}

func advisoryMatchesVersion(advisory Advisory, version string) bool {
	if advisory.Version != "" {
		return advisory.Version == version
	}
	return compareNumericVersion(version, advisory.AffectedBelow) < 0
}

type ManagedTrust struct {
	Status              AuditStatus
	ReceiptPath         string
	Source              string
	Signer              string
	Verification        string
	VerificationReceipt string
	ArtifactSHA256      string
	Error               string
}

func (m *Manager) ManagedExecutableTrust(engine, executable string) ManagedTrust {
	report := m.managedAudit(engine)
	trust := ManagedTrust{Status: report.Status, Error: auditSummary(report)}
	receipt, err := m.readReceipt(engine)
	if err != nil {
		return trust
	}
	trust.ReceiptPath = filepath.Join(m.root, "managed", engine, "current.json")
	trust.Source = receipt.Source
	trust.Signer = receipt.Signer
	trust.Verification = receipt.Verification
	trust.VerificationReceipt = receipt.VerificationReceipt
	trust.ArtifactSHA256 = receipt.SHA256
	root := filepath.Join(m.root, "managed", engine, receipt.Version)
	absExecutable, absErr := filepath.Abs(executable)
	if absErr != nil || !safeChild(root, absExecutable) {
		trust.Status = AuditBlocked
		trust.Error = "executable path is outside the verified receipt payload"
		return trust
	}
	relative, relErr := filepath.Rel(root, absExecutable)
	if relErr != nil {
		trust.Status = AuditBlocked
		trust.Error = "cannot match executable to the verified receipt"
		return trust
	}
	found := false
	for _, item := range receipt.Executables {
		if filepath.Clean(item) == filepath.Clean(relative) {
			found = true
			break
		}
	}
	if !found {
		trust.Status = AuditBlocked
		trust.Error = "executable is not declared by the verified receipt"
	}
	return trust
}

func (m *Manager) managedAudit(engine string) AuditReport {
	m.managedAuditMu.Lock()
	defer m.managedAuditMu.Unlock()
	if report, ok := m.managedAuditCache[engine]; ok {
		return report
	}
	report := m.Audit(engine, ExternalEngine{Managed: true})
	m.managedAuditCache[engine] = report
	return report
}

func auditSummary(report AuditReport) string {
	for index := len(report.Findings) - 1; index >= 0; index-- {
		if report.Findings[index].Status == report.Status {
			return report.Findings[index].Message
		}
	}
	return string(report.Status)
}

func (report *AuditReport) add(check string, status AuditStatus, message string, evidence map[string]string) {
	report.Findings = append(report.Findings, AuditFinding{Check: check, Status: status, Message: message, Evidence: evidence})
	report.Status = combineAuditStatus(report.Status, status)
}

func combineAuditStatus(current, next AuditStatus) AuditStatus {
	rank := map[AuditStatus]int{
		AuditVerified: 1,
		AuditUnknown:  2,
		AuditWarning:  3,
		AuditBlocked:  4,
	}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

// pinnedManifestLoader returns the manifest compiled into this process.
// Tests replace it to exercise a matching Calibre tree without the real payload.
var pinnedManifestLoader = loadBuiltInManifest

func loadBuiltInManifest() (Manifest, []byte, error) {
	manifest, err := LoadManifest("")
	if err != nil {
		return Manifest{}, nil, err
	}
	return manifest, builtInManifest, nil
}

func pinnedManifestSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func enforceCalibrePin(report *AuditReport, manifest Manifest, raw []byte, receipt Receipt) (Entry, bool) {
	if receipt.ManifestTrust != TrustRepository {
		report.add("manifest_binding", AuditBlocked, "Managed Calibre must be installed from the manifest embedded in this File2X build.", nil)
		return Entry{}, false
	}
	entry, ok := pinnedCalibreEntry(manifest, receipt.Version, receipt.SHA256)
	if !ok {
		report.add("manifest_binding", AuditBlocked, "Installed managed Calibre does not match the build-embedded pinned manifest.", map[string]string{"version": receipt.Version})
		return Entry{}, false
	}
	var mismatched []string
	if entry.URL != receipt.ArtifactURL || entry.Source != receipt.Source {
		mismatched = append(mismatched, "artifact source")
	}
	if entry.Signer != receipt.Signer || entry.Verification != receipt.Verification || !strings.EqualFold(entry.VerificationReceipt, receipt.VerificationReceipt) {
		mismatched = append(mismatched, "publisher pin")
	}
	if !strings.EqualFold(entry.PayloadSHA256, receipt.PayloadSHA256) {
		mismatched = append(mismatched, "payload digest")
	}
	if !strings.EqualFold(pinnedManifestSHA256(raw), receipt.ManifestSHA256) {
		mismatched = append(mismatched, "manifest binding")
	}
	allowed := map[string]bool{}
	for _, name := range entry.Executables {
		allowed[strings.ToLower(name)] = true
	}
	if len(receipt.Executables) == 0 {
		mismatched = append(mismatched, "executable")
	}
	for _, executable := range receipt.Executables {
		if !allowed[strings.ToLower(filepath.Base(executable))] {
			mismatched = append(mismatched, "executable")
			break
		}
	}
	if len(mismatched) > 0 {
		report.add("manifest_binding", AuditBlocked, "Installed managed Calibre does not match the build-embedded pinned manifest.", map[string]string{"mismatch": strings.Join(mismatched, ", ")})
		return Entry{}, false
	}
	if err := validateCalibreEntry(entry); err != nil {
		report.add("calibre_policy", AuditBlocked, "The pinned Calibre manifest violates the stable-version or publisher policy.", map[string]string{"error": err.Error()})
		return Entry{}, false
	}
	report.add("manifest_binding", AuditVerified, "The Calibre receipt is bound to the manifest embedded in this File2X build.", map[string]string{"manifest_sha256": pinnedManifestSHA256(raw)})
	report.add("calibre_provenance", AuditVerified, "The recorded Calibre publisher pin matches the embedded manifest. File2X did not perform an Authenticode or other signature check.", map[string]string{"signer": entry.Signer, "verification": entry.Verification, "verification_receipt": entry.VerificationReceipt})
	return entry, true
}

func pinnedCalibreEntry(manifest Manifest, version, artifactSHA string) (Entry, bool) {
	var match Entry
	found := 0
	for _, entry := range manifest.Entries {
		if entry.Engine != "calibre" || entry.Version != version || !strings.EqualFold(entry.SHA256, artifactSHA) {
			continue
		}
		match = entry
		found++
	}
	if found == 1 {
		return match, true
	}
	return Entry{}, false
}

func verifyCalibrePayloadPin(entry Entry, receipt Receipt, installed []FileReceipt) error {
	installedDigest, err := payloadDigest(installed)
	if err != nil {
		return err
	}
	receiptDigest, err := payloadDigest(receipt.Files)
	if err != nil {
		return err
	}
	if !strings.EqualFold(installedDigest, entry.PayloadSHA256) || !strings.EqualFold(receiptDigest, entry.PayloadSHA256) {
		return errors.New("payload digest mismatch")
	}
	return nil
}

// payloadDigest is the SHA-256 of the canonical file inventory. Paths use
// forward slashes, hashes are lowercase, and records are sorted by path.
func payloadDigest(files []FileReceipt) (string, error) {
	normalized := make([]FileReceipt, len(files))
	copy(normalized, files)
	for index := range normalized {
		normalized[index].Path = filepath.ToSlash(normalized[index].Path)
		normalized[index].SHA256 = strings.ToLower(normalized[index].SHA256)
		if normalized[index].Path == "" || strings.Contains(normalized[index].Path, `\`) || !validSHA256(normalized[index].SHA256) {
			return "", fmt.Errorf("invalid payload file entry %q", normalized[index].Path)
		}
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].Path < normalized[j].Path })
	hash := sha256.New()
	seen := map[string]bool{}
	for _, file := range normalized {
		if seen[file.Path] {
			return "", fmt.Errorf("duplicate payload path %s", file.Path)
		}
		seen[file.Path] = true
		if _, err := io.WriteString(hash, file.Path); err != nil {
			return "", err
		}
		if _, err := hash.Write([]byte{'\n'}); err != nil {
			return "", err
		}
		if _, err := io.WriteString(hash, file.SHA256); err != nil {
			return "", err
		}
		if _, err := hash.Write([]byte{'\n'}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func collectFileReceipts(root string) ([]FileReceipt, error) {
	files := []FileReceipt{}
	err := filepath.WalkDir(root, func(path string, item os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
			return fmt.Errorf("unsupported installed link or reparse point at %s", path)
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported installed file type at %s", path)
		}
		if !safeChild(root, path) {
			return fmt.Errorf("installed file escapes payload at %s", path)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		digest, err := hashFile(path)
		if err != nil {
			return err
		}
		files = append(files, FileReceipt{Path: relative, SHA256: digest})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, err
}

func appendLimited(values []string, value string) []string {
	if len(values) < 10 {
		return append(values, value)
	}
	if len(values) == 10 {
		return append(values, "additional mismatches omitted")
	}
	return values
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func validSHA256(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}
