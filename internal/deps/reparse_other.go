//go:build !windows

package deps

import "os"

func hasReparsePoint(os.FileInfo) bool { return false }
