package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

const (
	settingsSchemaVersion = 2
	maxSettingsFileBytes  = 64 << 10
	settingsFileName      = "settings.json"
)

type epubSettings struct {
	AllowExternalHyperlinks bool                   `json:"allow_external_hyperlinks"`
	Hyperlinks              media.OfficeLinkPolicy `json:"hyperlinks"`
}

type userSettings struct {
	SchemaVersion int                    `json:"schema_version"`
	EPUB          epubSettings           `json:"epub"`
	Office        media.OfficeLinkPolicy `json:"office"`
	SVG           media.OfficeLinkPolicy `json:"svg"`
}

type settingsStore struct{ root string }

func defaultSettings() userSettings { return userSettings{SchemaVersion: settingsSchemaVersion} }

func newSettingsStore(root string) *settingsStore { return &settingsStore{root: root} }

func (s *settingsStore) path() string { return filepath.Join(s.root, settingsFileName) }

func (s *settingsStore) load() (userSettings, error) {
	if err := inspectSettingsDirectory(s.root, true); err != nil {
		return userSettings{}, err
	}
	path := s.path()
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultSettings(), nil
	}
	if err != nil {
		return userSettings{}, fmt.Errorf("inspect settings file: %w", err)
	}
	if err := validateSettingsFile(info); err != nil {
		return userSettings{}, err
	}
	if info.Size() > maxSettingsFileBytes {
		return userSettings{}, fmt.Errorf("settings file exceeds %d bytes", maxSettingsFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return userSettings{}, fmt.Errorf("open settings file: %w", err)
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil {
		return userSettings{}, fmt.Errorf("inspect opened settings file: %w", err)
	}
	if !os.SameFile(info, openedInfo) {
		return userSettings{}, errors.New("settings file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsFileBytes+1))
	if err != nil {
		return userSettings{}, fmt.Errorf("read settings file: %w", err)
	}
	if len(data) > maxSettingsFileBytes {
		return userSettings{}, fmt.Errorf("settings file exceeds %d bytes", maxSettingsFileBytes)
	}
	return decodeSettings(data)
}

func (s *settingsStore) save(value userSettings) error {
	value.EPUB.AllowExternalHyperlinks = allHyperlinks(value.EPUB.Hyperlinks)
	if err := validateSettings(value); err != nil {
		return err
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	if err := inspectSettingsDirectory(s.root, false); err != nil {
		return err
	}
	path := s.path()
	if info, err := os.Lstat(path); err == nil {
		if err := validateSettingsFile(info); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect settings file: %w", err)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	data = append(data, '\n')
	temporary, err := os.CreateTemp(s.root, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("restrict temporary settings file: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write temporary settings file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync temporary settings file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary settings file: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("publish settings file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("restrict settings file: %w", err)
	}
	return nil
}

func decodeSettings(data []byte) (userSettings, error) {
	if err := rejectDuplicateSettingsKeys(data); err != nil {
		return userSettings{}, fmt.Errorf("decode settings file: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value userSettings
	if err := decoder.Decode(&value); err != nil {
		return userSettings{}, fmt.Errorf("decode settings file: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return userSettings{}, errors.New("settings file contains multiple JSON values")
		}
		return userSettings{}, fmt.Errorf("decode settings file: %w", err)
	}
	// Schema 1 had one EPUB permission. Preserve it in memory on read; the next
	// explicit save publishes schema 2. Existing settings are never rewritten by info.
	if value.SchemaVersion == 1 {
		var original map[string]json.RawMessage
		_ = json.Unmarshal(data, &original)
		if _, exists := original["office"]; exists {
			return userSettings{}, errors.New("schema 1 cannot contain Office permissions")
		}
		if _, exists := original["svg"]; exists {
			return userSettings{}, errors.New("schema 1 cannot contain SVG permissions")
		}
		var epubOriginal map[string]json.RawMessage
		_ = json.Unmarshal(original["epub"], &epubOriginal)
		if _, exists := epubOriginal["hyperlinks"]; exists {
			return userSettings{}, errors.New("schema 1 cannot contain granular EPUB permissions")
		}
		value.EPUB.Hyperlinks = hyperlinkDefaults(value.EPUB.AllowExternalHyperlinks)
		value.SchemaVersion = settingsSchemaVersion
	} else if value.SchemaVersion == settingsSchemaVersion {
		// Reuse the strict complete-schema validator used by the page. On-disk
		// nulls, missing choices, and contradictory compatibility values fail closed.
		wrapped := append([]byte(`{"revision":"0000000000000000000000000000000000000000000000000000000000000000","settings":`), data...)
		wrapped = append(wrapped, '}')
		validated, _, err := decodeSettingsSave(wrapped)
		if err != nil {
			return userSettings{}, fmt.Errorf("decode settings file: %w", err)
		}
		value = validated
	}
	value.EPUB.AllowExternalHyperlinks = allHyperlinks(value.EPUB.Hyperlinks)
	if err := validateSettings(value); err != nil {
		return userSettings{}, err
	}
	return value, nil
}

func validateSettings(value userSettings) error {
	if value.SchemaVersion != settingsSchemaVersion {
		return fmt.Errorf("unsupported settings schema %d", value.SchemaVersion)
	}
	return nil
}

func inspectSettingsDirectory(path string, allowMissing bool) error {
	info, err := os.Lstat(path)
	if allowMissing && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect settings directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || hasSettingsReparsePoint(info) {
		return errors.New("settings directory must be a regular non-reparse directory")
	}
	return nil
}

func validateSettingsFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || hasSettingsReparsePoint(info) {
		return errors.New("settings file must be a regular non-reparse file")
	}
	return nil
}
