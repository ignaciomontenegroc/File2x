package deps

import (
	"context"
	"errors"
	"slices"
	"testing"

	processx "github.com/ignaciomontenegroc/file2x/internal/process"
)

type systemInstallCall struct {
	executable  string
	args        []string
	interactive bool
}

type systemInstallRunner struct {
	executable string
	args       []string
	calls      []systemInstallCall
}

func (r *systemInstallRunner) Run(_ context.Context, _ []string, executable string, args ...string) (processx.Result, error) {
	r.executable = executable
	r.args = append([]string(nil), args...)
	r.calls = append(r.calls, systemInstallCall{executable: executable, args: append([]string(nil), args...)})
	return processx.Result{}, nil
}

func (r *systemInstallRunner) RunInteractive(_ context.Context, _ []string, executable string, args ...string) (processx.Result, error) {
	r.executable = executable
	r.args = append([]string(nil), args...)
	r.calls = append(r.calls, systemInstallCall{executable: executable, args: append([]string(nil), args...), interactive: true})
	return processx.Result{}, nil
}

func TestSystemInstallerUsesScoopForEveryWindowsEngine(t *testing.T) {
	runner := &systemInstallRunner{}
	installer := NewSystemInstaller(runner)
	installer.goos = "windows"
	installer.pathExists = func(string) bool { return true }
	installer.lookPath = func(name string) (string, error) {
		switch name {
		case "pwsh":
			return `C:\PowerShell\pwsh.exe`, nil
		case "scoop.ps1":
			return `C:\Scoop\scoop.ps1`, nil
		default:
			return "", errors.New("unexpected executable")
		}
	}
	engines := []string{"imagemagick", "ffmpeg", "mupdf", "libreoffice"}
	installed, err := installer.Install(context.Background(), engines)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", `C:\Scoop\scoop.ps1`, "install",
		"main/imagemagick", "main/ffmpeg", "extras/mupdf", "extras/libreoffice",
	}
	if runner.executable != `C:\PowerShell\pwsh.exe` || !slices.Equal(runner.args, wantArgs) {
		t.Fatalf("executable = %q, args = %#v", runner.executable, runner.args)
	}
	if len(installed) != len(engines) {
		t.Fatalf("installed = %#v", installed)
	}
}

func TestSystemInstallerAddsMissingScoopBucket(t *testing.T) {
	runner := &systemInstallRunner{}
	installer := NewSystemInstaller(runner)
	installer.goos = "windows"
	installer.pathExists = func(string) bool { return false }
	installer.lookPath = func(name string) (string, error) {
		if name == "pwsh" {
			return `C:\PowerShell\pwsh.exe`, nil
		}
		return `C:\Scoop\shims\scoop.ps1`, nil
	}
	if _, err := installer.Install(context.Background(), []string{"libreoffice"}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 2 || !slices.Equal(runner.calls[0].args[len(runner.calls[0].args)-3:], []string{"bucket", "add", "extras"}) ||
		runner.calls[1].args[len(runner.calls[1].args)-2] != "install" || runner.calls[1].args[len(runner.calls[1].args)-1] != "extras/libreoffice" {
		t.Fatalf("unexpected Scoop calls: %#v", runner.calls)
	}
}

func TestSystemInstallerUsesHomebrewForEveryMacOSEngine(t *testing.T) {
	runner := &systemInstallRunner{}
	installer := NewSystemInstaller(runner)
	installer.goos = "darwin"
	installer.lookPath = func(name string) (string, error) {
		if name == "brew" {
			return `/opt/homebrew/bin/brew`, nil
		}
		return "", errors.New("unexpected executable")
	}
	engines := []string{"imagemagick", "ffmpeg", "mupdf", "libreoffice"}
	installed, err := installer.Install(context.Background(), engines)
	if err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls = %#v", runner.calls)
	}
	if !runner.calls[0].interactive || !runner.calls[1].interactive {
		t.Fatalf("Homebrew calls were not interactive: %#v", runner.calls)
	}
	if !slices.Equal(runner.calls[0].args, []string{"install", "imagemagick-full", "ffmpeg", "mupdf-tools"}) {
		t.Fatalf("formula arguments = %#v", runner.calls[0].args)
	}
	if !slices.Equal(runner.calls[1].args, []string{"install", "--cask", "libreoffice"}) {
		t.Fatalf("cask arguments = %#v", runner.calls[1].args)
	}
	if len(installed) != len(engines) || installed[2].Package != "mupdf-tools" || installed[3].Manager != "homebrew-cask" {
		t.Fatalf("installed = %#v", installed)
	}
}

func TestSystemInstallerUsesSupportedLinuxPackageManagers(t *testing.T) {
	tests := []struct {
		name       string
		manager    string
		packages   []string
		updateArgs []string
		install    []string
	}{
		{
			name: "debian", manager: "apt-get",
			packages:   []string{"imagemagick", "ffmpeg", "mupdf-tools", "libreoffice"},
			updateArgs: []string{"/usr/bin/apt-get", "update"},
			install:    []string{"/usr/bin/apt-get", "install", "-y"},
		},
		{
			name: "fedora", manager: "dnf",
			packages: []string{"ImageMagick", "ffmpeg-free", "mupdf", "libreoffice"},
			install:  []string{"/usr/bin/dnf", "install", "-y"},
		},
		{
			name: "arch", manager: "pacman",
			packages: []string{"imagemagick", "ffmpeg", "mupdf-tools", "libreoffice-fresh"},
			install:  []string{"/usr/bin/pacman", "-S", "--needed", "--noconfirm"},
		},
		{
			name: "alpine", manager: "apk",
			packages: []string{"imagemagick", "ffmpeg", "mupdf-tools", "libreoffice"},
			install:  []string{"/usr/bin/apk", "add", "--no-cache"},
		},
		{
			name: "opensuse", manager: "zypper",
			packages: []string{"ImageMagick", "ffmpeg-7", "mupdf", "libreoffice"},
			install:  []string{"/usr/bin/zypper", "--non-interactive", "install"},
		},
	}
	engines := []string{"imagemagick", "ffmpeg", "mupdf", "libreoffice"}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &systemInstallRunner{}
			installer := NewSystemInstaller(runner)
			installer.goos = "linux"
			installer.lookPath = func(name string) (string, error) {
				switch name {
				case test.manager:
					return "/usr/bin/" + name, nil
				case "sudo":
					return "/usr/bin/sudo", nil
				default:
					return "", errors.New("not found")
				}
			}
			installed, err := installer.Install(context.Background(), engines)
			if err != nil {
				t.Fatal(err)
			}
			offset := 0
			if len(test.updateArgs) > 0 {
				if runner.calls[0].executable != "/usr/bin/sudo" || !slices.Equal(runner.calls[0].args, test.updateArgs) {
					t.Fatalf("update call = %#v", runner.calls[0])
				}
				offset = 1
			}
			wantInstall := append(append([]string(nil), test.install...), test.packages...)
			if runner.calls[offset].executable != "/usr/bin/sudo" || !slices.Equal(runner.calls[offset].args, wantInstall) {
				t.Fatalf("install call = %#v, want args %#v", runner.calls[offset], wantInstall)
			}
			if len(installed) != len(engines) || installed[0].Manager != test.manager {
				t.Fatalf("installed = %#v", installed)
			}
		})
	}
}

func TestSystemInstallerFailsClearlyWithoutSupportedLinuxManager(t *testing.T) {
	installer := NewSystemInstaller(&systemInstallRunner{})
	installer.goos = "linux"
	installer.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if _, err := installer.Install(context.Background(), []string{"ffmpeg"}); err == nil {
		t.Fatal("expected missing package manager error")
	}
}

func TestSystemInstallerRunsLinuxManagerDirectlyWithoutSudo(t *testing.T) {
	runner := &systemInstallRunner{}
	installer := NewSystemInstaller(runner)
	installer.goos = "linux"
	installer.lookPath = func(name string) (string, error) {
		if name == "dnf" {
			return "/usr/bin/dnf", nil
		}
		return "", errors.New("not found")
	}
	if _, err := installer.Install(context.Background(), []string{"ffmpeg"}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 || runner.calls[0].executable != "/usr/bin/dnf" ||
		!slices.Equal(runner.calls[0].args, []string{"install", "-y", "ffmpeg-free"}) {
		t.Fatalf("unexpected direct package-manager call: %#v", runner.calls)
	}
}

func TestSystemInstallerFailsClearlyWithoutScoop(t *testing.T) {
	installer := NewSystemInstaller(&systemInstallRunner{})
	installer.goos = "windows"
	installer.pathExists = func(string) bool { return true }
	installer.lookPath = func(name string) (string, error) {
		if name == "pwsh" {
			return `C:\PowerShell\pwsh.exe`, nil
		}
		return "", errors.New("not found")
	}
	if _, err := installer.Install(context.Background(), []string{"libreoffice"}); err == nil {
		t.Fatal("expected missing Scoop error")
	}
}
