package fsguard

import (
	"os"
	"runtime"
	"testing"
)

func TestPrivateDirectoriesAreOwnerLimited(t *testing.T) {
	parent := t.TempDir()
	dir, err := MkdirTemp(parent, "private-")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("private directory is not a directory: %s", info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("private directory mode = %o, want 0700", info.Mode().Perm())
	}
	cache := parent + "/cache"
	if err := MkdirAll(cache); err != nil {
		t.Fatal(err)
	}
	cacheInfo, err := os.Stat(cache)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && cacheInfo.Mode().Perm() != 0o700 {
		t.Fatalf("cache directory mode = %o, want 0700", cacheInfo.Mode().Perm())
	}
}
