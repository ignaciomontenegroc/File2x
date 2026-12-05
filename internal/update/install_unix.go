//go:build !windows

package update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

type platformInstaller struct{}

var renameUpdateFile = os.Rename
var syncUpdateDirectory = syncDirectory

func (platformInstaller) Install(ctx context.Context, candidate, target, candidateSHA256 string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("installation target is not a safe regular file: %w", err)
	}
	mode := info.Mode().Perm()
	if mode&0o111 == 0 {
		return "", fmt.Errorf("installation target is not executable")
	}
	originalSHA256, err := hashFile(target)
	if err != nil {
		return "", err
	}
	directory := filepath.Dir(target)
	staged, err := copyToTemp(candidate, directory, ".file2x-update-stage-*", mode)
	if err != nil {
		return "", err
	}
	defer os.Remove(staged)
	if err := validateHash(staged, candidateSHA256); err != nil {
		return "", err
	}
	backup, err := copyToTemp(target, directory, ".file2x-update-backup-*", mode)
	if err != nil {
		return "", err
	}
	removeBackup := true
	defer func() {
		if removeBackup {
			_ = os.Remove(backup)
		}
	}()
	if err := validateHash(backup, originalSHA256); err != nil {
		return "", err
	}
	if err := validateHash(target, originalSHA256); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := renameUpdateFile(staged, target); err != nil {
		return "", err
	}
	if err := validateHash(target, candidateSHA256); err != nil {
		if rollbackErr := restoreUnixBackup(backup, target, mode, originalSHA256); rollbackErr != nil {
			removeBackup = false
			return "", markInstallationUncertain(fmt.Errorf("installed executable validation failed and rollback failed; a recovery backup requiring independent verification remains at %s: %v: %w", backup, rollbackErr, err))
		}
		return "", fmt.Errorf("installed executable validation failed and the original was restored: %w", err)
	}
	if err := syncUpdateDirectory(directory); err != nil {
		if rollbackErr := restoreUnixBackup(backup, target, mode, originalSHA256); rollbackErr != nil {
			removeBackup = false
			return "", markInstallationUncertain(fmt.Errorf("installed executable directory sync failed and rollback failed; a recovery backup requiring independent verification remains at %s: %v: %w", backup, rollbackErr, err))
		}
		return "", fmt.Errorf("installed executable directory sync failed and the original was restored: %w", err)
	}
	_ = os.Remove(backup)
	removeBackup = false
	_ = syncUpdateDirectory(directory)
	return StatusInstalled, nil
}

func restoreUnixBackup(backup, target string, mode os.FileMode, originalSHA256 string) error {
	if err := validateHash(backup, originalSHA256); err != nil {
		return err
	}
	restore, err := copyToTemp(backup, filepath.Dir(target), ".file2x-update-restore-*", mode)
	if err != nil {
		return err
	}
	defer os.Remove(restore)
	if err := validateHash(restore, originalSHA256); err != nil {
		return err
	}
	if err := renameUpdateFile(restore, target); err != nil {
		return err
	}
	if err := validateHash(target, originalSHA256); err != nil {
		return err
	}
	return syncUpdateDirectory(filepath.Dir(target))
}

func syncDirectory(directory string) error {
	file, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func RunHelper([]string) error {
	return fmt.Errorf("the File2X update helper is available only on Windows")
}
