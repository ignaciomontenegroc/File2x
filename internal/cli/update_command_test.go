package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	updatex "github.com/ignaciomontenegroc/file2x/internal/update"
)

type fakeSelfUpdater struct {
	result updatex.Result
	err    error
	check  bool
	calls  int
	wait   bool
}

func (f *fakeSelfUpdater) Run(ctx context.Context, check bool) (updatex.Result, error) {
	f.calls++
	f.check = check
	if f.wait {
		<-ctx.Done()
		return updatex.Result{}, ctx.Err()
	}
	return f.result, f.err
}

func TestUpdateCommandHumanStatuses(t *testing.T) {
	tests := []struct {
		status string
		want   string
	}{
		{status: updatex.StatusUpToDate, want: "File2X v1.0.0 is already up to date."},
		{status: updatex.StatusUpdateAvailable, want: "File2X v1.1.0 is available; current version is v1.0.0."},
		{status: updatex.StatusInstalled, want: "Updated File2X from v1.0.0 to v1.1.0 at C:\\bin\\file2x.exe."},
		{status: updatex.StatusStaged, want: "File2X v1.1.0 is staged and will finish installing automatically after this process exits."},
	}
	for _, test := range tests {
		t.Run(test.status, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			updater := &fakeSelfUpdater{result: updatex.Result{
				Status: test.status, CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", Executable: `C:\bin\file2x.exe`,
			}}
			app := New(&stdout, &stderr, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0"})
			app.updater = updater
			args := []string{"update"}
			if test.status == updatex.StatusUpdateAvailable {
				args = append(args, "--check")
			}
			if err := app.Execute(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(stdout.String()) != test.want || stderr.Len() != 0 {
				t.Fatalf("unexpected output stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
			if updater.check != (test.status == updatex.StatusUpdateAvailable) {
				t.Fatalf("unexpected --check propagation: %v", updater.check)
			}
		})
	}
}

func TestUpdateCommandReportsDevelopmentBuildCheck(t *testing.T) {
	tests := []struct {
		name   string
		latest string
		want   string
	}{
		{name: "with release", latest: "v1.1.0", want: "The latest stable release is v1.1.0."},
		{name: "without release", want: "No stable File2X release has been published yet."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			updater := &fakeSelfUpdater{result: updatex.Result{Status: updatex.StatusDevelopmentBuild, CurrentVersion: "dev", LatestVersion: test.latest, Platform: "windows/amd64"}}
			app := New(&stdout, &stderr, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "dev"})
			app.updater = updater
			if err := app.Execute(context.Background(), []string{"update", "--check"}); err != nil {
				t.Fatal(err)
			}
			output := stdout.String()
			for _, want := range []string{"development build (dev)", test.want, "go install -trimpath -buildvcs=false ./cmd/file2x"} {
				if !strings.Contains(output, want) {
					t.Fatalf("output %q does not contain %q", output, want)
				}
			}
			if stderr.Len() != 0 || !updater.check {
				t.Fatalf("unexpected stderr=%q check=%v", stderr.String(), updater.check)
			}
		})
	}
}

func TestUpdateCommandJSONSuccessAndFailure(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		updater := &fakeSelfUpdater{result: updatex.Result{Status: updatex.StatusUpdateAvailable, CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", Platform: "windows/amd64"}}
		app := New(&stdout, &stderr, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0"})
		app.updater = updater
		if err := app.Execute(context.Background(), []string{"update", "--check", "--json"}); err != nil {
			t.Fatal(err)
		}
		var response struct {
			OK      bool           `json:"ok"`
			Command string         `json:"command"`
			Data    updatex.Result `json:"data"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
			t.Fatalf("stdout is not JSON: %v: %q", err, stdout.String())
		}
		if !response.OK || response.Command != "update" || response.Data.Status != updatex.StatusUpdateAvailable || stderr.Len() != 0 {
			t.Fatalf("unexpected response: %+v stderr=%q", response, stderr.String())
		}
	})

	t.Run("failure", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		updater := &fakeSelfUpdater{err: apperr.New(apperr.KindDependency, "network failed")}
		app := New(&stdout, &stderr, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0"})
		app.updater = updater
		err := app.Execute(context.Background(), []string{"update", "--json"})
		if err == nil {
			t.Fatal("expected update failure")
		}
		var response struct {
			OK      bool   `json:"ok"`
			Command string `json:"command"`
			Error   struct {
				Kind string `json:"kind"`
			} `json:"error"`
		}
		if jsonErr := json.Unmarshal(stdout.Bytes(), &response); jsonErr != nil {
			t.Fatalf("failure stdout is not JSON: %v: %q", jsonErr, stdout.String())
		}
		if response.OK || response.Command != "update" || response.Error.Kind != string(apperr.KindDependency) {
			t.Fatalf("unexpected error response: %+v", response)
		}
		if !strings.Contains(stderr.String(), "original installation was preserved") {
			t.Fatalf("missing stderr diagnostic: %q", stderr.String())
		}
	})
}

func TestUpdateCommandUsesGlobalTimeout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	updater := &fakeSelfUpdater{wait: true}
	app := New(&stdout, &stderr, BuildInfo{PublicVersion: "1.0", ReleaseVersion: "v1.0.0"})
	app.updater = updater
	err := app.Execute(context.Background(), []string{"update", "--timeout=1ms"})
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
}

func TestRootHelpListsUpdateCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := New(&stdout, &stderr, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "update") {
		t.Fatalf("root help does not list update: %q", stdout.String())
	}
}
