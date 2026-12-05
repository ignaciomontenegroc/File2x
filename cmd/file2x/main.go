package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/cli"
	updatex "github.com/ignaciomontenegroc/file2x/internal/update"
)

const defaultPublicVersion = "1.0"

var (
	publicVersion  string
	releaseVersion = "dev"
	dirtyBuild     = "false"
)

func main() {
	if updatex.IsHelperInvocation(os.Args[1:]) {
		if err := updatex.RunHelper(os.Args[1:]); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "File2X update helper failed:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, currentBuildInfo()))
}

func currentBuildInfo() cli.BuildInfo {
	build := cli.BuildInfo{PublicVersion: publicVersion, ReleaseVersion: releaseVersion, Dirty: dirtyBuild == "true"}
	if info, ok := debug.ReadBuildInfo(); ok {
		return resolveBuildInfo(build, *info)
	}
	return resolveBuildInfo(build, debug.BuildInfo{})
}

func resolveBuildInfo(build cli.BuildInfo, info debug.BuildInfo) cli.BuildInfo {
	if (build.ReleaseVersion == "" || build.ReleaseVersion == "dev") && info.Main.Version != "" && info.Main.Version != "(devel)" {
		build.ReleaseVersion = info.Main.Version
	}

	for _, setting := range info.Settings {
		if setting.Key == "vcs.modified" && setting.Value == "true" {
			build.Dirty = true
		}
	}
	if build.PublicVersion == "" {
		if derived, err := updatex.PublicVersionForRelease(build.ReleaseVersion); err == nil {
			build.PublicVersion = derived
		} else {
			build.PublicVersion = defaultPublicVersion
		}
	}
	if build.ReleaseVersion == "" {
		build.ReleaseVersion = "dev"
	}
	return build
}

func run(ctx context.Context, args []string, out, errOut io.Writer, build cli.BuildInfo) int {
	app := cli.New(out, errOut, build)
	if err := app.Execute(ctx, args); err != nil {
		if !app.JSONEnabled() {
			_, _ = fmt.Fprintln(errOut, err)
		}
		return apperr.ExitCode(err)
	}
	return 0
}
