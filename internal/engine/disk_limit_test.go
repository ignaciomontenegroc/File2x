package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

const diskBombSource = `package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	dest := diskBombDestination(os.Args[1:])
	if dest == "" {
		os.Stderr.WriteString("no destination\n")
		os.Exit(2)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		os.Exit(3)
	}
	file, err := os.Create(dest)
	if err != nil {
		os.Exit(4)
	}
	buf := make([]byte, 32<<10)
	for n := 0; n < 8; n++ {
		if _, err := file.Write(buf); err != nil {
			os.Exit(5)
		}
	}
	if err := file.Sync(); err != nil {
		os.Exit(6)
	}
	_ = file.Close()
	time.Sleep(3 * time.Second)
}

func diskBombDestination(args []string) string {
	for index, arg := range args {
		if index+1 >= len(args) {
			break
		}
		switch arg {
		case "-o":
			return args[index+1]
		case "--outdir":
			return filepath.Join(args[index+1], "bomb.bin")
		}
	}
	if len(args) == 0 {
		return ""
	}
	last := args[len(args)-1]
	if strings.HasPrefix(last, "file:") {
		return filepath.FromSlash(strings.TrimPrefix(last, "file:"))
	}
	return ""
}
`

func TestConversionDiskCapsStopRunawayOutput(t *testing.T) {
	bomb := buildDiskBomb(t)
	runner := processx.DirectRunner{}

	t.Run("ffmpeg", func(t *testing.T) {
		previous := maxFFmpegDiskBytes
		maxFFmpegDiskBytes = 2048
		t.Cleanup(func() { maxFFmpegDiskBytes = previous })
		work := t.TempDir()
		input := filepath.Join(work, "input.mp4")
		if err := os.WriteFile(input, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		adapter := &ffmpegAdapter{runner: runner, info: EngineInfo{Path: bomb, Codecs: map[media.Format]string{media.MKV: "libx264", media.AAC: "aac"}}}
		err := adapter.Convert(context.Background(), input, filepath.Join(work, "out.mkv"), media.MP4, media.MKV, ConversionOptions{})
		if apperr.KindOf(err) != apperr.KindLimitExceeded {
			t.Fatalf("FFmpeg disk cap was not enforced: %v", err)
		}
	})
	t.Run("libreoffice", func(t *testing.T) {
		previous := maxLibreOfficeDiskBytes
		maxLibreOfficeDiskBytes = 2048
		t.Cleanup(func() { maxLibreOfficeDiskBytes = previous })
		work := t.TempDir()
		source := filepath.Join(work, "notes.docx")
		if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		adapter := &libreOfficeAdapter{runner: runner, info: EngineInfo{Path: bomb}}
		err := adapter.Convert(context.Background(), source, filepath.Join(work, "notes.pdf"), media.DOCX, media.PDF, ConversionOptions{})
		if apperr.KindOf(err) != apperr.KindLimitExceeded {
			t.Fatalf("LibreOffice disk cap was not enforced: %v", err)
		}
	})
	t.Run("mupdf", func(t *testing.T) {
		previous := maxMuPDFDiskBytes
		maxMuPDFDiskBytes = 2048
		t.Cleanup(func() { maxMuPDFDiskBytes = previous })
		work := t.TempDir()
		input := filepath.Join(work, "input.pdf")
		if err := os.WriteFile(input, []byte("%PDF-1.7\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		adapter := &muPDFAdapter{runner: runner, info: EngineInfo{Path: bomb}}
		err := adapter.Convert(context.Background(), input, filepath.Join(work, "page.png"), media.PDF, media.PNG, ConversionOptions{Density: 72, Width: 16, Height: 16})
		if apperr.KindOf(err) != apperr.KindLimitExceeded {
			t.Fatalf("MuPDF disk cap was not enforced: %v", err)
		}
	})
}

func buildDiskBomb(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bomb\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(diskBombSource), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "bomb"
	if runtime.GOOS == "windows" {
		// go build adds .exe on Windows, and os/exec does not search PATHEXT
		// for a path that already contains a directory.
		name += ".exe"
	}
	binary := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", binary, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build disk bomb: %v\n%s", err, output)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("disk bomb was not written to %s: %v\n%s", binary, err, output)
	}
	return binary
}
