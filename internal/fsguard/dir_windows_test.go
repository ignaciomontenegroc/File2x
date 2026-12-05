//go:build windows

package fsguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsPrivateDirectoryHasOwnerOnlyDACL(t *testing.T) {
	dir, err := MkdirTemp(t.TempDir(), "owner-")
	if err != nil {
		t.Fatal(err)
	}
	aces, protected, err := directoryACL(dir)
	if err != nil {
		t.Fatal(err)
	}
	if aces != 1 || !protected {
		t.Fatalf("directory ACL aces=%d protected=%v, want one protected owner ACE", aces, protected)
	}
	child := filepath.Join(dir, "nested")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "cache.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("owner could not write inside the private directory: %v", err)
	}
	childAces, _, err := directoryACL(child)
	if err != nil {
		t.Fatal(err)
	}
	if childAces != 1 {
		t.Fatalf("nested directory ACL aces=%d, want the inherited owner ACE", childAces)
	}
}
