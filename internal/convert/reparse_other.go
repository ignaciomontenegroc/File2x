//go:build !windows

package convert

import "os"

func hasReparsePoint(os.FileInfo) bool { return false }
