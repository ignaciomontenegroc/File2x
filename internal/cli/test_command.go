package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/spf13/cobra"
)

type testSuiteRunner func(context.Context, []string, io.Writer, io.Writer) error

var testSuiteModes = map[string]bool{
	"quick":   true,
	"full":    true,
	"race":    true,
	"release": true,
	"live":    true,
	"all":     true,
}

func (a *App) testCommand() *cobra.Command {
	var keepGoing, requireLive bool
	var coverageMinimum float64
	command := &cobra.Command{
		Use:   "test [quick|full|race|release|live|all]",
		Short: "Run the File2X source regression suite",
		Long:  "Run the code-only File2X regression suite from this source checkout. The default suite is full and no Codex or AI service is called.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return apperr.New(apperr.KindInvalidInput, "test accepts at most one suite mode")
			}
			if len(args) == 1 && !testSuiteModes[args[0]] {
				return apperr.New(apperr.KindInvalidInput, fmt.Sprintf("unknown test suite %q; use quick, full, race, release, live, or all", args[0]))
			}
			return nil
		},
		RunE: func(command *cobra.Command, args []string) error {
			if a.json {
				return apperr.New(apperr.KindInvalidInput, "file2x test does not stream JSON; read .verification/test-report.json after the run")
			}
			if coverageMinimum < 0 || coverageMinimum > 100 {
				return apperr.New(apperr.KindInvalidInput, "--coverage-min must be between 0 and 100")
			}
			mode := "full"
			if len(args) == 1 {
				mode = args[0]
			}
			runnerArgs := []string{mode}
			if keepGoing {
				runnerArgs = append(runnerArgs, "-keep-going")
			}
			if command.Flags().Changed("coverage-min") {
				runnerArgs = append(runnerArgs, "-coverage-min="+strconv.FormatFloat(coverageMinimum, 'f', -1, 64))
			}
			if requireLive {
				runnerArgs = append(runnerArgs, "-require-live")
			}
			return a.runTestSuite(command.Context(), runnerArgs, a.out, a.errOut)
		},
	}
	command.Flags().BoolVar(&keepGoing, "keep-going", false, "continue independent stages after a failure")
	command.Flags().Float64Var(&coverageMinimum, "coverage-min", 65, "minimum deterministic statement coverage")
	command.Flags().BoolVar(&requireLive, "require-live", false, "fail when a live engine is unavailable")
	return command
}

func runLocalTestSuite(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	workingDirectory, err := os.Getwd()
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, "resolve the current directory", err)
	}
	repository, err := sourceRepositoryRoot(workingDirectory)
	if err != nil {
		return err
	}
	goArgs := append([]string{"run", "./tools/testsuite"}, args...)
	command := exec.CommandContext(ctx, "go", goArgs...)
	command.Dir = repository
	command.Stdin = os.Stdin
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		return apperr.Wrap(apperr.KindInternal, "File2X test suite failed", err)
	}
	return nil
}

func sourceRepositoryRoot(start string) (string, error) {
	directory, err := filepath.Abs(start)
	if err != nil {
		return "", apperr.Wrap(apperr.KindInternal, "resolve the source checkout path", err)
	}
	for {
		module, moduleErr := os.Stat(filepath.Join(directory, "go.mod"))
		runner, runnerErr := os.Stat(filepath.Join(directory, "tools", "testsuite", "main.go"))
		if moduleErr == nil && module.Mode().IsRegular() && runnerErr == nil && runner.Mode().IsRegular() {
			return directory, nil
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", apperr.New(apperr.KindInvalidInput, "file2x test must run from inside a File2X source checkout")
		}
		directory = parent
	}
}
