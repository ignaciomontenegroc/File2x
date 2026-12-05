package update

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestReleaseWorkflowMatchesUpdaterAssetContract(t *testing.T) {
	workflow := readRepositoryFile(t, ".github", "workflows", "release.yml")
	for _, required := range []string{
		"tags:\n      - 'v*'",
		`run: '[[ "$GITHUB_REPOSITORY" == "ignaciomontenegroc/File2x" ]]'`,
		`run: '[[ "$GITHUB_REF_NAME" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]'`,
		`run: '[[ "$GITHUB_SHA" == "$(git rev-parse origin/main)" ]]'`,
		"fetch-depth: 0",
		"persist-credentials: false",
		"quality:\n    needs: validate\n    permissions:\n      contents: read\n      pull-requests: read\n    uses: ./.github/workflows/ci.yml",
		"validate:\n    runs-on: ubuntu-latest\n    permissions:\n      contents: read",
		"build:\n    needs: quality",
		"publish:\n    needs: build",
		"            --draft",
		`gh release edit "$GITHUB_REF_NAME" --repo "$GITHUB_REPOSITORY" --draft=false`,
		`package_name="file2x_${GITHUB_REF_NAME}_${GOOS}_${GOARCH}"`,
		`-o "${package_dir}/file2x${SUFFIX}" ./cmd/file2x`,
		`mkdir -p "$package_dir/LICENSES"`,
		`cp LICENSE README.md THIRD_PARTY_NOTICES.md "$package_dir/"`,
		`cp LICENSES/Apache-2.0.txt LICENSES/BSD-3-Clause.txt LICENSES/Go.txt "$package_dir/LICENSES/"`,
		`find "$package_name" -print | LC_ALL=C sort | zip -X -q "${package_name}.zip" -@`,
		`tar --sort=name --format=ustar --mtime="@${SOURCE_DATE_EPOCH}"`,
		`--owner=0 --group=0 --numeric-owner`,
		`export LC_ALL SOURCE_DATE_EPOCH TZ`,
		`export LC_ALL=C`,
		`sha256sum file2x_* > SHA256SUMS`,
		`cosign sign-blob --yes --bundle SHA256SUMS.sigstore.json SHA256SUMS`,
		`cosign verify-blob`,
		`--certificate-oidc-issuer https://token.actions.githubusercontent.com`,
		`--certificate-identity "https://github.com/ignaciomontenegroc/File2x/.github/workflows/release.yml@$GITHUB_REF"`,
		`public_version="${GITHUB_REF_NAME#v}"`,
		`public_version="${public_version%.0}"`,
		`-buildvcs=false`,
		`-X main.publicVersion=${public_version}`,
		`-X main.releaseVersion=${GITHUB_REF_NAME}`,
		`[[ "$human_version" == "file2x version ${public_version}" ]]`,
		`. == {"ok":true,"command":"version","data":{"version":$version}}`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("release workflow drifted from updater contract; missing %q", required)
		}
	}
	for _, forbidden := range []string{"main.commit", "main.date", "build_date="} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("release workflow exposes unused provenance; found %q", forbidden)
		}
	}
	for _, platform := range []struct {
		goos, goarch, archive string
	}{
		{goos: "windows", goarch: "amd64", archive: "zip"},
		{goos: "darwin", goarch: "amd64", archive: "tar.gz"},
		{goos: "darwin", goarch: "arm64", archive: "tar.gz"},
		{goos: "linux", goarch: "amd64", archive: "tar.gz"},
		{goos: "linux", goarch: "arm64", archive: "tar.gz"},
	} {
		block := "- goos: " + platform.goos + "\n            goarch: " + platform.goarch
		if !strings.Contains(workflow, block) {
			t.Fatalf("release workflow is missing %s/%s", platform.goos, platform.goarch)
		}
		archiveName, _, err := assetContract(platform.goos, platform.goarch, "v1.2.3")
		if err != nil || !strings.HasSuffix(archiveName, "."+platform.archive) {
			t.Fatalf("updater asset contract disagrees for %s/%s: %s, %v", platform.goos, platform.goarch, archiveName, err)
		}
	}
	if strings.Count(workflow, "- goos:") != 5 {
		t.Fatalf("release workflow target count drifted: found %d", strings.Count(workflow, "- goos:"))
	}
}

func TestWorkflowActionsArePinnedToReviewedCommits(t *testing.T) {
	want := map[string]string{
		"actions/checkout":          "3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
		"actions/setup-go":          "b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7.0.0",
		"actions/upload-artifact":   "cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2",
		"actions/download-artifact": "9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2",
		"sigstore/cosign-installer": "756fe2d284c7292c4e9b62c8a28f1e5629c59532 # v4.1.3",
		"gitleaks/gitleaks-action":  "e0c47f4f8be36e29cdc102c57e68cb5cbf0e8d1e # v3.0.0",
	}
	counts := map[string]int{}
	linePattern := regexp.MustCompile(`^\s*- uses: ([^@[:space:]]+)@([0-9a-f]{40}) # (v[^[:space:]]+)$`)
	for _, workflowName := range []string{"ci.yml", "release.yml"} {
		workflow := readRepositoryFile(t, ".github", "workflows", workflowName)
		for lineNumber, line := range strings.Split(workflow, "\n") {
			if !strings.Contains(line, "- uses:") {
				continue
			}
			match := linePattern.FindStringSubmatch(line)
			if match == nil {
				t.Fatalf("%s:%d action is not pinned to a full SHA with version comment: %s", workflowName, lineNumber+1, line)
			}
			action := match[1]
			if match[2]+" # "+match[3] != want[action] {
				t.Fatalf("%s:%d has an unreviewed pin for %s", workflowName, lineNumber+1, action)
			}
			counts[action]++
		}
	}
	wantCounts := map[string]int{
		"actions/checkout":          5,
		"gitleaks/gitleaks-action":  1,
		"actions/setup-go":          3,
		"actions/upload-artifact":   1,
		"actions/download-artifact": 1,
		"sigstore/cosign-installer": 1,
	}
	for action, wantCount := range wantCounts {
		if counts[action] != wantCount {
			t.Fatalf("%s action count = %d, want %d", action, counts[action], wantCount)
		}
	}
}

func TestReleaseSecurityContract(t *testing.T) {
	ci := readRepositoryFile(t, ".github", "workflows", "ci.yml")
	if !strings.Contains(ci, "workflow_call:") {
		t.Fatal("CI must remain callable from the release gate")
	}
	security := readRepositoryFile(t, "docs", "SECURITY.md")
	for _, required := range []string{
		`^https://github\.com/ignaciomontenegroc/File2x/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$`,
		`https://github.com/ignaciomontenegroc/File2x/security/advisories/new`,
		`Private vulnerability reporting`,
	} {
		if !strings.Contains(security, required) {
			t.Fatalf("security documentation drifted from the release contract; missing %q", required)
		}
	}
	if strings.Contains(security, "ignaciomontenegroc/file2x/.github/workflows/release.yml") {
		t.Fatal("Sigstore identity uses non-canonical repository case")
	}
}

func TestPackagedDependencyLicenseTextsAreComplete(t *testing.T) {
	for _, license := range []struct {
		name    string
		markers []string
	}{
		{
			name: "Apache-2.0.txt",
			markers: []string{
				"Apache License",
				"Version 2.0, January 2004",
				"1. Definitions.",
				"9. Accepting Warranty or Additional Liability.",
				"END OF TERMS AND CONDITIONS",
			},
		},
		{
			name: "BSD-3-Clause.txt",
			markers: []string{
				"Redistribution and use in source and binary forms",
				"Neither the name of Google Inc. nor the names of its",
				"contributors may be used to endorse or promote products",
				"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS",
			},
		},
		{
			name: "Go.txt",
			markers: []string{
				"Copyright 2009 The Go Authors.",
				"Redistribution and use in source and binary forms",
				"Neither the name of Google LLC nor the names of its",
				"THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS",
			},
		},
	} {
		text := readRepositoryFile(t, "LICENSES", license.name)
		for _, marker := range license.markers {
			if !strings.Contains(text, marker) {
				t.Fatalf("%s is incomplete; missing %q", license.name, marker)
			}
		}
	}
}

func TestPackagedThirdPartyCopyrightNotices(t *testing.T) {
	notices := readRepositoryFile(t, "THIRD_PARTY_NOTICES.md")
	for _, attribution := range []string{
		"Copyright 2013-2023 The Cobra Authors",
		"Copyright 2022 Alan Shreve (@inconshreveable)",
	} {
		if !strings.Contains(notices, attribution) {
			t.Errorf("THIRD_PARTY_NOTICES.md is missing %q", attribution)
		}
	}
}

func readRepositoryFile(t *testing.T, elements ...string) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate release contract test")
	}
	root := filepath.Join(filepath.Dir(source), "..", "..")
	data, err := os.ReadFile(filepath.Join(append([]string{root}, elements...)...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}
