package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractCandidateAcceptsExactZIPAndTarLayouts(t *testing.T) {
	t.Run("zip", func(t *testing.T) {
		root := "file2x_v1.2.3_windows_amd64"
		archive := testZip(t, map[string]zipTestEntry{
			root + "/":                          {directory: true},
			root + "/file2x.exe":                {content: []byte("windows candidate")},
			root + "/LICENSE":                   {content: []byte("license")},
			root + "/README.md":                 {content: []byte("readme")},
			root + "/THIRD_PARTY_NOTICES.md":    {content: []byte("notices")},
			root + "/LICENSES/":                 {directory: true},
			root + "/LICENSES/Apache-2.0.txt":   {content: []byte("apache")},
			root + "/LICENSES/BSD-3-Clause.txt": {content: []byte("bsd")},
			root + "/LICENSES/Go.txt":           {content: []byte("go")},
		})
		archivePath := filepath.Join(t.TempDir(), "release.zip")
		if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
			t.Fatal(err)
		}
		candidate := filepath.Join(t.TempDir(), "file2x.exe")
		if err := extractCandidate(archivePath, candidate, "windows", "amd64", "v1.2.3"); err != nil {
			t.Fatal(err)
		}
		if content, err := os.ReadFile(candidate); err != nil || string(content) != "windows candidate" {
			t.Fatalf("unexpected candidate %q, %v", content, err)
		}
	})

	t.Run("tar.gz", func(t *testing.T) {
		root := "file2x_v1.2.3_linux_arm64"
		archive := testTarGZ(t, []tarTestEntry{
			{name: root + "/", kind: tar.TypeDir, mode: 0o755},
			{name: root + "/file2x", content: []byte("unix candidate"), kind: tar.TypeReg, mode: 0o755},
			{name: root + "/LICENSE", content: []byte("license"), kind: tar.TypeReg, mode: 0o644},
			{name: root + "/README.md", content: []byte("readme"), kind: tar.TypeReg, mode: 0o644},
			{name: root + "/THIRD_PARTY_NOTICES.md", content: []byte("notices"), kind: tar.TypeReg, mode: 0o644},
			{name: root + "/LICENSES/", kind: tar.TypeDir, mode: 0o755},
			{name: root + "/LICENSES/Apache-2.0.txt", content: []byte("apache"), kind: tar.TypeReg, mode: 0o644},
			{name: root + "/LICENSES/BSD-3-Clause.txt", content: []byte("bsd"), kind: tar.TypeReg, mode: 0o644},
			{name: root + "/LICENSES/Go.txt", content: []byte("go"), kind: tar.TypeReg, mode: 0o644},
		})
		archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
		if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
			t.Fatal(err)
		}
		candidate := filepath.Join(t.TempDir(), "file2x")
		if err := extractCandidate(archivePath, candidate, "linux", "arm64", "v1.2.3"); err != nil {
			t.Fatal(err)
		}
		if content, err := os.ReadFile(candidate); err != nil || string(content) != "unix candidate" {
			t.Fatalf("unexpected candidate %q, %v", content, err)
		}
	})
}

func TestExtractCandidateRejectsEachMissingRequiredPackageEntry(t *testing.T) {
	root := "file2x_v1.2.3_windows_amd64"
	for _, missing := range []string{
		root + "/",
		root + "/file2x.exe",
		root + "/LICENSE",
		root + "/README.md",
		root + "/THIRD_PARTY_NOTICES.md",
		root + "/LICENSES/",
		root + "/LICENSES/Apache-2.0.txt",
		root + "/LICENSES/BSD-3-Clause.txt",
		root + "/LICENSES/Go.txt",
	} {
		t.Run(strings.TrimPrefix(missing, root+"/"), func(t *testing.T) {
			entries := completeZIPPackage(root, "file2x.exe")
			delete(entries, missing)
			archivePath := filepath.Join(t.TempDir(), "release.zip")
			if err := os.WriteFile(archivePath, testZip(t, entries), 0o600); err != nil {
				t.Fatal(err)
			}
			candidate := filepath.Join(t.TempDir(), "file2x.exe")
			if err := extractCandidate(archivePath, candidate, "windows", "amd64", "v1.2.3"); err == nil {
				t.Fatalf("expected archive missing %q to be rejected", missing)
			}
			if _, err := os.Lstat(candidate); !os.IsNotExist(err) {
				t.Fatalf("rejected archive left a candidate behind: %v", err)
			}
		})
	}
}

func TestExtractCandidateRejectsUnsafePathBeforeCompletenessCheck(t *testing.T) {
	root := "file2x_v1.2.3_linux_amd64"
	archive := testTarGZ(t, []tarTestEntry{
		{name: root + "/", kind: tar.TypeDir, mode: 0o755},
		{name: root + "/file2x", content: []byte("candidate"), kind: tar.TypeReg, mode: 0o755},
		{name: root + "/../outside", content: []byte("unsafe"), kind: tar.TypeReg, mode: 0o644},
	})
	archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	err := extractCandidate(archivePath, filepath.Join(t.TempDir(), "file2x"), "linux", "amd64", "v1.2.3")
	if err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("expected unsafe path rejection, got %v", err)
	}
}

func TestExtractCandidateRejectsMaliciousOrMalformedArchives(t *testing.T) {
	root := "file2x_v1.2.3_windows_amd64"
	tests := map[string][]byte{
		"traversal": testZip(t, map[string]zipTestEntry{
			root + "/":           {directory: true},
			root + "/file2x.exe": {content: []byte("candidate")},
			root + "/LICENSE":    {content: []byte("license")},
			root + "/README.md":  {content: []byte("readme")},
			root + "/../evil":    {content: []byte("evil")},
		}),
		"symlink": testZip(t, map[string]zipTestEntry{
			root + "/":           {directory: true},
			root + "/file2x.exe": {content: []byte("target"), mode: os.ModeSymlink | 0o777},
			root + "/LICENSE":    {content: []byte("license")},
			root + "/README.md":  {content: []byte("readme")},
		}),
		"unexpected file": testZip(t, map[string]zipTestEntry{
			root + "/":           {directory: true},
			root + "/file2x.exe": {content: []byte("candidate")},
			root + "/LICENSE":    {content: []byte("license")},
			root + "/README.md":  {content: []byte("readme")},
			root + "/extra":      {content: []byte("extra")},
		}),
		"missing file": testZip(t, map[string]zipTestEntry{
			root + "/":           {directory: true},
			root + "/file2x.exe": {content: []byte("candidate")},
			root + "/LICENSE":    {content: []byte("license")},
		}),
		"missing root directory": testZip(t, map[string]zipTestEntry{
			root + "/file2x.exe": {content: []byte("candidate")},
			root + "/LICENSE":    {content: []byte("license")},
			root + "/README.md":  {content: []byte("readme")},
		}),
		"malformed": []byte("not a zip archive"),
	}
	for name, archive := range tests {
		t.Run(name, func(t *testing.T) {
			archivePath := filepath.Join(t.TempDir(), "release.zip")
			if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
				t.Fatal(err)
			}
			candidate := filepath.Join(t.TempDir(), "file2x.exe")
			if err := extractCandidate(archivePath, candidate, "windows", "amd64", "v1.2.3"); err == nil {
				t.Fatal("expected malicious archive rejection")
			}
			if _, err := os.Lstat(candidate); !os.IsNotExist(err) {
				t.Fatalf("rejected archive left a candidate behind: %v", err)
			}
		})
	}
}

func TestExtractCandidateRejectsTarWithoutPackageRoot(t *testing.T) {
	root := "file2x_v1.2.3_linux_amd64"
	archive := testTarGZ(t, []tarTestEntry{
		{name: root + "/file2x", content: []byte("candidate"), kind: tar.TypeReg, mode: 0o755},
		{name: root + "/LICENSE", content: []byte("license"), kind: tar.TypeReg, mode: 0o644},
		{name: root + "/README.md", content: []byte("readme"), kind: tar.TypeReg, mode: 0o644},
	})
	archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
	if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractCandidate(archivePath, filepath.Join(t.TempDir(), "file2x"), "linux", "amd64", "v1.2.3"); err == nil {
		t.Fatal("expected root-less tar archive rejection")
	}
}

func TestExtractCandidateRejectsTarLinksAndNonExecutableCandidate(t *testing.T) {
	root := "file2x_v1.2.3_linux_amd64"
	for name, entry := range map[string]tarTestEntry{
		"symlink":        {name: root + "/file2x", content: []byte("target"), kind: tar.TypeSymlink, mode: 0o777},
		"not executable": {name: root + "/file2x", content: []byte("candidate"), kind: tar.TypeReg, mode: 0o644},
	} {
		t.Run(name, func(t *testing.T) {
			archive := testTarGZ(t, []tarTestEntry{
				{name: root + "/", kind: tar.TypeDir, mode: 0o755},
				entry,
				{name: root + "/LICENSE", content: []byte("license"), kind: tar.TypeReg, mode: 0o644},
				{name: root + "/README.md", content: []byte("readme"), kind: tar.TypeReg, mode: 0o644},
			})
			archivePath := filepath.Join(t.TempDir(), "release.tar.gz")
			if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := extractCandidate(archivePath, filepath.Join(t.TempDir(), "file2x"), "linux", "amd64", "v1.2.3"); err == nil {
				t.Fatal("expected unsafe tar rejection")
			}
		})
	}
}

type tarTestEntry struct {
	name    string
	content []byte
	kind    byte
	mode    int64
}

func completeZIPPackage(root, executable string) map[string]zipTestEntry {
	return map[string]zipTestEntry{
		root + "/":                          {directory: true},
		root + "/" + executable:             {content: []byte("candidate")},
		root + "/LICENSE":                   {content: []byte("license")},
		root + "/README.md":                 {content: []byte("readme")},
		root + "/THIRD_PARTY_NOTICES.md":    {content: []byte("notices")},
		root + "/LICENSES/":                 {directory: true},
		root + "/LICENSES/Apache-2.0.txt":   {content: []byte("apache")},
		root + "/LICENSES/BSD-3-Clause.txt": {content: []byte("bsd")},
		root + "/LICENSES/Go.txt":           {content: []byte("go")},
	}
}

func testTarGZ(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Typeflag: entry.kind, Mode: entry.mode, Size: int64(len(entry.content))}
		if entry.kind == tar.TypeSymlink {
			header.Linkname = strings.TrimSpace(string(entry.content))
			header.Size = 0
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if entry.kind == tar.TypeReg {
			if _, err := tarWriter.Write(entry.content); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestZIPDuplicateEntryIsRejected(t *testing.T) {
	root := "file2x_v1.2.3_windows_amd64"
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range []string{root + "/file2x.exe", root + "/file2x.exe", root + "/LICENSE", root + "/README.md"} {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte("content"))
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "release.zip")
	if err := os.WriteFile(archivePath, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractCandidate(archivePath, filepath.Join(t.TempDir(), "file2x.exe"), "windows", "amd64", "v1.2.3"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate rejection, got %v", err)
	}
}
