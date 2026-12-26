package deps

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditVerifiesManagedExecutableAndStatusUsesIt(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditVerified {
		t.Fatalf("status = %s, want verified: %#v", report.Status, report.Findings)
	}
	if report.Version != receipt.Version || !report.Managed {
		t.Fatalf("unexpected report: %+v", report)
	}

	status, err := manager.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Managed) != 1 || len(status.BinDirs) != 1 || len(status.Audits) != 1 {
		t.Fatalf("verified dependency not exposed by status: %+v", status)
	}
}

func TestAuditBlocksTamperedManagedExecutableAndStatusHidesIt(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	target := filepath.Join(manager.root, "managed", receipt.Engine, receipt.Version, receipt.Executables[0])
	if err := os.WriteFile(target, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "files", AuditBlocked) {
		t.Fatalf("tampering was not blocked: %#v", report)
	}
	status, err := manager.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Managed) != 0 || len(status.BinDirs) != 0 {
		t.Fatalf("blocked engine leaked into search dirs: %+v", status)
	}
}

func TestAuditBlocksUnrecordedInstalledFile(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	extra := filepath.Join(manager.root, "managed", receipt.Engine, receipt.Version, "bin", "injected.dll")
	if err := os.WriteFile(extra, []byte("injected"), 0o600); err != nil {
		t.Fatal(err)
	}

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "files", AuditBlocked) {
		t.Fatalf("unrecorded file was not blocked: %#v", report)
	}
}

func TestAuditBlocksMissingExecutable(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	target := filepath.Join(manager.root, "managed", receipt.Engine, receipt.Version, receipt.Executables[0])
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "files", AuditBlocked) {
		t.Fatalf("missing executable was not blocked: %#v", report)
	}
}

func TestAuditBlocksMalformedReceiptAndAdvisoryData(t *testing.T) {
	manager := newAuditTestManager(t)
	writeAuditFixture(t, manager)
	receiptPath := filepath.Join(manager.root, "managed", "ffmpeg", "current.json")
	if err := os.WriteFile(receiptPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if report := manager.Audit("ffmpeg", ExternalEngine{Managed: true}); report.Status != AuditBlocked || !hasFinding(report, "receipt", AuditBlocked) {
		t.Fatalf("malformed receipt was not blocked: %#v", report)
	}

	manager = newAuditTestManager(t)
	writeAuditFixture(t, manager)
	manager.advisoryErr = errors.New("invalid embedded review data")
	if report := manager.Audit("ffmpeg", ExternalEngine{Managed: true}); report.Status != AuditBlocked || !hasFinding(report, "advisory_data", AuditBlocked) {
		t.Fatalf("malformed advisory data was not blocked: %#v", report)
	}
}

func TestAuditBlocksSymlinkReceipt(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	receiptPath := filepath.Join(manager.root, "managed", "ffmpeg", "current.json")
	target := filepath.Join(t.TempDir(), "attacker.json")
	if err := os.Rename(receiptPath, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, receiptPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "receipt", AuditBlocked) {
		t.Fatalf("symlink receipt was not blocked: %#v", report)
	}
	if report.Version == receipt.Version {
		t.Fatalf("symlink receipt contents were trusted: %#v", report)
	}
}

func TestAuditBlocksRepositoryRevocation(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	manager.advisories.Entries = []Advisory{{
		ID:       "FILE2X-TEST-1",
		Engine:   receipt.Engine,
		Version:  receipt.Version,
		SHA256:   receipt.SHA256,
		Action:   "block",
		Severity: "critical",
		Summary:  "Test build is revoked.",
		URL:      "https://example.com/advisories/FILE2X-TEST-1",
	}}

	report := manager.Audit("ffmpeg", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "repository_review", AuditBlocked) {
		t.Fatalf("revoked build was not blocked: %#v", report)
	}
}

func TestAuditReportsSystemEngineProvenanceAsUnknown(t *testing.T) {
	manager := newAuditTestManager(t)
	path := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("system executable"), 0o700); err != nil {
		t.Fatal(err)
	}

	report := manager.Audit("ffmpeg", ExternalEngine{Path: path, Version: "ffmpeg version 9.0.2"})
	if report.Status != AuditUnknown || report.Managed || !hasFinding(report, "provenance", AuditUnknown) || !hasFinding(report, "minimum_recommended", AuditVerified) {
		t.Fatalf("system provenance was overstated: %#v", report)
	}
}

func TestAuditWarnsBelowRecommendedSystemVersions(t *testing.T) {
	manager := newAuditTestManager(t)
	path := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(path, []byte("system executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		engine  string
		version string
		check   string
		status  AuditStatus
	}{
		{engine: "ffmpeg", version: "ffmpeg version 8.1.3", check: "minimum_recommended", status: AuditWarning},
		{engine: "imagemagick", version: "Version: ImageMagick 7.1.2-33 Q16", check: "minimum_recommended", status: AuditWarning},
		{engine: "imagemagick", version: "Version: ImageMagick 7.1.2-34 Q16-HDRI", check: "minimum_recommended", status: AuditWarning},
		{engine: "imagemagick", version: "Version: ImageMagick 7.1.2-35 Q16-HDRI", check: "minimum_recommended", status: AuditVerified},
		{engine: "libreoffice", version: "LibreOffice 26.2.4.2 40(Build:2)", check: "minimum_recommended", status: AuditWarning},
		{engine: "libreoffice", version: "LibreOffice 26.2.5.2 40(Build:2)", check: "minimum_recommended", status: AuditWarning},
		{engine: "libreoffice", version: "LibreOffice 26.2.6.2 40(Build:2)", check: "minimum_recommended", status: AuditVerified},
		{engine: "libreoffice", version: "LibreOffice 26.8.0.2 40(Build:1)", check: "minimum_recommended", status: AuditWarning},
		{engine: "libreoffice", version: "LibreOffice 26.8.1.2 40(Build:1)", check: "minimum_recommended", status: AuditVerified},
		{engine: "libreoffice", version: "LibreOffice 26.9.0.2 40(Build:1)", check: "minimum_recommended", status: AuditWarning},
		{engine: "mupdf", version: "mutool version 1.28.4", check: "minimum_recommended", status: AuditWarning},
		{engine: "mupdf", version: "mutool version 1.28.5", check: "unfixed_advisory", status: AuditWarning},
		{engine: "mupdf", version: "mutool version 1.29.0", check: "minimum_recommended", status: AuditVerified},
	}
	for _, test := range cases {
		report := manager.Audit(test.engine, ExternalEngine{Path: path, Version: test.version})
		if !hasFinding(report, test.check, test.status) {
			t.Fatalf("%s %q missing %s %s: %#v", test.engine, test.version, test.check, test.status, report.Findings)
		}
		if test.engine == "mupdf" && test.version == "mutool version 1.29.0" && hasFinding(report, "unfixed_advisory", AuditWarning) {
			t.Fatalf("future MuPDF release kept the unfixed advisory: %#v", report.Findings)
		}
		if test.status == AuditWarning && report.Status != AuditWarning {
			t.Fatalf("%s %q status = %s, want warning", test.engine, test.version, report.Status)
		}
	}
	if report := manager.Audit("ffmpeg", ExternalEngine{Path: path, Version: "custom build"}); !hasFinding(report, "minimum_recommended", AuditWarning) {
		t.Fatalf("unparsed version was accepted: %#v", report.Findings)
	}
}

func TestAuditAllReportsEveryEngine(t *testing.T) {
	manager := newAuditTestManager(t)
	reports := manager.AuditAll(map[string]ExternalEngine{})
	got := make([]string, 0, len(reports))
	for _, report := range reports {
		got = append(got, report.Engine)
	}
	want := []string{"ffmpeg", "imagemagick", "calibre", "libreoffice", "mupdf"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("AuditAll engines = %v, want %v", got, want)
	}
	for _, report := range reports {
		if report.Engine == "libreoffice" || report.Engine == "mupdf" {
			if report.Status == AuditBlocked || !hasFinding(report, "availability", AuditUnknown) {
				t.Fatalf("%s was not reported as an absent system engine: %#v", report.Engine, report)
			}
		}
	}
}

func TestCalibrePinAcceptsMatchingPayloadAndRejectsRewrittenReceipt(t *testing.T) {
	manager := newAuditTestManager(t)
	manifest, raw := syntheticCalibreManifest(t, manager)
	previous := pinnedManifestLoader
	pinnedManifestLoader = func() (Manifest, []byte, error) { return manifest, raw, nil }
	t.Cleanup(func() { pinnedManifestLoader = previous })

	receipt, executable := writeCalibreAuditFixture(t, manager, manifest, raw, "verified calibre executable")
	report := manager.Audit("calibre", ExternalEngine{Managed: true})
	if report.Status != AuditVerified || !hasFinding(report, "manifest_binding", AuditVerified) || !hasFinding(report, "calibre_provenance", AuditVerified) || !hasFinding(report, "files", AuditVerified) {
		t.Fatalf("matching Calibre payload was not verified: %#v", report)
	}
	if strings.Contains(report.Findings[0].Message, "Authenticode") && !strings.Contains(strings.Join(findingMessages(report), " "), "did not perform") {
		t.Fatalf("audit claimed a signature check: %#v", report.Findings)
	}
	trust := manager.ManagedExecutableTrust("calibre", executable)
	if trust.Status != AuditVerified || trust.Signer != receipt.Signer || trust.Verification != "pinned_artifact" || trust.VerificationReceipt != receipt.VerificationReceipt || trust.ReceiptPath == "" {
		t.Fatalf("unexpected Calibre executable trust: %+v", trust)
	}
	other := filepath.Join(t.TempDir(), filepath.Base(executable))
	if err := os.WriteFile(other, []byte("copy"), 0o700); err != nil {
		t.Fatal(err)
	}
	if trust := manager.ManagedExecutableTrust("calibre", other); trust.Status != AuditBlocked {
		t.Fatalf("out-of-receipt executable was accepted: %+v", trust)
	}

	if err := os.WriteFile(executable, []byte("tampered calibre executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	digest, err := hashFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	receipt.Files = []FileReceipt{{Path: receipt.Files[0].Path, SHA256: digest}}
	rewritten, err := payloadDigest(receipt.Files)
	if err != nil {
		t.Fatal(err)
	}
	receipt.PayloadSHA256 = rewritten
	writeReceipt(t, manager, receipt)
	report = manager.Audit("calibre", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "manifest_binding", AuditBlocked) {
		t.Fatalf("rewritten Calibre receipt was not blocked: %#v", report)
	}
	if dirs := freshBinDirs(t, manager, "calibre"); len(dirs) != 0 {
		t.Fatalf("rewritten receipt was exposed to discovery: %#v", dirs)
	}

	receipt.PayloadSHA256 = manifest.Entries[0].PayloadSHA256
	writeReceipt(t, manager, receipt)
	report = manager.Audit("calibre", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked || !hasFinding(report, "files", AuditBlocked) || !strings.Contains(strings.Join(findingMessages(report), " "), "pinned manifest") {
		t.Fatalf("payload that only matches its rewritten receipt was not blocked: %#v", report)
	}
}

func TestBinDirsForAuditsOnlyTheRequestedManagedEngine(t *testing.T) {
	manager := newAuditTestManager(t)
	receipt := writeAuditFixture(t, manager)
	dirs := manager.BinDirsFor(receipt.Engine)
	if len(dirs) != 1 {
		t.Fatalf("verified engine directory was not returned: %#v", dirs)
	}
	want := filepath.Join(manager.root, "managed", receipt.Engine, receipt.Version, "bin")
	if filepath.Clean(dirs[0]) != filepath.Clean(want) {
		t.Fatalf("managed directory = %q, want %q", dirs[0], want)
	}
	if unrelated := manager.BinDirsFor("calibre"); len(unrelated) != 0 {
		t.Fatalf("missing unrelated engine returned directories: %#v", unrelated)
	}
}

func TestInvalidateManagedAuditRefreshesDependencyChanges(t *testing.T) {
	manager := newAuditTestManager(t)
	if dirs := manager.BinDirsFor("ffmpeg"); len(dirs) != 0 {
		t.Fatalf("missing engine returned directories: %#v", dirs)
	}
	writeAuditFixture(t, manager)
	if dirs := manager.BinDirsFor("ffmpeg"); len(dirs) != 0 {
		t.Fatalf("cached audit changed without invalidation: %#v", dirs)
	}
	manager.InvalidateManagedAudit("ffmpeg")
	if dirs := manager.BinDirsFor("ffmpeg"); len(dirs) != 1 {
		t.Fatalf("invalidated audit did not refresh: %#v", dirs)
	}
}

func TestAuditBlocksUnpinnedOrTamperedCalibre(t *testing.T) {
	for _, version := range []string{"9.9.0", "9.11.0", "9.14.0", "9.15.0", "9.16.0", "9.18.0", "9.19.0", "9.20.0"} {
		manager := newAuditTestManager(t)
		writeLegacyCalibreReceipt(t, manager, version)
		if report := manager.Audit("calibre", ExternalEngine{Managed: true}); report.Status != AuditBlocked || !hasFinding(report, "manifest_binding", AuditBlocked) {
			t.Fatalf("unpinned Calibre %s was not blocked: %#v", version, report)
		}
	}
	manager := newAuditTestManager(t)
	_, executable := writeLegacyCalibreReceipt(t, manager, "9.17.0")
	if err := os.WriteFile(executable, []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	report := manager.Audit("calibre", ExternalEngine{Managed: true})
	if report.Status != AuditBlocked {
		t.Fatalf("tampered Calibre was not blocked: %#v", report)
	}
	if !hasFinding(report, "manifest_binding", AuditBlocked) && !hasFinding(report, "files", AuditBlocked) {
		t.Fatalf("tampered Calibre was blocked for an unrelated reason: %#v", report)
	}
}

func TestCalibreManifestRequiresStableOfficialAttestedBuild(t *testing.T) {
	base := Entry{
		Engine: "calibre", Version: "9.21.0", OS: "windows", Arch: "amd64",
		URL:    "https://download.calibre-ebook.com/9.21.0/calibre-9.21.0.zip",
		Source: "https://download.calibre-ebook.com/9.21.0/release", SHA256: strings.Repeat("a", 64),
		Archive: "zip", Executables: []string{"ebook-convert.exe"}, License: "GPL-3.0-only",
		Signer: "Kovid Goyal", Verification: "pinned_artifact", VerificationReceipt: "recorded-certificate-sha256:" + strings.Repeat("c", 64),
		PayloadSHA256: strings.Repeat("d", 64),
	}
	if err := validateEntry(base); err != nil {
		t.Fatalf("valid Calibre manifest rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Entry){
		"old": func(entry *Entry) {
			entry.Version = "9.16.0"
			entry.URL = strings.Replace(entry.URL, "9.21.0", "9.16.0", -1)
			entry.Source = strings.Replace(entry.Source, "9.21.0", "9.16.0", -1)
		},
		"previous floor": func(entry *Entry) {
			entry.Version = "9.20.0"
			entry.URL = strings.Replace(entry.URL, "9.21.0", "9.20.0", -1)
			entry.Source = strings.Replace(entry.Source, "9.21.0", "9.20.0", -1)
		},
		"prerelease": func(entry *Entry) {
			entry.Version = "9.21.0-rc1"
			entry.URL = strings.Replace(entry.URL, "9.21.0", "9.21.0-rc1", -1)
			entry.Source = strings.Replace(entry.Source, "9.21.0", "9.21.0-rc1", -1)
		},
		"no signer":                func(entry *Entry) { entry.Signer = "" },
		"no verification receipt":  func(entry *Entry) { entry.VerificationReceipt = "" },
		"official signature label": func(entry *Entry) { entry.Verification = "official_signature" },
		"authenticode prefix": func(entry *Entry) {
			entry.VerificationReceipt = "authenticode-sha256:" + strings.Repeat("c", 64)
		},
		"no payload digest": func(entry *Entry) { entry.PayloadSHA256 = "" },
		"bad source": func(entry *Entry) {
			entry.URL = "https://attacker.invalid/9.21.0/calibre.zip"
			entry.Source = "https://attacker.invalid/9.21.0/release"
		},
	} {
		t.Run(name, func(t *testing.T) {
			entry := base
			mutate(&entry)
			if err := validateEntry(entry); err == nil {
				t.Fatal("unsafe Calibre manifest was accepted")
			}
		})
	}
}

func TestBuiltInAdvisoryReviewIsFreshAtBuildTime(t *testing.T) {
	database, err := loadAdvisories(builtInAdvisories)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := time.Parse("2006-01-02", database.Updated)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(updated); age > 45*24*time.Hour {
		t.Fatalf("dependency advisory review is stale by %s; review Calibre advisories and update the receipt policy before release", age.Round(time.Hour))
	}
	found := false
	for _, advisory := range database.Entries {
		if advisory.ID == "CVE-2026-53511" && advisory.Engine == "calibre" && advisory.AffectedBelow == "9.10.0" && advisory.Action == "block" {
			found = true
		}
	}
	if !found {
		t.Fatal("CVE-2026-53511 minimum-version policy is missing")
	}
	required := map[string]string{
		"CVE-2026-73248":      "9.12.0",
		"CVE-2026-73249":      "9.12.0",
		"GHSA-8rcp-ffwf-rf64": "9.14.0",
		"GHSA-36r8-fcxw-vmjh": "9.14.0",
		"GHSA-p822-wwqx-p8q5": "9.14.0",
		"GHSA-hxg6-6p6q-j7h7": "9.14.0",
		"GHSA-qp96-hggr-hw3g": "9.14.0",
		"GHSA-878g-j7cg-mqvr": "9.14.0",
		"GHSA-p6rh-fpfg-37w2": "9.15.0",
		"GHSA-j83h-w5r3-c5gh": "9.16.0",
		"GHSA-p6vv-c8p7-3gq5": "9.16.0",
		"GHSA-gr6x-pmw6-7mv2": "9.17.0",
		"GHSA-j84x-7j7f-vwx9": "9.17.0",
		"GHSA-j37g-5m8g-28gm": "9.17.0",
		"GHSA-xw2w-f6fw-hpxf": "9.17.0",
		"GHSA-68wg-qw9g-48j2": "9.17.0",
		"GHSA-jcjq-mph4-hxr5": "9.18.0",
		"GHSA-v39g-3vvj-2hqx": "9.19.0",
		"GHSA-gp53-6g94-c8m2": "9.21.0",
		"GHSA-g2xc-xvm8-fvq5": "9.21.0",
		"GHSA-95rp-798f-9c45": "9.21.0",
	}
	for _, advisory := range database.Entries {
		floor, ok := required[advisory.ID]
		if !ok {
			continue
		}
		if advisory.Engine != "calibre" || advisory.AffectedBelow != floor || advisory.Action != "block" {
			t.Fatalf("advisory %s policy = engine %s below %s action %s", advisory.ID, advisory.Engine, advisory.AffectedBelow, advisory.Action)
		}
		delete(required, advisory.ID)
	}
	if len(required) != 0 {
		t.Fatalf("advisory review is missing entries: %#v", required)
	}
}

func TestImmutableSourcePolicyRejectsMutableOrMismatchedSources(t *testing.T) {
	base := Entry{
		Engine:      "ffmpeg",
		Version:     "8.1.2",
		OS:          "windows",
		Arch:        "amd64",
		URL:         "https://downloads.example/ffmpeg/8.1.2/ffmpeg.zip",
		SHA256:      strings.Repeat("a", 64),
		Archive:     "zip",
		Executables: []string{"ffmpeg.exe", "ffprobe.exe"},
		Source:      "https://downloads.example/ffmpeg/8.1.2",
		License:     "test",
	}
	if err := validateEntry(base); err != nil {
		t.Fatalf("valid pinned source rejected: %v", err)
	}

	mutable := base
	mutable.URL = "https://downloads.example/ffmpeg/latest/ffmpeg.zip"
	if err := validateEntry(mutable); err == nil {
		t.Fatal("latest artifact URL was accepted")
	}

	mismatched := base
	mismatched.Source = "https://attacker.example/ffmpeg/8.1.2"
	if err := validateEntry(mismatched); err == nil {
		t.Fatal("mismatched publisher source was accepted")
	}

	unsafeVersion := base
	unsafeVersion.Version = ".."
	if err := validateEntry(unsafeVersion); err == nil {
		t.Fatal("path-escaping version was accepted")
	}

	versionSubstring := base
	versionSubstring.URL = "https://downloads.example/ffmpeg/18.1.20/ffmpeg.zip"
	if err := validateEntry(versionSubstring); err == nil {
		t.Fatal("non-exact version substring was accepted")
	}
}

func TestLoadAdvisoriesRejectsMalformedData(t *testing.T) {
	if _, err := loadAdvisories([]byte(`{"schema_version":1,"updated":"not-a-date","entries":[]}`)); err == nil {
		t.Fatal("invalid advisory update date was accepted")
	}
}

func newAuditTestManager(t *testing.T) *Manager {
	t.Helper()
	manager := NewManager(t.TempDir())
	manager.now = func() time.Time {
		return time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	}
	return manager
}

func writeAuditFixture(t *testing.T, manager *Manager) Receipt {
	t.Helper()
	engine := "ffmpeg"
	version := "8.1.2"
	relative := filepath.Join("bin", "ffmpeg.exe")
	finalDir := filepath.Join(manager.root, "managed", engine, version)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(finalDir, relative)), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(finalDir, relative)
	if err := os.WriteFile(target, []byte("verified executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	digest, err := hashFile(target)
	if err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{
		Engine:        engine,
		Version:       version,
		InstalledAt:   manager.now().UTC().Format(time.RFC3339),
		ArtifactURL:   "https://downloads.example/ffmpeg/8.1.2/ffmpeg.zip",
		Source:        "https://downloads.example/ffmpeg/8.1.2",
		License:       "test",
		SHA256:        strings.Repeat("a", 64),
		ManifestTrust: TrustRepository,
		Executables:   []string{relative},
		Files:         []FileReceipt{{Path: relative, SHA256: digest}},
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manager.root, "managed", engine, "current.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func syntheticCalibreManifest(t *testing.T, manager *Manager) (Manifest, []byte) {
	t.Helper()
	relative := filepath.ToSlash(filepath.Join("bin", "ebook-convert.exe"))
	target := filepath.Join(manager.root, "managed", "calibre", "9.21.0", filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("verified calibre executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := collectFileReceipts(filepath.Dir(filepath.Dir(target)))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := payloadDigest(files)
	if err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{
		SchemaVersion: 1,
		Updated:       "2026-12-26",
		trust:         TrustRepository,
		Entries: []Entry{{
			Engine: "calibre", Version: "9.21.0", OS: "windows", Arch: "amd64",
			URL: "https://download.calibre-ebook.com/9.21.0/calibre-portable-installer-9.21.0.exe", SHA256: strings.Repeat("b", 64),
			Archive: "calibre-portable", Executables: []string{"ebook-convert.exe"},
			Source: "https://download.calibre-ebook.com/9.21.0/", License: "GPL-3.0-only",
			Signer: "Kovid Goyal", Verification: "pinned_artifact",
			VerificationReceipt: "recorded-certificate-sha256:" + strings.Repeat("c", 64),
			PayloadSHA256:       digest,
		}},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return manifest, raw
}

func writeCalibreAuditFixture(t *testing.T, manager *Manager, manifest Manifest, raw []byte, contents string) (Receipt, string) {
	t.Helper()
	entry := manifest.Entries[0]
	relative := filepath.Join("bin", "ebook-convert.exe")
	finalDir := filepath.Join(manager.root, "managed", "calibre", entry.Version)
	target := filepath.Join(finalDir, relative)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := collectFileReceipts(finalDir)
	if err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{
		Engine: entry.Engine, Version: entry.Version, InstalledAt: manager.now().UTC().Format(time.RFC3339),
		ArtifactURL: entry.URL, Source: entry.Source, License: entry.License,
		SHA256: entry.SHA256, ManifestTrust: TrustRepository,
		Executables: []string{relative}, Files: files,
		Signer: entry.Signer, Verification: entry.Verification, VerificationReceipt: entry.VerificationReceipt,
		ManifestSHA256: pinnedManifestSHA256(raw), PayloadSHA256: strings.ToLower(entry.PayloadSHA256),
	}
	writeReceipt(t, manager, receipt)
	return receipt, target
}

func writeLegacyCalibreReceipt(t *testing.T, manager *Manager, version string) (Receipt, string) {
	t.Helper()
	relative := filepath.Join("bin", "ebook-convert.exe")
	finalDir := filepath.Join(manager.root, "managed", "calibre", version)
	target := filepath.Join(finalDir, relative)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("verified calibre executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	digest, err := hashFile(target)
	if err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{
		Engine: "calibre", Version: version, InstalledAt: manager.now().UTC().Format(time.RFC3339),
		ArtifactURL: "https://download.calibre-ebook.com/" + version + "/calibre-" + version + ".zip",
		Source:      "https://download.calibre-ebook.com/" + version + "/release", License: "GPL-3.0-only",
		SHA256: strings.Repeat("b", 64), ManifestTrust: TrustRepository,
		Executables: []string{relative}, Files: []FileReceipt{{Path: relative, SHA256: digest}},
		Signer: "Kovid Goyal", Verification: "official_signature", VerificationReceipt: "signature-sha256:" + strings.Repeat("c", 64),
	}
	writeReceipt(t, manager, receipt)
	return receipt, target
}

func writeReceipt(t *testing.T, manager *Manager, receipt Receipt) {
	t.Helper()
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manager.root, "managed", receipt.Engine, "current.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func freshBinDirs(t *testing.T, manager *Manager, engine string) []string {
	t.Helper()
	manager.InvalidateManagedAudit(engine)
	return manager.BinDirsFor(engine)
}

func findingMessages(report AuditReport) []string {
	messages := make([]string, 0, len(report.Findings))
	for _, finding := range report.Findings {
		messages = append(messages, finding.Message)
	}
	return messages
}

func hasFinding(report AuditReport, check string, status AuditStatus) bool {
	for _, finding := range report.Findings {
		if finding.Check == check && finding.Status == status {
			return true
		}
	}
	return false
}
