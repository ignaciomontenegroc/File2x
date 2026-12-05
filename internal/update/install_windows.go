//go:build windows

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	synchronizeAccess     = 0x00100000
	waitObject0           = 0x00000000
	waitTimeout           = 0x00000102
	fileAttributeReparse  = 0x00000400
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
	createBreakaway       = 0x01000000
)

var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procWaitForSingleObj  = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle       = kernel32.NewProc("CloseHandle")
	procReplaceFile       = kernel32.NewProc("ReplaceFileW")
	procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procDuplicateHandle   = kernel32.NewProc("DuplicateHandle")
)

type platformInstaller struct{}

var launchDetachedUpdateHelper = startDetachedWithLifetimeHandle
var stageWindowsHelper = copyToTemp
var replaceUpdateFileWindows = replaceFileWindows

func (platformInstaller) Install(ctx context.Context, candidate, target, candidateSHA256 string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("installation target is not a safe regular file: %w", err)
	}
	originalSHA256, err := hashFile(target)
	if err != nil {
		return "", err
	}
	directory := filepath.Dir(target)
	helper, err := stageWindowsHelper(candidate, directory, ".file2x-update-helper-*.exe", 0o700)
	if err != nil {
		return "", err
	}
	if err := validateHash(helper, candidateSHA256); err != nil {
		_ = os.Remove(helper)
		return "", err
	}
	if err := validateHash(target, originalSHA256); err != nil {
		_ = os.Remove(helper)
		return "", err
	}
	args := []string{
		applyHelperCommand,
		deadlineArgument(ctx),
		target,
		helper,
		originalSHA256,
		candidateSHA256,
	}
	if err := ctx.Err(); err != nil {
		_ = os.Remove(helper)
		return "", err
	}
	if err := launchDetachedUpdateHelper(helper, args); err != nil {
		_ = os.Remove(helper)
		return "", err
	}
	return StatusStaged, nil
}

func RunHelper(args []string) error {
	if len(args) == 0 {
		return errors.New("missing update helper command")
	}
	switch args[0] {
	case applyHelperCommand:
		return runApplyHelper(args)
	case cleanupHelperCommand:
		return runCleanupHelper(args)
	default:
		return errors.New("unknown update helper command")
	}
}

func runApplyHelper(args []string) error {
	if len(args) != 7 {
		return errors.New("invalid apply helper invocation")
	}
	deadlineMillis, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return errors.New("invalid update deadline")
	}
	target, helper := filepath.Clean(args[2]), filepath.Clean(args[3])
	if !sameDirectory(target, helper) || !strings.HasPrefix(strings.ToLower(filepath.Base(helper)), ".file2x-update-helper-") {
		return errors.New("unsafe update helper paths")
	}
	current, err := os.Executable()
	if err != nil || !sameWindowsPath(current, helper) {
		return errors.New("apply helper is not running from the staged executable")
	}
	if err := regularFileWithoutReparse(target); err != nil {
		return err
	}
	if err := regularFileWithoutReparse(helper); err != nil {
		return err
	}
	deadline := time.UnixMilli(deadlineMillis)
	if err := waitForInheritedProcessHandle(args[6], deadline); err != nil {
		return err
	}
	if err := validateHash(target, args[4]); err != nil {
		return err
	}
	if err := validateHash(helper, args[5]); err != nil {
		return err
	}
	replacement, err := copyToTemp(helper, filepath.Dir(target), ".file2x-update-replacement-*.exe", 0o700)
	if err != nil {
		return err
	}
	defer os.Remove(replacement)
	backup, err := reserveUnusedPath(filepath.Dir(target), ".file2x-update-backup-*.exe")
	if err != nil {
		return err
	}
	installed, replaceErr := replaceFileTransactionalWindows(target, replacement, backup, args[4], args[5])
	if replaceErr != nil && !installed {
		return replaceErr
	}
	if err := validateHash(target, args[5]); err != nil {
		if restoreErr := restoreWindowsBackup(target, backup, args[4]); restoreErr != nil {
			return markInstallationUncertain(fmt.Errorf("installed executable validation failed and rollback failed; a recovery backup requiring independent verification remains at %s: %v: %w", backup, restoreErr, err))
		}
		return fmt.Errorf("installed executable validation failed and the original was restored: %w", err)
	}
	cleanupArgs := []string{cleanupHelperCommand, target, helper, backup, args[4], args[5]}
	if err := startDetachedWithLifetimeHandle(target, cleanupArgs); err != nil {
		return fmt.Errorf("update installed, but cleanup could not start; recovery files requiring independent verification remain at %s and %s: %w", helper, backup, err)
	}
	return nil
}

func runCleanupHelper(args []string) error {
	if len(args) != 7 {
		return errors.New("invalid cleanup helper invocation")
	}
	target, helper, backup := filepath.Clean(args[1]), filepath.Clean(args[2]), filepath.Clean(args[3])
	if !sameDirectory(target, helper, backup) || !strings.HasPrefix(strings.ToLower(filepath.Base(helper)), ".file2x-update-helper-") || !strings.HasPrefix(strings.ToLower(filepath.Base(backup)), ".file2x-update-backup-") {
		return errors.New("unsafe cleanup helper paths")
	}
	current, err := os.Executable()
	if err != nil || !sameWindowsPath(current, target) {
		return errors.New("cleanup helper is not running from the installed executable")
	}
	if err := validateCleanupPaths(target, helper, backup, args[4], args[5]); err != nil {
		return err
	}
	if err := waitForInheritedProcessHandle(args[6], time.Now().Add(2*time.Minute)); err != nil {
		return err
	}
	if err := validateCleanupPaths(target, helper, backup, args[4], args[5]); err != nil {
		return err
	}
	if err := os.Remove(helper); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func startDetachedWithLifetimeHandle(executable string, args []string) error {
	handle, err := inheritableCurrentProcessHandle()
	if err != nil {
		return err
	}
	defer procCloseHandle.Call(uintptr(handle))
	args = append(args, strconv.FormatUint(uint64(uintptr(handle)), 10))
	command := exec.Command(executable, args...)
	command.Stderr = os.Stderr
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:                 true,
		CreationFlags:              createNewProcessGroup | detachedProcess | createBreakaway,
		AdditionalInheritedHandles: []syscall.Handle{handle},
	}
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}

func waitForInheritedProcessHandle(value string, deadline time.Time) error {
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || parsed == 0 {
		return errors.New("invalid inherited process handle")
	}
	handle := uintptr(parsed)
	defer procCloseHandle.Call(handle)
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return errors.New("update helper deadline expired")
	}
	milliseconds := remaining.Milliseconds()
	if milliseconds > int64(^uint32(0)-1) {
		milliseconds = int64(^uint32(0) - 1)
	}
	result, _, waitErr := procWaitForSingleObj.Call(handle, uintptr(uint32(milliseconds)))
	switch result {
	case waitObject0:
		return nil
	case waitTimeout:
		return errors.New("timed out waiting for File2X to exit")
	default:
		return fmt.Errorf("cannot wait for File2X to exit: %w", waitErr)
	}
}

func inheritableCurrentProcessHandle() (syscall.Handle, error) {
	current, _, _ := procGetCurrentProcess.Call()
	if current == 0 {
		return 0, errors.New("cannot obtain the current process handle")
	}
	var duplicate syscall.Handle
	result, _, callErr := procDuplicateHandle.Call(
		current,
		current,
		current,
		uintptr(unsafe.Pointer(&duplicate)),
		synchronizeAccess,
		1,
		0,
	)
	if result == 0 {
		return 0, fmt.Errorf("DuplicateHandle failed: %w", callErr)
	}
	return duplicate, nil
}

func replaceFileTransactionalWindows(target, replacement, backup, originalSHA256, candidateSHA256 string) (bool, error) {
	err := replaceUpdateFileWindows(target, replacement, backup)
	if err == nil {
		return true, nil
	}
	if validateHash(target, candidateSHA256) == nil && validateHash(backup, originalSHA256) == nil {
		return true, fmt.Errorf("ReplaceFileW reported a partial failure after installing the candidate: %w", err)
	}
	if validateHash(target, originalSHA256) == nil {
		_ = os.Remove(backup)
		return false, err
	}
	if validateHash(backup, originalSHA256) == nil {
		if restoreErr := restoreWindowsBackup(target, backup, originalSHA256); restoreErr != nil {
			return false, markInstallationUncertain(fmt.Errorf("ReplaceFileW failed and rollback failed; a recovery backup requiring independent verification remains at %s: %v: %w", backup, restoreErr, err))
		}
		return false, fmt.Errorf("ReplaceFileW failed and the original was restored: %w", err)
	}
	return false, markInstallationUncertain(fmt.Errorf("ReplaceFileW failed and the original installation state could not be proven: %w", err))
}

func restoreWindowsBackup(target, backup, originalSHA256 string) error {
	if err := regularFileWithoutReparse(backup); err != nil {
		return err
	}
	if err := validateHash(backup, originalSHA256); err != nil {
		return err
	}
	restore, err := copyToTemp(backup, filepath.Dir(target), ".file2x-update-restore-*.exe", 0o700)
	if err != nil {
		return err
	}
	defer os.Remove(restore)
	if err := validateHash(restore, originalSHA256); err != nil {
		return err
	}
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(restore, target); err != nil {
			return err
		}
		return validateHash(target, originalSHA256)
	}
	if err := regularFileWithoutReparse(target); err != nil {
		return err
	}
	displaced, err := reserveUnusedPath(filepath.Dir(target), ".file2x-update-displaced-*.exe")
	if err != nil {
		return err
	}
	if err := replaceUpdateFileWindows(target, restore, displaced); err != nil {
		return err
	}
	if err := validateHash(target, originalSHA256); err != nil {
		return err
	}
	_ = os.Remove(displaced)
	return nil
}

func validateCleanupPaths(target, helper, backup, originalSHA256, candidateSHA256 string) error {
	for _, path := range []string{target, helper, backup} {
		if err := regularFileWithoutReparse(path); err != nil {
			return err
		}
	}
	if err := validateHash(target, candidateSHA256); err != nil {
		return err
	}
	if err := validateHash(helper, candidateSHA256); err != nil {
		return err
	}
	return validateHash(backup, originalSHA256)
}

func replaceFileWindows(target, replacement, backup string) error {
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	replacementPtr, err := syscall.UTF16PtrFromString(replacement)
	if err != nil {
		return err
	}
	backupPtr, err := syscall.UTF16PtrFromString(backup)
	if err != nil {
		return err
	}
	result, _, callErr := procReplaceFile.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(unsafe.Pointer(replacementPtr)),
		uintptr(unsafe.Pointer(backupPtr)),
		0,
		0,
		0,
	)
	if result == 0 {
		return fmt.Errorf("ReplaceFileW failed: %w", callErr)
	}
	return nil
}

func regularFileWithoutReparse(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("update path is not a regular file: %w", err)
	}
	pointer, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attributes, err := syscall.GetFileAttributes(pointer)
	if err != nil {
		return err
	}
	if attributes&fileAttributeReparse != 0 {
		return errors.New("update path is a reparse point")
	}
	return nil
}

func sameWindowsPath(first, second string) bool {
	firstAbs, firstErr := filepath.Abs(first)
	secondAbs, secondErr := filepath.Abs(second)
	return firstErr == nil && secondErr == nil && strings.EqualFold(filepath.Clean(firstAbs), filepath.Clean(secondAbs))
}
