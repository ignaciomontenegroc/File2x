package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
)

func TestTestCommandDefaultsToFullSuite(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	var received []string
	app.runTestSuite = func(_ context.Context, args []string, stdout, _ io.Writer) error {
		received = append([]string(nil), args...)
		_, _ = io.WriteString(stdout, "suite passed\n")
		return nil
	}

	if err := app.Execute(context.Background(), []string{"test"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(received, []string{"full"}) {
		t.Fatalf("runner args = %q, want [full]", received)
	}
	if output.String() != "suite passed\n" {
		t.Fatalf("output = %q", output.String())
	}
}

func TestTestCommandForwardsSuiteOptionsAsTypedArguments(t *testing.T) {
	app := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
	var received []string
	app.runTestSuite = func(_ context.Context, args []string, _, _ io.Writer) error {
		received = append([]string(nil), args...)
		return nil
	}

	args := []string{"test", "live", "--keep-going", "--coverage-min", "72.5", "--require-live"}
	if err := app.Execute(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	want := []string{"live", "-keep-going", "-coverage-min=72.5", "-require-live"}
	if !reflect.DeepEqual(received, want) {
		t.Fatalf("runner args = %q, want %q", received, want)
	}
}

func TestTestCommandForwardsReleaseSuite(t *testing.T) {
	app := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
	var received []string
	app.runTestSuite = func(_ context.Context, args []string, _, _ io.Writer) error {
		received = append([]string(nil), args...)
		return nil
	}

	if err := app.Execute(context.Background(), []string{"test", "release"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(received, []string{"release"}) {
		t.Fatalf("runner args = %q, want [release]", received)
	}
}

func TestTestCommandRejectsInvalidModeCoverageAndJSON(t *testing.T) {
	for name, args := range map[string][]string{
		"mode":     {"test", "slow"},
		"coverage": {"test", "--coverage-min", "101"},
		"json":     {"test", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			app := New(&bytes.Buffer{}, &bytes.Buffer{}, BuildInfo{})
			app.runTestSuite = func(context.Context, []string, io.Writer, io.Writer) error {
				t.Fatal("runner must not be called")
				return nil
			}
			err := app.Execute(context.Background(), args)
			if err == nil || apperr.KindOf(err) != apperr.KindInvalidInput {
				t.Fatalf("error = %v, want invalid_input", err)
			}
		})
	}
}

func TestRootHelpListsTestCommand(t *testing.T) {
	var output bytes.Buffer
	app := New(&output, &bytes.Buffer{}, BuildInfo{})
	if err := app.Execute(context.Background(), []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "test") || !strings.Contains(output.String(), "Run the File2X source regression suite") {
		t.Fatalf("root help does not list test command:\n%s", output.String())
	}
}

func TestSourceRepositoryRootFindsCheckoutFromNestedDirectory(t *testing.T) {
	repository := t.TempDir()
	runnerDirectory := filepath.Join(repository, "tools", "testsuite")
	if err := os.MkdirAll(runnerDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repository, "go.mod"), []byte("module example.test/file2x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runnerDirectory, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(repository, "internal", "cli")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	found, err := sourceRepositoryRoot(nested)
	if err != nil {
		t.Fatal(err)
	}
	if found != repository {
		t.Fatalf("repository = %q, want %q", found, repository)
	}
}

func TestSourceRepositoryRootRejectsNonCheckout(t *testing.T) {
	_, err := sourceRepositoryRoot(t.TempDir())
	if err == nil || apperr.KindOf(err) != apperr.KindInvalidInput {
		t.Fatalf("error = %v, want invalid_input", err)
	}
}
