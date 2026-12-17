package cli

import (
	"context"
	"fmt"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	updatex "github.com/ignaciomontenegroc/file2x/internal/update"
	"github.com/spf13/cobra"
)

type selfUpdateRunner interface {
	Run(context.Context, bool) (updatex.Result, error)
}

func newDefaultUpdateRunner(build BuildInfo) selfUpdateRunner {
	return updatex.NewService(build.ReleaseVersion, build.Dirty)
}

func (a *App) updateCommand() *cobra.Command {
	var check bool
	command := &cobra.Command{
		Use:   "update",
		Short: "Check for or install the latest stable File2X release",
		Args:  exactArgs(0),
		RunE: func(command *cobra.Command, _ []string) error {
			ctx, cancel, err := a.operationContext(command.Context())
			if err != nil {
				return err
			}
			defer cancel()
			result, err := a.updater.Run(ctx, check)
			if err != nil {
				message := "File2X update failed; the original installation was preserved"
				if !updatex.OriginalInstallationPreserved(err) {
					message = "File2X update failed; recovery files were retained, but the installation state could not be proven"
				}
				failure := apperr.Wrap(apperr.KindOf(err), message, err)
				if a.json {
					_, _ = fmt.Fprintln(a.errOut, failure)
				}
				return failure
			}
			if a.json {
				return a.writeJSON(envelope{OK: true, Command: "update", Data: result})
			}
			switch result.Status {
			case updatex.StatusUpToDate:
				_, _ = fmt.Fprintf(a.out, "File2X %s is already up to date.\n", result.CurrentVersion)
			case updatex.StatusUpdateAvailable:
				_, _ = fmt.Fprintf(a.out, "File2X %s is available; current version is %s.\n", result.LatestVersion, result.CurrentVersion)
			case updatex.StatusInstalled:
				_, _ = fmt.Fprintf(a.out, "Updated File2X from %s to %s at %s.\n", result.CurrentVersion, result.LatestVersion, result.Executable)
			case updatex.StatusStaged:
				_, _ = fmt.Fprintf(a.out, "File2X %s is staged and will finish installing automatically after this process exits.\n", result.LatestVersion)
			case updatex.StatusDevelopmentBuild:
				latest := "No stable File2X release has been published yet."
				if result.LatestVersion != "" {
					latest = fmt.Sprintf("The latest stable release is %s.", result.LatestVersion)
				}
				_, _ = fmt.Fprintf(a.out, "This File2X executable is a development build (%s), so self-update cannot compare it with published releases. %s\nTo update a build made from source, rebuild it from an up-to-date checkout with `go install -trimpath -buildvcs=false ./cmd/file2x`.\n", result.CurrentVersion, latest)
			default:
				return apperr.New(apperr.KindInternal, "self-update returned an unknown status")
			}
			return nil
		},
	}
	command.Flags().BoolVar(&check, "check", false, "check for a newer stable release without changing files")
	return command
}
