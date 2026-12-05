//go:build !windows

package cli

import "os"

func hasSettingsReparsePoint(os.FileInfo) bool { return false }
