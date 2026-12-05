package process

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectRunnerPreservesLiteralArguments(t *testing.T) {
	runner := DirectRunner{}
	literal := `folder with spaces/$(not-a-shell);value`
	result, err := runner.Run(context.Background(), []string{"FILE2X_HELPER_MODE=echo"}, os.Args[0], "-test.run=TestRunnerHelperProcess", "--", literal)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stdout != literal {
		t.Fatalf("argument changed: got %q want %q", result.Stdout, literal)
	}
}

func TestDirectRunnerHonorsContextCancellation(t *testing.T) {
	runner := DirectRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := runner.Run(ctx, []string{"FILE2X_HELPER_MODE=sleep"}, os.Args[0], "-test.run=TestRunnerHelperProcess")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
}

func TestDirectRunnerKeepsOnlyBoundedDiagnosticTail(t *testing.T) {
	runner := DirectRunner{}
	result, err := runner.Run(context.Background(), []string{"FILE2X_HELPER_MODE=large-direct-output"}, os.Args[0], "-test.run=TestRunnerHelperProcess")
	if err != nil {
		t.Fatal(err)
	}
	prefixLen := len("[diagnostic output truncated]\n")
	if len(result.Stdout) > maxDirectOutputBytes+prefixLen || !strings.Contains(result.Stdout, "truncated") {
		t.Fatalf("stdout was not bounded: len=%d", len(result.Stdout))
	}
	if len(result.Stderr) > maxDirectOutputBytes+prefixLen || !strings.Contains(result.Stderr, "truncated") {
		t.Fatalf("stderr was not bounded: len=%d", len(result.Stderr))
	}
	if !strings.HasSuffix(result.Stdout, strings.Repeat("x", 64)) {
		t.Fatalf("stdout tail was not preserved: %q", result.Stdout[len(result.Stdout)-80:])
	}
	if !strings.HasSuffix(result.Stderr, strings.Repeat("y", 64)) {
		t.Fatalf("stderr tail was not preserved: %q", result.Stderr[len(result.Stderr)-80:])
	}
}

func TestDirectRunnerTerminatesDescendantTreeOnTimeout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-survived")
	env := []string{"FILE2X_HELPER_MODE=tree-parent", "FILE2X_TREE_MARKER=" + marker}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := (DirectRunner{}).Run(ctx, env, os.Args[0], "-test.run=TestRunnerHelperProcess")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	time.Sleep(900 * time.Millisecond)
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("descendant survived process-tree termination")
	}
}

func TestDirectRunnerStreamsStdoutLines(t *testing.T) {
	runner := DirectRunner{}
	var lines []string
	result, err := runner.RunStreaming(context.Background(), []string{"FILE2X_HELPER_MODE=lines"}, os.Args[0], func(line string) {
		lines = append(lines, line)
	}, "-test.run=TestRunnerHelperProcess")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(lines, ",") != "first,second" || result.Stdout != "first\nsecond\n" {
		t.Fatalf("unexpected stream: lines=%v stdout=%q", lines, result.Stdout)
	}
}

func TestRunSpecReplacesEnvironmentSetsCWDAndPreservesArguments(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FILE2X_SHOULD_NOT_LEAK", "secret")
	runner := DirectRunner{}
	env := helperEnvironment("spec")
	result, err := runner.RunSpec(context.Background(), Spec{Dir: dir, Env: env, ReplaceEnv: true}, os.Args[0], "-test.run=TestRunnerHelperProcess", "--", "literal value")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(strings.TrimSpace(result.Stdout), "|", 3)
	if len(parts) != 3 {
		t.Fatalf("unexpected helper output: %q", result.Stdout)
	}
	actualDir, err := os.Stat(parts[0])
	if err != nil {
		t.Fatalf("stat helper working directory: %v", err)
	}
	expectedDir, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat requested working directory: %v", err)
	}
	if !os.SameFile(actualDir, expectedDir) || parts[1] != "literal value" || parts[2] != "" {
		t.Fatalf("replacement environment, cwd, or arguments mismatch: got %q requested cwd %q", result.Stdout, dir)
	}
}

func TestRunSpecKeepsOnlyBoundedDiagnosticTail(t *testing.T) {
	runner := DirectRunner{}
	result, err := runner.RunSpec(context.Background(), Spec{Env: helperEnvironment("large-output"), ReplaceEnv: true, MaxOutputBytes: 128}, os.Args[0], "-test.run=TestRunnerHelperProcess")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Stderr) > 200 || !strings.Contains(result.Stderr, "truncated") || !strings.HasSuffix(result.Stderr, strings.Repeat("z", 128)) {
		t.Fatalf("diagnostic tail was not bounded: len=%d value=%q", len(result.Stderr), result.Stderr)
	}
}

func TestRunSpecTerminatesDescendantTreeOnTimeout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "descendant-survived")
	env := append(helperEnvironment("tree-parent"), "FILE2X_TREE_MARKER="+marker)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := (DirectRunner{}).RunSpec(ctx, Spec{Env: env, ReplaceEnv: true}, os.Args[0], "-test.run=TestRunnerHelperProcess")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	time.Sleep(900 * time.Millisecond)
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("descendant survived process-tree termination")
	}
}

func TestRunStreamingWatchedEnforcesDiskLimit(t *testing.T) {
	dir := t.TempDir()
	env := append(helperEnvironment("disk"), "FILE2X_DISK_DIR="+dir)
	_, err := (DirectRunner{}).RunStreamingWatched(context.Background(), env, os.Args[0], func(string) {}, dir, 1024, "-test.run=TestRunnerHelperProcess")
	var limitErr *LimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("expected disk limit error, got %v", err)
	}
}

func TestRunSpecEnforcesTransactionDiskLimit(t *testing.T) {
	dir := t.TempDir()
	env := append(helperEnvironment("disk"), "FILE2X_DISK_DIR="+dir)
	_, err := (DirectRunner{}).RunSpec(context.Background(), Spec{Dir: dir, Env: env, ReplaceEnv: true, WatchDir: dir, MaxDiskBytes: 1024}, os.Args[0], "-test.run=TestRunnerHelperProcess")
	var limitErr *LimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("expected disk limit error, got %v", err)
	}
}

func TestDirectoryBytesToleratesDisappearingChildren(t *testing.T) {
	root := t.TempDir()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		for index := 0; index < 500; index++ {
			child := filepath.Join(root, "changing")
			_ = os.MkdirAll(child, 0o700)
			_ = os.WriteFile(filepath.Join(child, "data"), []byte("bounded"), 0o600)
			_ = os.RemoveAll(child)
		}
	}()
	for {
		if _, err := directoryBytes(root); err != nil {
			t.Fatalf("transient child deletion failed the disk watcher: %v", err)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

func TestDirectoryBytesRejectsLinks(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	_, err := directoryBytes(root)
	var limitErr *LimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("expected link rejection, got %v", err)
	}
}

func helperEnvironment(mode string) []string {
	values := []string{"FILE2X_HELPER_MODE=" + mode}
	if coverDir := flag.Lookup("test.gocoverdir"); coverDir != nil && coverDir.Value.String() != "" {
		values = append(values, "GOCOVERDIR="+coverDir.Value.String())
	}
	for _, name := range []string{"SystemRoot", "WINDIR"} {
		if value := os.Getenv(name); value != "" {
			values = append(values, name+"="+value)
		}
	}
	return values
}

func TestRunnerHelperProcess(t *testing.T) {
	switch os.Getenv("FILE2X_HELPER_MODE") {
	case "echo":
		for index, arg := range os.Args {
			if arg == "--" && index+1 < len(os.Args) {
				_, _ = fmt.Fprint(os.Stdout, strings.Join(os.Args[index+1:], "|"))
				os.Exit(0)
			}
		}
		os.Exit(2)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "lines":
		_, _ = fmt.Fprintln(os.Stdout, "first")
		_, _ = fmt.Fprintln(os.Stdout, "second")
		os.Exit(0)
	case "spec":
		cwd, _ := os.Getwd()
		literal := ""
		for index, arg := range os.Args {
			if arg == "--" && index+1 < len(os.Args) {
				literal = os.Args[index+1]
			}
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s|%s|%s", cwd, literal, os.Getenv("FILE2X_SHOULD_NOT_LEAK"))
		os.Exit(0)
	case "large-output":
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("z", 4096))
		os.Exit(0)
	case "large-direct-output":
		payload := maxDirectOutputBytes + 1024
		_, _ = fmt.Fprint(os.Stdout, strings.Repeat("x", payload))
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("y", payload))
		os.Exit(0)
	case "tree-parent":
		child := exec.Command(os.Args[0], "-test.run=TestRunnerHelperProcess")
		child.Env = append(os.Environ(), "FILE2X_HELPER_MODE=tree-child")
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		time.Sleep(30 * time.Second)
	case "tree-child":
		time.Sleep(700 * time.Millisecond)
		_ = os.WriteFile(os.Getenv("FILE2X_TREE_MARKER"), []byte("alive"), 0o600)
		os.Exit(0)
	case "disk":
		_ = os.WriteFile(filepath.Join(os.Getenv("FILE2X_DISK_DIR"), "large.tmp"), make([]byte, 2<<20), 0o600)
		time.Sleep(30 * time.Second)
	}
}
