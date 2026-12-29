package sshutil

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"vpsm/internal/model"
)

var safeAliasPattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)

// AuthCredentials holds the optional password and key passphrase for SSH automation.
type AuthCredentials struct {
	Password   string
	Passphrase string
}

// BuildCommandWithCredentials builds an ssh command with full credential support.
func BuildCommandWithCredentials(ctx context.Context, host model.Host, creds AuthCredentials) (*exec.Cmd, error) {
	return buildSSHCommandContext(ctx, host, creds, nil, nil)
}

// BuildSubsystemCommandWithCredentials builds an ssh subsystem command with full
// credential support.
func BuildSubsystemCommandWithCredentials(ctx context.Context, host model.Host, creds AuthCredentials, subsystem string) (*exec.Cmd, error) {
	subsystem = strings.TrimSpace(subsystem)
	if subsystem == "" {
		return nil, fmt.Errorf("ssh subsystem is required")
	}

	return buildSSHCommandContext(ctx, host, creds, []string{"-s"}, []string{subsystem})
}

func buildSSHCommandContext(ctx context.Context, host model.Host, creds AuthCredentials, sshOptions, remoteArgs []string) (*exec.Cmd, error) {
	args, err := BuildArgs(host)
	if err != nil {
		return nil, err
	}

	needAskpass := strings.TrimSpace(creds.Password) != "" || strings.TrimSpace(creds.Passphrase) != ""
	cmdArgs := make([]string, 0, len(sshOptions)+len(args)+len(remoteArgs)+2)
	if needAskpass {
		cmdArgs = append(cmdArgs, "-o", "PreferredAuthentications=publickey,password,keyboard-interactive")
	}
	cmdArgs = append(cmdArgs, sshOptions...)
	cmdArgs = append(cmdArgs, args...)
	cmdArgs = append(cmdArgs, remoteArgs...)

	if !needAskpass {
		return exec.CommandContext(ctx, "ssh", cmdArgs...), nil
	}

	askpassPath, err := ensureAskpassHelper()
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, "ssh", cmdArgs...)
	cmd.Env = append(os.Environ(),
		"DISPLAY=vpsm:0",
		"SSH_ASKPASS="+askpassPath,
		"SSH_ASKPASS_REQUIRE=prefer",
		"VPSM_SSH_PASSWORD="+creds.Password,
		"VPSM_SSH_PASSPHRASE="+creds.Passphrase,
	)
	return cmd, nil
}

// BuildArgs builds the ssh CLI arguments for a host.
func BuildArgs(host model.Host) ([]string, error) {
	hostName := strings.TrimSpace(host.HostName)
	if hostName != "" {
		if err := validateTargetField("hostname", hostName); err != nil {
			return nil, fmt.Errorf("host %q has invalid %w", host.Alias, err)
		}
	}

	user := strings.TrimSpace(host.User)
	if user != "" {
		if err := validateTargetField("user", user); err != nil {
			return nil, fmt.Errorf("host %q has invalid %w", host.Alias, err)
		}
	}

	args := make([]string, 0, 7)
	if identityFile := strings.TrimSpace(host.IdentityFile); identityFile != "" {
		args = append(args, "-i", identityFile)
	}

	if CanUseAlias(host) {
		return append(args, "--", host.Alias), nil
	}

	if hostName == "" {
		return nil, fmt.Errorf("host %q has no usable hostname", host.Alias)
	}

	target := hostName
	if user != "" {
		target = user + "@" + target
	}

	if port := normalizePort(host.Port); port != 22 {
		args = append(args, "-p", strconv.Itoa(port))
	}

	args = append(args, "--", target)
	return args, nil
}

func validateTargetField(field, value string) error {
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("%s %q must not start with '-'", field, value)
	}
	if strings.ContainsFunc(value, unicode.IsSpace) {
		return fmt.Errorf("%s %q must not contain whitespace", field, value)
	}
	return nil
}

// CanUseAlias reports whether the host can be addressed by its SSH config alias.
func CanUseAlias(host model.Host) bool {
	if !host.IsConfigBacked() {
		return false
	}

	return safeAliasPattern.MatchString(host.Alias)
}

func normalizePort(port int) int {
	if port <= 0 {
		return 22
	}

	return port
}
