package main

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/cli"
)

func TestResolveBuildInfoUsesStableModuleVersion(t *testing.T) {
	for moduleVersion, publicVersion := range map[string]string{
		"v1.0.0": "1.0",
		"v1.0.1": "1.0.1",
		"v1.1.0": "1.1",
	} {
		t.Run(moduleVersion, func(t *testing.T) {
			build := resolveBuildInfo(cli.BuildInfo{ReleaseVersion: "dev"}, debug.BuildInfo{
				Main: debug.Module{Version: moduleVersion},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "0123456789abcdef"},
					{Key: "vcs.time", Value: "2026-08-02T00:00:00Z"},
				},
			})
			if build.PublicVersion != publicVersion || build.ReleaseVersion != moduleVersion || build.Dirty {
				t.Fatalf("unexpected resolved build info: %+v", build)
			}
		})
	}
}

func TestResolveBuildInfoPreservesExplicitReleaseValues(t *testing.T) {
	want := cli.BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0"}
	got := resolveBuildInfo(want, debug.BuildInfo{
		Main: debug.Module{Version: "v9.9.9"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "other-commit"},
			{Key: "vcs.time", Value: "other-date"},
		},
	})
	if got != want {
		t.Fatalf("explicit build info changed: got %+v, want %+v", got, want)
	}
}

func TestResolveBuildInfoMarksModifiedCheckout(t *testing.T) {
	build := resolveBuildInfo(cli.BuildInfo{}, debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef"},
			{Key: "vcs.modified", Value: "true"},
		},
	})
	if build.PublicVersion != "1.0" || build.ReleaseVersion != "dev" || !build.Dirty {
		t.Fatalf("unexpected development build info: %+v", build)
	}
}

func TestResolveBuildInfoKeepsDevelopmentProvenanceOutOfPublicVersion(t *testing.T) {
	build := resolveBuildInfo(cli.BuildInfo{}, debug.BuildInfo{
		Main: debug.Module{Version: "v1.0.1-0.20260808130920-cc0f6afdbcbd"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "cc0f6afdbcbd"},
			{Key: "vcs.modified", Value: "true"},
			{Key: "vcs.time", Value: "2026-08-08T13:09:20Z"},
		},
	})
	if build.PublicVersion != "1.0" || !build.Dirty {
		t.Fatalf("public version leaked development provenance: %+v", build)
	}
}

func TestResolveBuildInfoDerivesPublicVersionFromExplicitRelease(t *testing.T) {
	build := resolveBuildInfo(cli.BuildInfo{ReleaseVersion: "v2.3.0"}, debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
	})
	if build.PublicVersion != "2.3" || build.ReleaseVersion != "v2.3.0" {
		t.Fatalf("unexpected resolved build info: %+v", build)
	}
}

func TestRunReturnsVersionContract(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"version", "--json"}, &stdout, &stderr, cli.BuildInfo{
		PublicVersion:  "1.0",
		ReleaseVersion: "v1.0.0",
		Dirty:          true,
	})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("JSON success wrote stderr: %q", stderr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if got, want := stdout.String(), "{\"ok\":true,\"command\":\"version\",\"data\":{\"version\":\"1.0\"}}\n"; got != want {
		t.Fatalf("version JSON = %q, want %q", got, want)
	}
}

func TestRunReturnsExactHumanVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"version"}, &stdout, &stderr, cli.BuildInfo{
		PublicVersion:  "1.0",
		ReleaseVersion: "v1.0.0",
		Dirty:          true,
	})
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if got, want := stdout.String(), "file2x version 1.0\n"; got != want {
		t.Fatalf("human version = %q, want %q", got, want)
	}
}

func TestRunHumanFailurePrintsOnceAndReturnsStableCode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"not-a-format", "missing.file"}, &stdout, &stderr, cli.BuildInfo{})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("human failure wrote stdout: %q", stdout.String())
	}
	if got := strings.Count(strings.TrimSpace(stderr.String()), "invalid target format"); got != 1 {
		t.Fatalf("error should be printed once, got %d occurrences in %q", got, stderr.String())
	}
}

func TestRunJSONFailureDoesNotDuplicateDiagnostics(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"not-a-format", "missing.file", "--json"}, &stdout, &stderr, cli.BuildInfo{})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stderr.Len() != 0 {
		t.Fatalf("JSON failure wrote duplicate stderr: %q", stderr.String())
	}
	var payload struct {
		OK      bool   `json:"ok"`
		Command string `json:"command"`
		Error   struct {
			Kind     string `json:"kind"`
			ExitCode int    `json:"exit_code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if payload.OK || payload.Command != "not-a-format" || payload.Error.Kind != "invalid_input" || payload.Error.ExitCode != 2 {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
}
