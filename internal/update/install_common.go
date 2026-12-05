package update

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

const (
	applyHelperCommand   = "__file2x-update-apply"
	cleanupHelperCommand = "__file2x-update-cleanup"
)

type uncertainInstallationError struct {
	err error
}

func (e uncertainInstallationError) Error() string {
	return e.err.Error()
}

func (e uncertainInstallationError) Unwrap() error {
	return e.err
}

func (e uncertainInstallationError) OriginalInstallationPreserved() bool {
	return false
}

func markInstallationUncertain(err error) error {
	return uncertainInstallationError{err: err}
}

func OriginalInstallationPreserved(err error) bool {
	var state interface {
		OriginalInstallationPreserved() bool
	}
	if errors.As(err, &state) {
		return state.OriginalInstallationPreserved()
	}
	return true
}

func IsHelperInvocation(args []string) bool {
	return len(args) > 0 && (args[0] == applyHelperCommand || args[0] == cleanupHelperCommand)
}

func copyToTemp(source, directory, pattern string, mode os.FileMode) (path string, err error) {
	input, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer input.Close()
	output, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return "", err
	}
	path = output.Name()
	defer func() {
		if err != nil {
			_ = output.Close()
			_ = os.Remove(path)
		}
	}()
	if err = output.Chmod(mode); err != nil {
		return "", err
	}
	if _, err = io.Copy(output, input); err != nil {
		return "", err
	}
	if err = output.Sync(); err != nil {
		return "", err
	}
	if err = output.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func reserveUnusedPath(directory, pattern string) (string, error) {
	file, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func sameDirectory(paths ...string) bool {
	if len(paths) == 0 {
		return false
	}
	directory := filepath.Clean(filepath.Dir(paths[0]))
	for _, path := range paths[1:] {
		if !samePath(directory, filepath.Clean(filepath.Dir(path))) {
			return false
		}
	}
	return true
}

func validateHash(path, expected string) error {
	actual, err := hashFile(path)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("file changed during update transaction")
	}
	return nil
}

func samePath(first, second string) bool {
	firstAbs, firstErr := filepath.Abs(first)
	secondAbs, secondErr := filepath.Abs(second)
	return firstErr == nil && secondErr == nil && filepath.Clean(firstAbs) == filepath.Clean(secondAbs)
}
