//go:build darwin || linux

package agent

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// The Python probe and Poppler may run through launchers. Give only this
// command and its descendants a process group, never the service's group.
func isolateProposalProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		if pid <= 1 {
			return cmd.Process.Kill()
		}
		err := syscall.Kill(-pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
