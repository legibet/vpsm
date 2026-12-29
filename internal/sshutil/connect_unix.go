//go:build !windows

package sshutil

import (
	"os/exec"
	"syscall"
)

func configureInteractiveCancel(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = interactiveCancelWaitDelay
}
