package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingSettingsUseDenyByDefault(t *testing.T) {
	store := newSettingsStore(filepath.Join(t.TempDir(), "missing"))
	value, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if value.SchemaVersion != settingsSchemaVersion || value.EPUB.AllowExternalHyperlinks {
		t.Fatalf("unexpected defaults: %+v", value)
	}
}

func TestSaveAndLoadSettingsAtomically(t *testing.T) {
	root := filepath.Join(t.TempDir(), "file2x")
	store := newSettingsStore(root)
	value := defaultSettings()
	value.EPUB.AllowExternalHyperlinks = true
	value.EPUB.Hyperlinks = hyperlinkDefaults(true)
	if err := store.save(value); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded != value {
		t.Fatalf("loaded = %+v, want %+v", loaded, value)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != settingsFileName {
		t.Fatalf("temporary settings data leaked: %+v", entries)
	}
}

func TestLoadRejectsMalformedOversizedAndLinkedSettings(t *testing.T) {
	for name, content := range map[string]string{
		"malformed":      `{`,
		"missing schema": `{"epub":{"allow_external_hyperlinks":true}}`,
		"unknown field":  `{"schema_version":1,"epub":{"allow_external_hyperlinks":true},"unexpected":true}`,
		"trailing value": `{"schema_version":1,"epub":{"allow_external_hyperlinks":true}} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, settingsFileName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := newSettingsStore(root).load(); err == nil {
				t.Fatal("unsafe settings were accepted")
			}
		})
	}
	t.Run("oversized", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, settingsFileName), []byte(strings.Repeat("x", maxSettingsFileBytes+1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newSettingsStore(root).load(); err == nil {
			t.Fatal("oversized settings were accepted")
		}
	})
	t.Run("linked", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(root, "target.json")
		if err := os.WriteFile(target, []byte(`{"schema_version":1,"epub":{"allow_external_hyperlinks":true}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, settingsFileName)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := newSettingsStore(root).load(); err == nil {
			t.Fatal("linked settings were accepted")
		}
	})
}

func TestSaveRefusesToReplaceLinkedSettings(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.json")
	if err := os.WriteFile(target, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, settingsFileName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := newSettingsStore(root).save(defaultSettings()); err == nil {
		t.Fatal("linked settings were replaced")
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "preserve" {
		t.Fatalf("linked target changed: content=%q err=%v", content, err)
	}
}
