//go:build !windows

package fsguard

import "os"

// Restrict limits a directory to its owner by setting mode 0700.
func Restrict(path string) error {
	return os.Chmod(path, 0o700)
}
