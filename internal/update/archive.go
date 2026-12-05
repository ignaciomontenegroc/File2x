package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
)

const (
	maxArchiveEntries  = 9
	maxExecutableBytes = 128 << 20
	maxDocumentBytes   = 8 << 20
)

func extractCandidate(archivePath, candidate, goos, goarch, tag string) (err error) {
	archiveName, root, err := assetContract(goos, goarch, tag)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(candidate)
		}
	}()
	if strings.HasSuffix(archiveName, ".zip") {
		return extractZipCandidate(archivePath, candidate, root, executableName(goos))
	}
	return extractTarCandidate(archivePath, candidate, root, executableName(goos))
}

func extractZipCandidate(archivePath, candidate, root, executable string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer reader.Close()
	if len(reader.File) > maxArchiveEntries {
		return errors.New("archive contains too many entries")
	}
	seen := map[string]bool{}
	for _, entry := range reader.File {
		name, kind, err := validateArchiveEntry(entry.Name, entry.FileInfo().IsDir(), root, executable)
		if err != nil {
			return err
		}
		if seen[name] {
			return fmt.Errorf("archive contains duplicate entry %q", name)
		}
		seen[name] = true
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 || mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice) != 0 {
			return errors.New("archive contains a link or special file")
		}
		if kind == archiveDirectory {
			continue
		}
		limit := int64(maxDocumentBytes)
		if kind == archiveExecutable {
			limit = maxExecutableBytes
		}
		if entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > uint64(limit) {
			return fmt.Errorf("archive entry %q has an invalid size", name)
		}
		source, err := entry.Open()
		if err != nil {
			return err
		}
		if kind == archiveExecutable {
			err = writeCandidate(candidate, source, limit)
		} else {
			err = discardBounded(source, limit)
		}
		closeErr := source.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return requireArchiveFiles(seen, root, executable)
}

func extractTarCandidate(archivePath, candidate, root, executable string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	seen := map[string]bool{}
	entries := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveEntries {
			return errors.New("archive contains too many entries")
		}
		isDir := header.Typeflag == tar.TypeDir
		name, kind, err := validateArchiveEntry(header.Name, isDir, root, executable)
		if err != nil {
			return err
		}
		if seen[name] {
			return fmt.Errorf("archive contains duplicate entry %q", name)
		}
		seen[name] = true
		if kind == archiveDirectory {
			if !isDir {
				return errors.New("archive directory has an invalid type")
			}
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return errors.New("archive contains a link or unsupported entry")
		}
		limit := int64(maxDocumentBytes)
		if kind == archiveExecutable {
			limit = maxExecutableBytes
			if header.FileInfo().Mode().Perm()&0o111 == 0 {
				return errors.New("release executable is not marked executable")
			}
		}
		if header.Size <= 0 || header.Size > limit {
			return fmt.Errorf("archive entry %q has an invalid size", name)
		}
		if kind == archiveExecutable {
			if err := writeCandidate(candidate, reader, limit); err != nil {
				return err
			}
		} else if err := discardBounded(reader, limit); err != nil {
			return err
		}
	}
	return requireArchiveFiles(seen, root, executable)
}

type archiveEntryKind int

const (
	archiveDirectory archiveEntryKind = iota
	archiveExecutable
	archiveDocument
)

func validateArchiveEntry(name string, isDir bool, root, executable string) (string, archiveEntryKind, error) {
	if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") {
		return "", 0, fmt.Errorf("archive contains unsafe path %q", name)
	}
	trimmed := strings.TrimSuffix(name, "/")
	clean := pathpkg.Clean(trimmed)
	if clean != trimmed || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", 0, fmt.Errorf("archive contains unsafe path %q", name)
	}
	if clean == root || clean == pathpkg.Join(root, "LICENSES") {
		if !isDir {
			return "", 0, fmt.Errorf("archive directory %q is not a directory", clean)
		}
		return clean, archiveDirectory, nil
	}
	if isDir {
		return "", 0, fmt.Errorf("archive contains unexpected directory %q", name)
	}
	switch clean {
	case pathpkg.Join(root, executable):
		return clean, archiveExecutable, nil
	case pathpkg.Join(root, "LICENSE"),
		pathpkg.Join(root, "README.md"),
		pathpkg.Join(root, "THIRD_PARTY_NOTICES.md"),
		pathpkg.Join(root, "LICENSES", "Apache-2.0.txt"),
		pathpkg.Join(root, "LICENSES", "BSD-3-Clause.txt"),
		pathpkg.Join(root, "LICENSES", "Go.txt"):
		return clean, archiveDocument, nil
	default:
		return "", 0, fmt.Errorf("archive contains unexpected entry %q", name)
	}
}

func requireArchiveFiles(seen map[string]bool, root, executable string) error {
	for _, required := range []string{
		root,
		pathpkg.Join(root, executable),
		pathpkg.Join(root, "LICENSE"),
		pathpkg.Join(root, "README.md"),
		pathpkg.Join(root, "THIRD_PARTY_NOTICES.md"),
		pathpkg.Join(root, "LICENSES"),
		pathpkg.Join(root, "LICENSES", "Apache-2.0.txt"),
		pathpkg.Join(root, "LICENSES", "BSD-3-Clause.txt"),
		pathpkg.Join(root, "LICENSES", "Go.txt"),
	} {
		if !seen[required] {
			return fmt.Errorf("archive is missing %q", required)
		}
	}
	return nil
}

func writeCandidate(path string, source io.Reader, limit int64) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(file, io.LimitReader(source, limit+1))
	syncErr := file.Sync()
	closeErr := file.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || written > limit {
		_ = os.Remove(path)
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
		return errors.New("release executable exceeds the size limit")
	}
	return os.Chmod(path, 0o700)
}

func discardBounded(source io.Reader, limit int64) error {
	written, err := io.Copy(io.Discard, io.LimitReader(source, limit+1))
	if err != nil {
		return err
	}
	if written > limit {
		return errors.New("archive document exceeds the size limit")
	}
	return nil
}

func hashFile(path string) (string, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
