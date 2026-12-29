//go:build windows

package sshutil

import "os/exec"

func configureInteractiveCancel(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = interactiveCancelWaitDelay
}
