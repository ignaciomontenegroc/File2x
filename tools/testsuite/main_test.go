package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const packageDiscoveryHelperEnv = "FILE2X_TEST_PACKAGE_DISCOVERY_HELPER"

func TestParseConfigModesAndValidation(t *testing.T) {
	tests := []struct {
		args        []string
		wantMode    string
		wantRequire bool
		wantError   bool
	}{
		{args: nil, wantMode: "full"},
		{args: []string{"quick"}, wantMode: "quick"},
		{args: []string{"release"}, wantMode: "release"},
		{args: []string{"live", "-require-live"}, wantMode: "live", wantRequire: true},
		{args: []string{"all"}, wantMode: "all", wantRequire: true},
		{args: []string{"unknown"}, wantError: true},
		{args: []string{"full", "-coverage-min=101"}, wantError: true},
	}
	for _, test := range tests {
		cfg, err := parseConfig(test.args, &strings.Builder{})
		if (err != nil) != test.wantError {
			t.Fatalf("parseConfig(%v) error = %v, wantError=%v", test.args, err, test.wantError)
		}
		if err == nil && (cfg.Mode != test.wantMode || cfg.RequireLive != test.wantRequire) {
			t.Fatalf("parseConfig(%v) = %+v", test.args, cfg)
		}
	}
}

func TestFilterDeterministicPackagesExcludesOnlyLivePackage(t *testing.T) {
	input := []string{
		"example.test/cmd/file2x",
		"example.test/internal/integration",
		"example.test/internal/media",
		"example.test/tools/testsuite",
	}
	got := filterDeterministicPackages(input)
	want := "example.test/cmd/file2x,example.test/internal/media,example.test/tools/testsuite"
	if strings.Join(got, ",") != want {
		t.Fatalf("filtered packages = %v, want %s", got, want)
	}
}

func TestDiscoverPackagesSeparatesPackageOutputFromDiagnostics(t *testing.T) {
	command := exec.Command(os.Args[0], "-test.run=^TestPackageDiscoveryHelperProcess$")
	command.Env = mergeEnvironment(os.Environ(), map[string]string{packageDiscoveryHelperEnv: "success"})

	packages, result := discoverPackagesWithCommand(command)
	want := "example.test/cmd/file2x,example.test/internal/media"
	if result.Status != "passed" || result.Error != "" {
		t.Fatalf("package discovery result = %+v", result)
	}
	if strings.Join(packages, ",") != want {
		t.Fatalf("packages = %v, want %s", packages, want)
	}
}

func TestDiscoverPackagesRetainsDiagnosticsOnFailure(t *testing.T) {
	command := exec.Command(os.Args[0], "-test.run=^TestPackageDiscoveryHelperProcess$")
	command.Env = mergeEnvironment(os.Environ(), map[string]string{packageDiscoveryHelperEnv: "failure"})

	packages, result := discoverPackagesWithCommand(command)
	if packages != nil {
		t.Fatalf("packages = %v, want nil", packages)
	}
	wantError := "go: downloading example.test/dependency v1.2.3"
	if result.Status != "failed" || result.Error != wantError {
		t.Fatalf("package discovery result = %+v, want error %q", result, wantError)
	}
}

func TestPackageDiscoveryHelperProcess(t *testing.T) {
	mode := os.Getenv(packageDiscoveryHelperEnv)
	if mode == "" {
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, "example.test/internal/media")
	_, _ = fmt.Fprintln(os.Stderr, "go: downloading example.test/dependency v1.2.3")
	_, _ = fmt.Fprintln(os.Stdout, "example.test/cmd/file2x")
	if mode == "failure" {
		os.Exit(23)
	}
	if mode != "success" {
		os.Exit(24)
	}
	// Avoid the testing package's PASS line on stdout in the helper process.
	os.Exit(0)
}

func TestParseCoverageTotal(t *testing.T) {
	output := []byte("example/file.go:10:\tthing\t75.0%\ntotal:\t(statements)\t69.3%\n")
	got, err := parseCoverageTotal(output)
	if err != nil || got != 69.3 {
		t.Fatalf("parseCoverageTotal() = %.1f, %v", got, err)
	}
	if _, err := parseCoverageTotal([]byte("no total here")); err == nil {
		t.Fatal("missing total coverage was accepted")
	}
	if _, err := parseCoverageTotal([]byte("total:\t(statements)\tnot-a-percentage%\n")); err == nil {
		t.Fatal("malformed total coverage was accepted")
	}
}

func TestMergeEnvironmentOverridesWithoutDuplicates(t *testing.T) {
	baseName := "FILE2X_TEST_ENV"
	base := []string{baseName + "=old", "UNCHANGED=value"}
	overrideName := baseName
	if runtime.GOOS == "windows" {
		overrideName = strings.ToLower(baseName)
	}
	merged := mergeEnvironment(base, map[string]string{overrideName: "new"})
	joined := strings.Join(merged, "\n")
	if !strings.Contains(joined, overrideName+"=new") || strings.Contains(joined, baseName+"=old") {
		t.Fatalf("environment override failed: %v", merged)
	}
}

func TestBuildStagesKeepsLiveTestsOutOfFullSuite(t *testing.T) {
	packages := []string{"example.test/internal/media"}
	full := buildStages(config{Mode: "full", CoverageMinimum: 65}, packages, t.TempDir())
	for _, item := range full {
		if item.Env["FILE2X_LIVE_TEST"] == "1" {
			t.Fatalf("full suite unexpectedly enabled live tests: %+v", item)
		}
	}
	all := buildStages(config{Mode: "all", CoverageMinimum: 65, RequireLive: true}, packages, t.TempDir())
	last := all[len(all)-1]
	if last.Env["FILE2X_LIVE_TEST"] != "1" || last.Env["FILE2X_LIVE_REQUIRED"] != "1" {
		t.Fatalf("all suite did not require live tests: %+v", last.Env)
	}
}

func TestBuildReleaseStagesScansContractsAndEverySupportedTarget(t *testing.T) {
	verificationDir := t.TempDir()
	stages := buildStages(config{Mode: "release", CoverageMinimum: 65}, nil, verificationDir)
	if len(stages) != 8 {
		t.Fatalf("release stage count = %d, want 8", len(stages))
	}
	if stages[0].Name != "Prepare pinned vulnerability scanner" || !strings.Contains(strings.Join(stages[0].Args, " "), "govulncheck@v1.9.0") || stages[0].Env["GOBIN"] == "" {
		t.Fatalf("release suite scanner preparation = %+v", stages[0])
	}
	if stages[0].Env["GOOS"] != runtime.GOOS || stages[0].Env["GOARCH"] != runtime.GOARCH {
		t.Fatalf("release suite scanner target = GOOS=%q GOARCH=%q, want host GOOS=%q GOARCH=%q", stages[0].Env["GOOS"], stages[0].Env["GOARCH"], runtime.GOOS, runtime.GOARCH)
	}
	if stages[1].Name != "Vulnerability scan" || !strings.Contains(stages[1].Command, "govulncheck") {
		t.Fatalf("release suite vulnerability stage = %+v", stages[1])
	}
	if stages[2].Name != "Release and license contracts" || !strings.Contains(strings.Join(stages[2].Args, " "), "TestPackagedDependencyLicenseTextsAreComplete") {
		t.Fatalf("release suite contract stage = %+v", stages[2])
	}
	wantTargets := []string{"windows/amd64", "darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"}
	for index, target := range wantTargets {
		item := stages[index+3]
		goos, goarch, _ := strings.Cut(target, "/")
		if item.Name != "Release build "+target || item.Env["GOOS"] != goos || item.Env["GOARCH"] != goarch || item.Env["CGO_ENABLED"] != "0" {
			t.Fatalf("release build stage %d = %+v, want %s", index, item, target)
		}
		args := strings.Join(item.Args, " ")
		if !strings.Contains(args, "-buildvcs=false") || !strings.Contains(args, "main.releaseVersion=v0.0.0") || !strings.Contains(args, verificationDir) || item.Validate == nil {
			t.Fatalf("release build arguments for %s = %q", target, args)
		}
	}
}

func TestValidateBuiltArtifactRequiresARegularNonEmptyFile(t *testing.T) {
	directory := t.TempDir()
	if err := validateBuiltArtifact(filepath.Join(directory, "missing")); err == nil {
		t.Fatal("missing release build was accepted")
	}
	if err := validateBuiltArtifact(directory); err == nil {
		t.Fatal("release build directory was accepted")
	}
	empty := filepath.Join(directory, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateBuiltArtifact(empty); err == nil {
		t.Fatal("empty release build was accepted")
	}
	binary := filepath.Join(directory, "file2x")
	if err := os.WriteFile(binary, []byte("test binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := validateBuiltArtifact(binary); err != nil {
		t.Fatalf("non-empty release build was rejected: %v", err)
	}
}

func TestFormatCommandQuotesOnlyArgumentsThatNeedProtection(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "plain", args: []string{"test", "./..."}, want: "go test ./..."},
		{name: "space", args: []string{"test", "path with spaces"}, want: "go test \"path with spaces\""},
		{name: "tab and quote", args: []string{"a\tb", `say "hello"`}, want: `tool "a\tb" "say \"hello\""`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := formatCommand(strings.Fields(test.want)[0], test.args); got != test.want {
				t.Fatalf("formatCommand() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestExecuteStageReportsCommandValidationAndProcessFailures(t *testing.T) {
	t.Run("captured output passes validation", func(t *testing.T) {
		var stdout bytes.Buffer
		result := executeStage(context.Background(), t.TempDir(), stage{
			Name:    "Go version",
			Command: "go",
			Args:    []string{"version"},
			Capture: true,
			Validate: func(output []byte) error {
				if !bytes.Contains(output, []byte("go version")) {
					return errors.New("missing Go version")
				}
				return nil
			},
		}, &stdout, &bytes.Buffer{})
		if result.Status != "passed" || result.Error != "" {
			t.Fatalf("executeStage() = %+v", result)
		}
		if result.Name != "Go version" || strings.Join(result.Command, " ") != "go version" {
			t.Fatalf("stage identity was not preserved: %+v", result)
		}
		if !strings.Contains(stdout.String(), "go version") {
			t.Fatalf("captured output was not forwarded: %q", stdout.String())
		}
	})

	t.Run("validator failure is actionable", func(t *testing.T) {
		result := executeStage(context.Background(), t.TempDir(), stage{
			Name:     "Rejected output",
			Command:  "go",
			Args:     []string{"version"},
			Capture:  true,
			Validate: func([]byte) error { return errors.New("unexpected tool output") },
		}, &bytes.Buffer{}, &bytes.Buffer{})
		if result.Status != "failed" || result.Error != "unexpected tool output" {
			t.Fatalf("validation failure = %+v", result)
		}
	})

	t.Run("process failure is retained", func(t *testing.T) {
		result := executeStage(context.Background(), t.TempDir(), stage{
			Name:    "Invalid Go command",
			Command: "go",
			Args:    []string{"definitely-not-a-go-command"},
			Capture: true,
		}, &bytes.Buffer{}, &bytes.Buffer{})
		if result.Status != "failed" || result.Error == "" {
			t.Fatalf("process failure = %+v", result)
		}
	})

	t.Run("streamed output is forwarded", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		result := executeStage(context.Background(), t.TempDir(), stage{
			Name:    "Streamed Go version",
			Command: "go",
			Args:    []string{"version"},
		}, &stdout, &stderr)
		if result.Status != "passed" || !strings.Contains(stdout.String(), "go version") || stderr.Len() != 0 {
			t.Fatalf("streamed stage = %+v, stdout=%q, stderr=%q", result, stdout.String(), stderr.String())
		}
	})
}

func TestWriteReportAtomicallyReplacesValidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test-report.json")
	started := time.Now().Add(-2 * time.Second)
	record := report{
		Schema:      1,
		Mode:        "full",
		Status:      "passed",
		GoVersion:   runtime.Version(),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		StartedAt:   started.UTC(),
		CoverageMin: 65,
		Stages: []stageResult{{
			Name:    "Deterministic tests",
			Command: []string{"go", "test", "./..."},
			Status:  "passed",
		}},
	}
	finishReport(&record, started)
	if record.FinishedAt.IsZero() || record.DurationMS < 1_000 {
		t.Fatalf("finishReport() did not record elapsed time: %+v", record)
	}

	if err := writeReport(path, record); err != nil {
		t.Fatalf("writeReport() first write: %v", err)
	}
	record.Status = "failed"
	if err := writeReport(path, record); err != nil {
		t.Fatalf("writeReport() replacement: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("report is not newline-terminated: %q", data)
	}
	var decoded report
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("report is not valid JSON: %v\n%s", err, data)
	}
	if decoded.Schema != 1 || decoded.Mode != "full" || decoded.Status != "failed" || len(decoded.Stages) != 1 {
		t.Fatalf("report contract changed: %+v", decoded)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".test-report-*.json"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary reports were not cleaned up: matches=%v err=%v", matches, err)
	}
}
