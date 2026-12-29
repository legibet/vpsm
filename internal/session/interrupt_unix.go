//go:build !windows

package session

import (
	"os/exec"
	"syscall"
)

func isInterruptExitError(exitErr *exec.ExitError) bool {
	if exitErr == nil || exitErr.ProcessState == nil {
		return false
	}

	status, ok := exitErr.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}
