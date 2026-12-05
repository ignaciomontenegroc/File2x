//go:build windows

package update

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsInstallerStagesValidatedDetachedHelper(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	candidate := filepath.Join(t.TempDir(), "candidate.exe")
	if err := os.WriteFile(target, []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candidate, []byte("candidate"), 0o700); err != nil {
		t.Fatal(err)
	}
	candidateSHA256, err := hashFile(candidate)
	if err != nil {
		t.Fatal(err)
	}
	originalLauncher := launchDetachedUpdateHelper
	defer func() { launchDetachedUpdateHelper = originalLauncher }()
	var helper string
	var args []string
	launchDetachedUpdateHelper = func(path string, values []string) error {
		helper = path
		args = append([]string(nil), values...)
		return nil
	}
	status, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(helper)
	if status != StatusStaged || filepath.Dir(helper) != directory || !strings.HasPrefix(strings.ToLower(filepath.Base(helper)), ".file2x-update-helper-") {
		t.Fatalf("unexpected helper staging: status=%s helper=%s", status, helper)
	}
	if len(args) != 6 || args[0] != applyHelperCommand || args[2] != target || args[3] != helper {
		t.Fatalf("unexpected typed helper arguments: %q", args)
	}
	content, err := os.ReadFile(helper)
	if err != nil || !bytes.Equal(content, []byte("candidate")) {
		t.Fatalf("unexpected helper bytes %q, %v", content, err)
	}
	if original, _ := os.ReadFile(target); string(original) != "original" {
		t.Fatalf("staging changed the running executable: %q", original)
	}
}

func TestWindowsInstallerCleansStagingWhenLaunchFails(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	candidate := filepath.Join(t.TempDir(), "candidate.exe")
	_ = os.WriteFile(target, []byte("original"), 0o700)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	candidateSHA256, _ := hashFile(candidate)
	originalLauncher := launchDetachedUpdateHelper
	defer func() { launchDetachedUpdateHelper = originalLauncher }()
	launchDetachedUpdateHelper = func(string, []string) error { return errors.New("start failed") }
	if _, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256); err == nil {
		t.Fatal("expected launch failure")
	}
	matches, err := filepath.Glob(filepath.Join(directory, ".file2x-update-helper-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("failed launch left helper files: %v, %v", matches, err)
	}
}

func TestWindowsInstallerStopsBeforeLaunchWhenContextExpiresDuringStaging(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	candidate := filepath.Join(t.TempDir(), "candidate.exe")
	_ = os.WriteFile(target, []byte("original"), 0o700)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	candidateSHA256, _ := hashFile(candidate)
	ctx, cancel := context.WithCancel(context.Background())
	originalStage := stageWindowsHelper
	originalLauncher := launchDetachedUpdateHelper
	defer func() {
		stageWindowsHelper = originalStage
		launchDetachedUpdateHelper = originalLauncher
	}()
	stageWindowsHelper = func(source, targetDirectory, pattern string, mode os.FileMode) (string, error) {
		path, err := copyToTemp(source, targetDirectory, pattern, mode)
		cancel()
		return path, err
	}
	launched := false
	launchDetachedUpdateHelper = func(string, []string) error {
		launched = true
		return nil
	}
	if _, err := (platformInstaller{}).Install(ctx, candidate, target, candidateSHA256); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if launched {
		t.Fatal("helper launched after context cancellation")
	}
	matches, _ := filepath.Glob(filepath.Join(directory, ".file2x-update-helper-*"))
	if len(matches) != 0 {
		t.Fatalf("canceled staging left helper files: %v", matches)
	}
}

func TestReplaceFileTransactionalWindowsCreatesVerifiedBackup(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	replacement := filepath.Join(directory, "replacement.exe")
	backup := filepath.Join(directory, "backup.exe")
	_ = os.WriteFile(target, []byte("original"), 0o700)
	_ = os.WriteFile(replacement, []byte("candidate"), 0o700)
	originalSHA256, _ := hashFile(target)
	candidateSHA256, _ := hashFile(replacement)
	installed, err := replaceFileTransactionalWindows(target, replacement, backup, originalSHA256, candidateSHA256)
	if err != nil || !installed {
		t.Fatalf("ReplaceFileW failed: installed=%v err=%v", installed, err)
	}
	if err := validateHash(target, candidateSHA256); err != nil {
		t.Fatal(err)
	}
	if err := validateHash(backup, originalSHA256); err != nil {
		t.Fatal(err)
	}
}

func TestReplaceFileFailurePreservesOriginal(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	backup := filepath.Join(directory, "backup.exe")
	_ = os.WriteFile(target, []byte("original"), 0o700)
	originalSHA256, _ := hashFile(target)
	installed, err := replaceFileTransactionalWindows(target, filepath.Join(directory, "missing.exe"), backup, originalSHA256, strings.Repeat("0", 64))
	if err == nil || installed {
		t.Fatalf("expected replacement failure, installed=%v err=%v", installed, err)
	}
	if err := validateHash(target, originalSHA256); err != nil {
		t.Fatalf("original was not preserved: %v", err)
	}
}

func TestWindowsRestoreFailureRetainsVerifiedBackup(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	backup := filepath.Join(directory, ".file2x-update-backup-test.exe")
	_ = os.WriteFile(target, []byte("candidate"), 0o700)
	_ = os.WriteFile(backup, []byte("original"), 0o700)
	originalSHA256, _ := hashFile(backup)
	originalReplace := replaceUpdateFileWindows
	defer func() { replaceUpdateFileWindows = originalReplace }()
	replaceUpdateFileWindows = func(string, string, string) error {
		return errors.New("atomic restore failed")
	}
	if err := restoreWindowsBackup(target, backup, originalSHA256); err == nil {
		t.Fatal("expected restore failure")
	}
	if err := validateHash(backup, originalSHA256); err != nil {
		t.Fatalf("verified backup was not retained: %v", err)
	}
	if content, _ := os.ReadFile(target); string(content) != "candidate" {
		t.Fatalf("failed atomic restore changed target: %q", content)
	}
}

func TestWindowsCleanupValidationRetainsArtifactsOnHashMismatch(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x.exe")
	helper := filepath.Join(directory, ".file2x-update-helper-test.exe")
	backup := filepath.Join(directory, ".file2x-update-backup-test.exe")
	_ = os.WriteFile(target, []byte("candidate"), 0o700)
	_ = os.WriteFile(helper, []byte("changed"), 0o700)
	_ = os.WriteFile(backup, []byte("original"), 0o700)
	originalSHA256, _ := hashFile(backup)
	candidateSHA256, _ := hashFile(target)
	if err := validateCleanupPaths(target, helper, backup, originalSHA256, candidateSHA256); err == nil {
		t.Fatal("expected cleanup hash validation failure")
	}
	for _, path := range []string{helper, backup} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("cleanup validation removed %s: %v", path, err)
		}
	}
}
