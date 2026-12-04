//go:build darwin || linux

package systemjobcli

import (
	"os"
	"os/exec"
	"syscall"
)

func prepareCommandCancellation(cmd *exec.Cmd) func() {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		// Kill the whole process group immediately. A delayed escalation can
		// outlive the shell and risk signaling a reused group ID; killing only
		// the shell can orphan the CLI it launched.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if err == syscall.ESRCH {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	return func() {}
}
