package sshutil

import (
	"io"
	"os"
	"strings"
)

const (
	askpassModeEnv       = "VPSM_SSH_ASKPASS"
	askpassPasswordEnv   = "VPSM_SSH_PASSWORD"
	askpassPassphraseEnv = "VPSM_SSH_PASSPHRASE"
)

// IsAskpassMode reports whether ssh invoked the current process as its
// SSH_ASKPASS helper.
func IsAskpassMode() bool {
	return os.Getenv(askpassModeEnv) == "1"
}

// RunAskpass answers the ssh prompt in args with the stored password or key
// passphrase.
func RunAskpass(args []string, stdout io.Writer) error {
	secretEnv := askpassPasswordEnv
	if strings.Contains(strings.ToLower(strings.Join(args, " ")), "passphrase") {
		secretEnv = askpassPassphraseEnv
	}

	_, err := io.WriteString(stdout, os.Getenv(secretEnv)+"\n")
	return err
}
