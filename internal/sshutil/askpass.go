package sshutil

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	askpassModeEnv       = "VPSM_SSH_ASKPASS"
	askpassPasswordEnv   = "VPSM_SSH_PASSWORD"
	askpassPassphraseEnv = "VPSM_SSH_PASSPHRASE"
)

// IsAskpassMode reports whether the current process was invoked by OpenSSH as
// vpsm's SSH_ASKPASS helper.
func IsAskpassMode() bool {
	return os.Getenv(askpassModeEnv) == "1"
}

// RunAskpass writes the password or key passphrase matching the SSH prompt in
// args verbatim to stdout with a trailing newline.
func RunAskpass(args []string, stdout io.Writer) error {
	return runAskpass(args, os.Getenv, stdout)
}

func runAskpass(args []string, getenv func(string) string, stdout io.Writer) error {
	prompt := strings.Join(args, " ")
	secret := getenv(askpassPasswordEnv)
	if strings.Contains(strings.ToLower(prompt), "passphrase") {
		secret = getenv(askpassPassphraseEnv)
	}

	_, err := io.WriteString(stdout, secret+"\n")
	return err
}

func resolveAskpassHelper() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve vpsm binary for ssh askpass: %w", err)
	}
	return path, nil
}
