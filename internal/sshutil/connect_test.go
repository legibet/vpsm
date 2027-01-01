package sshutil

import (
	"encoding/hex"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vpsm/internal/model"
)

func TestBuildArgsUsesAliasWhenSafe(t *testing.T) {
	t.Parallel()

	args, err := BuildArgs(model.Host{
		Alias:    "hk-prod-01",
		HostName: "1.2.3.4",
		User:     "root",
		Port:     2222,
		Source:   "/home/user/.ssh/vpsm.conf",
		Managed:  true,
	})
	if err != nil {
		t.Fatalf("build args: %v", err)
	}

	if !reflect.DeepEqual(args, []string{"hk-prod-01"}) {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func TestBuildArgsFallsBackForUnicodeAlias(t *testing.T) {
	t.Parallel()

	args, err := BuildArgs(model.Host{
		Alias:    "课题组",
		HostName: "124.16.71.246",
		User:     "cosmos",
		Port:     22,
		Source:   "/home/user/.ssh/vpsm.conf",
		Managed:  true,
	})
	if err != nil {
		t.Fatalf("build args: %v", err)
	}

	if !reflect.DeepEqual(args, []string{"cosmos@124.16.71.246"}) {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func TestBuildArgsFallsBackForLeadingHyphenAlias(t *testing.T) {
	t.Parallel()

	args, err := BuildArgs(model.Host{
		Alias:    "-legacy",
		HostName: "10.0.0.4",
		User:     "root",
		Port:     22,
		Source:   "/home/user/.ssh/config",
	})
	if err != nil {
		t.Fatalf("build args: %v", err)
	}

	if !reflect.DeepEqual(args, []string{"root@10.0.0.4"}) {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func TestBuildArgsUsesDirectTargetForManualHost(t *testing.T) {
	t.Parallel()

	args, err := BuildArgs(model.Host{
		Alias:    "my-box",
		HostName: "10.0.0.2",
		User:     "ubuntu",
		Port:     2201,
	})
	if err != nil {
		t.Fatalf("build args: %v", err)
	}

	if !reflect.DeepEqual(args, []string{"-p", "2201", "ubuntu@10.0.0.2"}) {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func TestBuildArgsIncludesIdentityFile(t *testing.T) {
	t.Parallel()

	args, err := BuildArgs(model.Host{
		Alias:        "infra-1",
		HostName:     "10.0.0.3",
		User:         "root",
		Port:         2222,
		IdentityFile: "~/.ssh/id_ed25519",
	})
	if err != nil {
		t.Fatalf("build args: %v", err)
	}

	expected := []string{"-i", "~/.ssh/id_ed25519", "-p", "2222", "root@10.0.0.3"}
	if !reflect.DeepEqual(args, expected) {
		t.Fatalf("unexpected args: %#v", args)
	}
}

func assertAskpassEnv(t *testing.T, env []string, forbiddenSecrets ...string) {
	t.Helper()

	var (
		hasAskpass     bool
		hasAskpassMode bool
		brokerAddr     string
		brokerToken    string
	)
	for _, entry := range env {
		key, val, _ := strings.Cut(entry, "=")
		switch key {
		case "SSH_ASKPASS":
			hasAskpass = val != ""
		case askpassModeEnv:
			hasAskpassMode = val == "1"
		case askpassAddrEnv:
			brokerAddr = val
		case askpassTokenEnv:
			brokerToken = val
		case "VPSM_SSH_PASSWORD", "VPSM_SSH_PASSPHRASE":
			t.Fatalf("cmd.Env must not contain plaintext secret env var %q", key)
		}

		for _, secret := range forbiddenSecrets {
			if secret != "" && strings.Contains(entry, secret) {
				t.Fatalf("cmd.Env leaked plaintext secret in %q", key)
			}
		}
	}

	if !hasAskpass || !hasAskpassMode {
		t.Fatalf("expected SSH_ASKPASS and %s=1 in cmd.Env", askpassModeEnv)
	}
	host, port, err := net.SplitHostPort(brokerAddr)
	if err != nil || host != "127.0.0.1" || port == "" {
		t.Fatalf("expected loopback broker address in %s, got %q (err=%v)", askpassAddrEnv, brokerAddr, err)
	}
	decodedToken, err := hex.DecodeString(brokerToken)
	if err != nil || len(decodedToken) != askpassTokenBytes {
		t.Fatalf("expected %d-byte hex token in %s, got len=%d (err=%v)", askpassTokenBytes, askpassTokenEnv, len(decodedToken), err)
	}
}

func TestBuildCommandWithCredentialsUsesAskpassForPassword(t *testing.T) {
	t.Parallel()

	cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{Password: "s3cr3t"})
	if err != nil {
		t.Fatalf("build command: %v", err)
	}
	defer cleanup()

	if filepath.Base(cmd.Path) != "ssh" {
		t.Fatalf("expected ssh command, got %q", cmd.Path)
	}
	if len(cmd.Args) < 2 || cmd.Args[1] != "-o" {
		t.Fatalf("expected preferred authentications option, got %#v", cmd.Args)
	}

	assertAskpassEnv(t, cmd.Env, "s3cr3t")
}

func TestBuildCommandWithCredentialsUsesAskpassForPassphraseOnly(t *testing.T) {
	t.Parallel()

	cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{Passphrase: "my-passphrase"})
	if err != nil {
		t.Fatalf("build command: %v", err)
	}
	defer cleanup()

	assertAskpassEnv(t, cmd.Env, "my-passphrase")
}

func TestBuildCommandWithCredentialsBothPasswordAndPassphrase(t *testing.T) {
	t.Parallel()

	cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{Password: "pw-secret-val", Passphrase: "pp-secret-val"})
	if err != nil {
		t.Fatalf("build command: %v", err)
	}
	defer cleanup()

	assertAskpassEnv(t, cmd.Env, "pw-secret-val", "pp-secret-val")
}

func TestBuildSSHCommandContextIncludesExtraArgs(t *testing.T) {
	t.Parallel()

	cmd, cleanup, err := buildSSHCommandContext(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{Password: "s3cr3t"}, []string{"echo hello"})
	if err != nil {
		t.Fatalf("build remote command: %v", err)
	}
	defer cleanup()

	if got := cmd.Args[len(cmd.Args)-1]; got != "echo hello" {
		t.Fatalf("expected remote command at the end, got %q", got)
	}
	assertAskpassEnv(t, cmd.Env, "s3cr3t")
}

func TestBuildSubsystemCommandWithCredentialsIncludesSubsystemRequest(t *testing.T) {
	t.Parallel()

	cmd, cleanup, err := BuildSubsystemCommandWithCredentials(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{Password: "s3cr3t"}, "sftp")
	if err != nil {
		t.Fatalf("build subsystem command: %v", err)
	}
	defer cleanup()

	if got := cmd.Args[len(cmd.Args)-2:]; !reflect.DeepEqual(got, []string{"-s", "sftp"}) {
		t.Fatalf("expected subsystem args at the end, got %#v", got)
	}
	assertAskpassEnv(t, cmd.Env, "s3cr3t")
}
