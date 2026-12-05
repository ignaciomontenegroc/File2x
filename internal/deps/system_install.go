package deps

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type SystemInstall struct {
	Engine  string `json:"engine"`
	Manager string `json:"manager"`
	Package string `json:"package"`
}

type SystemInstaller struct {
	runner     processx.Runner
	lookPath   func(string) (string, error)
	pathExists func(string) bool
	goos       string
}

func NewSystemInstaller(runner processx.Runner) *SystemInstaller {
	return &SystemInstaller{
		runner: runner, lookPath: exec.LookPath, goos: runtime.GOOS,
		pathExists: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
	}
}

func (i *SystemInstaller) Install(ctx context.Context, engines []string) ([]SystemInstall, error) {
	if len(engines) == 0 {
		return []SystemInstall{}, nil
	}
	switch i.goos {
	case "windows":
		return i.installWithScoop(ctx, engines)
	case "darwin":
		return i.installWithHomebrew(ctx, engines)
	case "linux":
		return i.installWithLinuxPackageManager(ctx, engines)
	default:
		return nil, apperr.New(apperr.KindDependency, "automatic dependency installation is unsupported on "+i.goos)
	}
}

func (i *SystemInstaller) installWithScoop(ctx context.Context, engines []string) ([]SystemInstall, error) {
	powerShell, err := i.lookPath("pwsh")
	if err != nil {
		return nil, apperr.Wrap(apperr.KindDependency, "PowerShell 7 is required to run Scoop", err)
	}
	scoop, err := i.lookPath("scoop.ps1")
	if err != nil {
		return nil, apperr.Wrap(apperr.KindDependency, "Scoop is required for automatic dependency installation on Windows", err)
	}
	packages := map[string]string{
		"ffmpeg":      "main/ffmpeg",
		"imagemagick": "main/imagemagick",
		"mupdf":       "extras/mupdf",
		"libreoffice": "extras/libreoffice",
	}
	baseArgs := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scoop}
	scoopRoot := filepath.Dir(filepath.Dir(scoop))
	requiredBuckets := map[string]bool{}
	for _, engine := range engines {
		switch engine {
		case "ffmpeg", "imagemagick":
			requiredBuckets["main"] = true
		case "mupdf", "libreoffice":
			requiredBuckets["extras"] = true
		}
	}
	for _, bucket := range []string{"main", "extras"} {
		if !requiredBuckets[bucket] || i.pathExists(filepath.Join(scoopRoot, "buckets", bucket)) {
			continue
		}
		if _, err := i.runner.Run(ctx, nil, powerShell, append(baseArgs, "bucket", "add", bucket)...); err != nil {
			return nil, apperr.Wrap(apperr.KindDependency, "Scoop could not add the "+bucket+" bucket", err)
		}
	}
	args := append(baseArgs, "install")
	installed := make([]SystemInstall, 0, len(engines))
	for _, engine := range engines {
		pkg, ok := packages[engine]
		if !ok {
			return nil, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unsupported dependency %s", engine))
		}
		args = append(args, pkg)
		installed = append(installed, SystemInstall{Engine: engine, Manager: "scoop", Package: pkg})
	}
	if err := i.runPackageCommand(ctx, "Scoop could not install File2X dependencies", powerShell, args...); err != nil {
		return nil, err
	}
	return installed, nil
}

func (i *SystemInstaller) installWithHomebrew(ctx context.Context, engines []string) ([]SystemInstall, error) {
	brew, err := i.lookPath("brew")
	if err != nil {
		return nil, apperr.Wrap(apperr.KindDependency, "Homebrew is required for automatic dependency installation on macOS", err)
	}
	formulae := map[string]string{
		"ffmpeg":      "ffmpeg",
		"imagemagick": "imagemagick-full",
		"mupdf":       "mupdf-tools",
	}
	casks := map[string]string{"libreoffice": "libreoffice"}
	formulaArgs := []string{"install"}
	caskArgs := []string{"install", "--cask"}
	installed := make([]SystemInstall, 0, len(engines))
	for _, engine := range engines {
		if pkg, ok := formulae[engine]; ok {
			formulaArgs = append(formulaArgs, pkg)
			installed = append(installed, SystemInstall{Engine: engine, Manager: "homebrew", Package: pkg})
			continue
		}
		if pkg, ok := casks[engine]; ok {
			caskArgs = append(caskArgs, pkg)
			installed = append(installed, SystemInstall{Engine: engine, Manager: "homebrew-cask", Package: pkg})
			continue
		}
		return nil, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unsupported dependency %s", engine))
	}
	if len(formulaArgs) > 1 {
		if err := i.runPackageCommand(ctx, "Homebrew could not install File2X formulae", brew, formulaArgs...); err != nil {
			return nil, err
		}
	}
	if len(caskArgs) > 2 {
		if err := i.runPackageCommand(ctx, "Homebrew could not install LibreOffice", brew, caskArgs...); err != nil {
			return nil, err
		}
	}
	return installed, nil
}

type linuxManager struct {
	name     string
	packages map[string]string
	update   []string
	install  []string
}

func (i *SystemInstaller) installWithLinuxPackageManager(ctx context.Context, engines []string) ([]SystemInstall, error) {
	managers := []linuxManager{
		{
			name: "apt-get",
			packages: map[string]string{
				"imagemagick": "imagemagick", "ffmpeg": "ffmpeg",
				"mupdf": "mupdf-tools", "libreoffice": "libreoffice",
			},
			update: []string{"update"}, install: []string{"install", "-y"},
		},
		{
			name: "dnf",
			packages: map[string]string{
				"imagemagick": "ImageMagick", "ffmpeg": "ffmpeg-free",
				"mupdf": "mupdf", "libreoffice": "libreoffice",
			},
			install: []string{"install", "-y"},
		},
		{
			name: "pacman",
			packages: map[string]string{
				"imagemagick": "imagemagick", "ffmpeg": "ffmpeg",
				"mupdf": "mupdf-tools", "libreoffice": "libreoffice-fresh",
			},
			install: []string{"-S", "--needed", "--noconfirm"},
		},
		{
			name: "apk",
			packages: map[string]string{
				"imagemagick": "imagemagick", "ffmpeg": "ffmpeg",
				"mupdf": "mupdf-tools", "libreoffice": "libreoffice",
			},
			install: []string{"add", "--no-cache"},
		},
		{
			name: "zypper",
			packages: map[string]string{
				"imagemagick": "ImageMagick", "ffmpeg": "ffmpeg-7",
				"mupdf": "mupdf", "libreoffice": "libreoffice",
			},
			install: []string{"--non-interactive", "install"},
		},
	}
	var selected linuxManager
	var managerPath string
	for _, candidate := range managers {
		path, err := i.lookPath(candidate.name)
		if err == nil {
			selected = candidate
			managerPath = path
			break
		}
	}
	if managerPath == "" {
		return nil, apperr.New(apperr.KindDependency, "no supported Linux package manager found; expected apt-get, dnf, pacman, apk, or zypper")
	}
	executable := managerPath
	prefix := []string{}
	if sudo, err := i.lookPath("sudo"); err == nil {
		executable = sudo
		prefix = []string{managerPath}
	}
	args := append(append([]string(nil), prefix...), selected.install...)
	installed := make([]SystemInstall, 0, len(engines))
	for _, engine := range engines {
		pkg, ok := selected.packages[engine]
		if !ok {
			return nil, apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unsupported dependency %s", engine))
		}
		args = append(args, pkg)
		installed = append(installed, SystemInstall{Engine: engine, Manager: selected.name, Package: pkg})
	}
	if len(selected.update) > 0 {
		updateArgs := append(append([]string(nil), prefix...), selected.update...)
		if err := i.runPackageCommand(ctx, selected.name+" could not refresh package metadata", executable, updateArgs...); err != nil {
			return nil, err
		}
	}
	if err := i.runPackageCommand(ctx, selected.name+" could not install File2X dependencies", executable, args...); err != nil {
		return nil, err
	}
	return installed, nil
}

func (i *SystemInstaller) runPackageCommand(ctx context.Context, message, executable string, args ...string) error {
	var result processx.Result
	var err error
	if interactive, ok := i.runner.(processx.InteractiveRunner); ok {
		result, err = interactive.RunInteractive(ctx, nil, executable, args...)
	} else {
		result, err = i.runner.Run(ctx, nil, executable, args...)
	}
	if err == nil {
		return nil
	}
	detail := strings.TrimSpace(result.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(result.Stdout)
	}
	if detail != "" {
		err = fmt.Errorf("%w: %s", err, detail)
	}
	return apperr.Wrap(apperr.KindDependency, message, err)
}
