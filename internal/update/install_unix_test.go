//go:build !windows

package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnixInstallerAtomicallyReplacesAndCleans(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x")
	candidate := filepath.Join(t.TempDir(), "candidate")
	_ = os.WriteFile(target, []byte("original"), 0o755)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	candidateSHA256, _ := hashFile(candidate)
	status, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256)
	if err != nil || status != StatusInstalled {
		t.Fatalf("unexpected install status=%s err=%v", status, err)
	}
	if err := validateHash(target, candidateSHA256); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{".file2x-update-stage-*", ".file2x-update-backup-*"} {
		matches, _ := filepath.Glob(filepath.Join(directory, pattern))
		if len(matches) != 0 {
			t.Fatalf("update left transaction files: %v", matches)
		}
	}
}

func TestUnixInstallerRollsBackAfterPostReplaceValidationFailure(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x")
	candidate := filepath.Join(t.TempDir(), "candidate")
	_ = os.WriteFile(target, []byte("original"), 0o755)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	originalSHA256, _ := hashFile(target)
	candidateSHA256, _ := hashFile(candidate)
	originalRename := renameUpdateFile
	defer func() { renameUpdateFile = originalRename }()
	calls := 0
	renameUpdateFile = func(source, destination string) error {
		calls++
		if calls == 1 {
			if err := os.WriteFile(destination, []byte("corrupt"), 0o755); err != nil {
				return err
			}
			_ = os.Remove(source)
			return nil
		}
		if calls == 2 {
			return os.Rename(source, destination)
		}
		return errors.New("unexpected rename")
	}
	if _, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256); err == nil {
		t.Fatal("expected validation failure")
	}
	if err := validateHash(target, originalSHA256); err != nil {
		t.Fatalf("original was not restored: %v", err)
	}
}

func TestUnixInstallerRetainsVerifiedBackupWhenRollbackFails(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x")
	candidate := filepath.Join(t.TempDir(), "candidate")
	_ = os.WriteFile(target, []byte("original"), 0o755)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	originalSHA256, _ := hashFile(target)
	candidateSHA256, _ := hashFile(candidate)
	originalRename := renameUpdateFile
	defer func() { renameUpdateFile = originalRename }()
	calls := 0
	renameUpdateFile = func(source, destination string) error {
		calls++
		if calls == 1 {
			if err := os.WriteFile(destination, []byte("corrupt"), 0o755); err != nil {
				return err
			}
			_ = os.Remove(source)
			return nil
		}
		return errors.New("restore rename failed")
	}
	_, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256)
	if err == nil || OriginalInstallationPreserved(err) {
		t.Fatalf("expected uncertain rollback failure, got %v", err)
	}
	backups, _ := filepath.Glob(filepath.Join(directory, ".file2x-update-backup-*"))
	if len(backups) != 1 {
		t.Fatalf("expected one retained backup, got %v", backups)
	}
	if err := validateHash(backups[0], originalSHA256); err != nil {
		t.Fatalf("retained backup is not the original: %v", err)
	}
}

func TestUnixInstallerRestoresOriginalWhenDirectorySyncFails(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "file2x")
	candidate := filepath.Join(t.TempDir(), "candidate")
	_ = os.WriteFile(target, []byte("original"), 0o755)
	_ = os.WriteFile(candidate, []byte("candidate"), 0o700)
	originalSHA256, _ := hashFile(target)
	candidateSHA256, _ := hashFile(candidate)
	originalSync := syncUpdateDirectory
	defer func() { syncUpdateDirectory = originalSync }()
	calls := 0
	syncUpdateDirectory = func(string) error {
		calls++
		if calls == 1 {
			return errors.New("directory sync failed")
		}
		return nil
	}
	if _, err := (platformInstaller{}).Install(context.Background(), candidate, target, candidateSHA256); err == nil {
		t.Fatal("expected directory sync failure")
	}
	if err := validateHash(target, originalSHA256); err != nil {
		t.Fatalf("original was not restored: %v", err)
	}
}
