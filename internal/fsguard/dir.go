// Package fsguard creates temporary and cache directories that are limited to
// the current user. Unix directories are mode 0700. Windows directories get an
// owner-only discretionary ACL.
package fsguard

import "os"

// MkdirTemp creates a directory with os.MkdirTemp and then restricts it to the
// current user. On failure the directory is removed.
func MkdirTemp(parent, pattern string) (string, error) {
	dir, err := os.MkdirTemp(parent, pattern)
	if err != nil {
		return "", err
	}
	if err := Restrict(dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// MkdirAll creates path and any missing parents with mode 0700, then restricts
// the final directory to the current user.
func MkdirAll(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return Restrict(path)
}
