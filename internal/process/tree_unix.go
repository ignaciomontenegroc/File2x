//go:build linux || darwin

package process

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type unixProcessTree struct{ pid int }

func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcessTree(cmd *exec.Cmd) (unixProcessTree, error) {
	return unixProcessTree{pid: cmd.Process.Pid}, nil
}

func (t unixProcessTree) Kill() error  { return syscall.Kill(-t.pid, syscall.SIGKILL) }
func (t unixProcessTree) Close() error { return nil }

func hasReparsePoint(os.FileInfo) bool { return false }

func isTransientPathRace(err error) bool { return errors.Is(err, os.ErrNotExist) }
