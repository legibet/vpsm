//go:build windows

package session

import "os/exec"

func isInterruptExitError(*exec.ExitError) bool {
	return false
}
