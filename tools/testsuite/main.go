package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultCoverageMinimum = 65.0

type config struct {
	Mode            string
	KeepGoing       bool
	CoverageMinimum float64
	RequireLive     bool
}

type stage struct {
	Name     string
	Command  string
	Args     []string
	Env      map[string]string
	Capture  bool
	Validate func([]byte) error
}

type stageResult struct {
	Name       string   `json:"name"`
	Command    []string `json:"command"`
	Status     string   `json:"status"`
	DurationMS int64    `json:"duration_ms"`
	Error      string   `json:"error,omitempty"`
}

type report struct {
	Schema      int           `json:"schema"`
	Mode        string        `json:"mode"`
	Status      string        `json:"status"`
	GoVersion   string        `json:"go_version"`
	OS          string        `json:"os"`
	Arch        string        `json:"arch"`
	StartedAt   time.Time     `json:"started_at"`
	FinishedAt  time.Time     `json:"finished_at"`
	DurationMS  int64         `json:"duration_ms"`
	CoverageMin float64       `json:"coverage_minimum"`
	Stages      []stageResult `json:"stages"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseConfig(args, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	root, err := repositoryRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	verificationDir := filepath.Join(root, ".verification")
	if err := os.MkdirAll(verificationDir, 0o755); err != nil {
		_, _ = fmt.Fprintf(stderr, "create verification directory: %v\n", err)
		return 1
	}

	started := time.Now()
	record := report{
		Schema:      1,
		Mode:        cfg.Mode,
		Status:      "passed",
		GoVersion:   runtime.Version(),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		StartedAt:   started.UTC(),
		CoverageMin: cfg.CoverageMinimum,
	}
	reportPath := filepath.Join(verificationDir, "test-report.json")

	packages, discoverResult := discoverPackages(root)
	record.Stages = append(record.Stages, discoverResult)
	if discoverResult.Status == "failed" {
		record.Status = "failed"
		finishReport(&record, started)
		_ = writeReport(reportPath, record)
		_, _ = fmt.Fprintf(stderr, "Package discovery failed: %s\n", discoverResult.Error)
		return 1
	}

	deterministic := filterDeterministicPackages(packages)
	stages := buildStages(cfg, deterministic, verificationDir)
	ctx := context.Background()
	failed := false
	for index, item := range stages {
		_, _ = fmt.Fprintf(stdout, "\n[%d/%d] %s\n", index+1, len(stages), item.Name)
		_, _ = fmt.Fprintln(stdout, formatCommand(item.Command, item.Args))
		result := executeStage(ctx, root, item, stdout, stderr)
		record.Stages = append(record.Stages, result)
		if result.Status == "failed" {
			failed = true
			record.Status = "failed"
			_, _ = fmt.Fprintf(stderr, "FAILED: %s: %s\n", item.Name, result.Error)
			if !cfg.KeepGoing {
				break
			}
		} else {
			_, _ = fmt.Fprintf(stdout, "PASSED: %s (%s)\n", item.Name, time.Duration(result.DurationMS)*time.Millisecond)
		}
	}

	finishReport(&record, started)
	if err := writeReport(reportPath, record); err != nil {
		_, _ = fmt.Fprintf(stderr, "write test report: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "\nTest report: %s\n", reportPath)
	if failed {
		_, _ = fmt.Fprintf(stderr, "Suite %s failed after %s.\n", cfg.Mode, time.Duration(record.DurationMS)*time.Millisecond)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Suite %s passed in %s.\n", cfg.Mode, time.Duration(record.DurationMS)*time.Millisecond)
	return 0
}

func parseConfig(args []string, output io.Writer) (config, error) {
	cfg := config{Mode: "full", CoverageMinimum: defaultCoverageMinimum}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cfg.Mode = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet("testsuite", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.BoolVar(&cfg.KeepGoing, "keep-going", false, "continue independent stages after a failure")
	flags.Float64Var(&cfg.CoverageMinimum, "coverage-min", defaultCoverageMinimum, "minimum deterministic statement coverage")
	flags.BoolVar(&cfg.RequireLive, "require-live", false, "fail when a live engine is unavailable")
	if err := flags.Parse(args); err != nil {
		return config{}, err
	}
	if flags.NArg() != 0 {
		return config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	valid := map[string]bool{"quick": true, "full": true, "race": true, "release": true, "live": true, "all": true}
	if !valid[cfg.Mode] {
		return config{}, fmt.Errorf("unknown suite %q; use quick, full, race, release, live, or all", cfg.Mode)
	}
	if cfg.CoverageMinimum < 0 || cfg.CoverageMinimum > 100 {
		return config{}, errors.New("-coverage-min must be between 0 and 100")
	}
	if cfg.Mode == "all" {
		cfg.RequireLive = true
	}
	return cfg, nil
}

func repositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	for {
		if stat, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil && stat.Mode().IsRegular() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run the suite from the File2X repository")
		}
		dir = parent
	}
}

func discoverPackages(root string) ([]string, stageResult) {
	command := exec.Command("go", "list", "./...")
	command.Dir = root
	return discoverPackagesWithCommand(command)
}

func discoverPackagesWithCommand(command *exec.Cmd) ([]string, stageResult) {
	started := time.Now()
	output, err := command.Output()
	result := stageResult{
		Name:       "Discover Go packages",
		Command:    []string{"go", "list", "./..."},
		Status:     "passed",
		DurationMS: time.Since(started).Milliseconds(),
	}
	if err != nil {
		result.Status = "failed"
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			// Output retains a bounded stderr sample for failed commands.
			result.Error = strings.TrimSpace(string(exitError.Stderr))
		}
		if result.Error == "" {
			result.Error = err.Error()
		}
		return nil, result
	}
	packages := strings.Fields(string(output))
	sort.Strings(packages)
	if len(packages) == 0 {
		result.Status = "failed"
		result.Error = "go list returned no packages"
	}
	return packages, result
}

func filterDeterministicPackages(packages []string) []string {
	filtered := make([]string, 0, len(packages))
	for _, name := range packages {
		if strings.HasSuffix(name, "/internal/integration") {
			continue
		}
		filtered = append(filtered, name)
	}
	return filtered
}

func buildStages(cfg config, packages []string, verificationDir string) []stage {
	coveragePath := filepath.Join(verificationDir, "coverage.out")
	binaryName := "file2x"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(verificationDir, binaryName)

	quick := stage{
		Name:    "Deterministic tests",
		Command: "go",
		Args:    append([]string{"test", "-short", "-count=1", "-timeout=5m"}, packages...),
		Env:     map[string]string{"FILE2X_LIVE_TEST": "0", "FILE2X_LIVE_REQUIRED": "0"},
	}
	full := []stage{
		{
			Name:    "Formatting",
			Command: "gofmt",
			Args:    []string{"-l", "cmd", "internal", "tools"},
			Capture: true,
			Validate: func(output []byte) error {
				if files := strings.TrimSpace(string(output)); files != "" {
					return fmt.Errorf("files require gofmt:\n%s", files)
				}
				return nil
			},
		},
		{Name: "Whitespace errors", Command: "git", Args: []string{"diff", "--check"}},
		{Name: "Module checksums", Command: "go", Args: []string{"mod", "verify"}},
		{Name: "Module graph", Command: "go", Args: []string{"mod", "tidy", "-diff"}},
		{Name: "Static analysis", Command: "go", Args: append([]string{"vet"}, packages...)},
		{
			Name:    "Deterministic tests with coverage",
			Command: "go",
			Args:    append([]string{"test", "-count=1", "-timeout=8m", "-covermode=atomic", "-coverprofile=" + coveragePath}, packages...),
			Env:     map[string]string{"FILE2X_LIVE_TEST": "0", "FILE2X_LIVE_REQUIRED": "0"},
		},
		{
			Name:    "Coverage threshold",
			Command: "go",
			Args:    []string{"tool", "cover", "-func=" + coveragePath},
			Capture: true,
			Validate: func(output []byte) error {
				coverage, err := parseCoverageTotal(output)
				if err != nil {
					return err
				}
				if coverage < cfg.CoverageMinimum {
					return fmt.Errorf("coverage %.1f%% is below required %.1f%%", coverage, cfg.CoverageMinimum)
				}
				return nil
			},
		},
		{Name: "Production build", Command: "go", Args: []string{"build", "-trimpath", "-o", binaryPath, "./cmd/file2x"}},
	}
	race := stage{
		Name:    "Race detector",
		Command: "go",
		Args:    append([]string{"test", "-race", "-count=1", "-timeout=12m"}, packages...),
		Env:     map[string]string{"FILE2X_LIVE_TEST": "0", "FILE2X_LIVE_REQUIRED": "0"},
	}
	release := buildReleaseStages(verificationDir)
	liveRequired := "0"
	if cfg.RequireLive {
		liveRequired = "1"
	}
	live := stage{
		Name:    "Live engine conversions",
		Command: "go",
		Args:    []string{"test", "-v", "-count=1", "-timeout=20m", "./internal/integration"},
		Env:     map[string]string{"FILE2X_LIVE_TEST": "1", "FILE2X_LIVE_REQUIRED": liveRequired},
	}

	switch cfg.Mode {
	case "quick":
		return []stage{quick}
	case "full":
		return full
	case "race":
		return []stage{race}
	case "release":
		return release
	case "live":
		return []stage{live}
	case "all":
		result := append([]stage{}, full...)
		result = append(result, race)
		result = append(result, release...)
		return append(result, live)
	default:
		return []stage{{Name: "Invalid mode", Command: "false"}}
	}
}

func buildReleaseStages(verificationDir string) []stage {
	scannerName := "govulncheck"
	if runtime.GOOS == "windows" {
		scannerName += ".exe"
	}
	scannerDir := filepath.Join(verificationDir, "tools")
	scannerPath := filepath.Join(scannerDir, scannerName)
	stages := []stage{
		{
			Name:    "Prepare pinned vulnerability scanner",
			Command: "go",
			Args:    []string{"install", "golang.org/x/vuln/cmd/govulncheck@v1.9.0"},
			Env: map[string]string{
				"GOBIN":  scannerDir,
				"GOOS":   runtime.GOOS,
				"GOARCH": runtime.GOARCH,
			},
		},
		{
			Name:    "Vulnerability scan",
			Command: scannerPath,
			Args:    []string{"./..."},
		},
		{
			Name:    "Release and license contracts",
			Command: "go",
			Args: []string{
				"test", "-count=1", "-timeout=5m",
				"-run", "^(TestReleaseWorkflowMatchesUpdaterAssetContract|TestWorkflowActionsArePinnedToReviewedCommits|TestReleaseSecurityContract|TestPackagedDependencyLicenseTextsAreComplete)$",
				"./internal/update",
			},
		},
	}
	for _, target := range []struct {
		goos, goarch, suffix string
	}{
		{goos: "windows", goarch: "amd64", suffix: ".exe"},
		{goos: "darwin", goarch: "amd64"},
		{goos: "darwin", goarch: "arm64"},
		{goos: "linux", goarch: "amd64"},
		{goos: "linux", goarch: "arm64"},
	} {
		output := filepath.Join(verificationDir, "file2x-release-"+target.goos+"-"+target.goarch+target.suffix)
		stages = append(stages, stage{
			Name:    "Release build " + target.goos + "/" + target.goarch,
			Command: "go",
			Args: []string{
				"build", "-trimpath", "-buildvcs=false",
				"-ldflags", "-s -w -X main.publicVersion=0.0 -X main.releaseVersion=v0.0.0",
				"-o", output, "./cmd/file2x",
			},
			Env: map[string]string{
				"CGO_ENABLED": "0",
				"GOOS":        target.goos,
				"GOARCH":      target.goarch,
			},
			Validate: func([]byte) error {
				return validateBuiltArtifact(output)
			},
		})
	}
	return stages
}

func validateBuiltArtifact(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect release build %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("release build %q is not a regular file", path)
	}
	if info.Size() == 0 {
		return fmt.Errorf("release build %q is empty", path)
	}
	return nil
}

func executeStage(ctx context.Context, root string, item stage, stdout, stderr io.Writer) stageResult {
	started := time.Now()
	result := stageResult{
		Name:    item.Name,
		Command: append([]string{item.Command}, item.Args...),
		Status:  "passed",
	}
	command := exec.CommandContext(ctx, item.Command, item.Args...)
	command.Dir = root
	command.Env = mergeEnvironment(os.Environ(), item.Env)
	var output []byte
	var err error
	if item.Capture {
		output, err = command.CombinedOutput()
		if len(output) > 0 {
			_, _ = stdout.Write(output)
			if output[len(output)-1] != '\n' {
				_, _ = fmt.Fprintln(stdout)
			}
		}
	} else {
		command.Stdout = stdout
		command.Stderr = stderr
		err = command.Run()
	}
	if err == nil && item.Validate != nil {
		err = item.Validate(output)
	}
	result.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		result.Status = "failed"
		result.Error = err.Error()
	}
	return result
}

func mergeEnvironment(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return append([]string(nil), base...)
	}
	values := make(map[string]string, len(base)+len(overrides))
	spellings := make(map[string]string, len(base)+len(overrides))
	for _, entry := range base {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(name)
		}
		values[key] = value
		spellings[key] = name
	}
	for name, value := range overrides {
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(name)
		}
		values[key] = value
		spellings[key] = name
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, spellings[key]+"="+values[key])
	}
	return result
}

func parseCoverageTotal(output []byte) (float64, error) {
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "total:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			break
		}
		value := strings.TrimSuffix(fields[len(fields)-1], "%")
		coverage, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return 0, fmt.Errorf("parse total coverage %q: %w", value, err)
		}
		return coverage, nil
	}
	return 0, errors.New("coverage output did not contain a total percentage")
}

func formatCommand(command string, args []string) string {
	parts := []string{command}
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t\r\n\"") {
			parts = append(parts, strconv.Quote(arg))
		} else {
			parts = append(parts, arg)
		}
	}
	return strings.Join(parts, " ")
}

func finishReport(record *report, started time.Time) {
	record.FinishedAt = time.Now().UTC()
	record.DurationMS = time.Since(started).Milliseconds()
}

func writeReport(path string, record report) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(filepath.Dir(path), ".test-report-*.json")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(path)
	}
	return os.Rename(tempPath, path)
}
