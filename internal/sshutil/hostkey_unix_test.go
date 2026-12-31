//go:build !windows

package sshutil_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vpsm/internal/model"
	"vpsm/internal/sshutil"
)

func TestEnsureHostKeyAcceptedSkipsPromptWhenSSHHandlesUnknownHostKey(t *testing.T) {
	installFakeSSH(t, "accept-new")
	installFakeCommand(t, "ssh-keygen", "#!/bin/sh\nexit 99\n")

	err := sshutil.EnsureHostKeyAcceptedContext(context.Background(), model.Host{
		Alias:    "demo",
		HostName: "203.0.113.10",
		User:     "root",
	}, strings.NewReader(""), nil, nil)
	if err != nil {
		t.Fatalf("ensure host key: %v", err)
	}
}

func TestEnsureHostKeyAcceptedRejectsUnknownHostKeyWithoutInteractiveTerminal(t *testing.T) {
	installFakeSSH(t, "ask")

	err := sshutil.EnsureHostKeyAcceptedContext(context.Background(), model.Host{
		Alias:    "demo",
		HostName: "203.0.113.10",
		User:     "root",
	}, strings.NewReader(""), nil, nil)
	if err == nil {
		t.Fatal("expected unknown host-key error")
	}
	if !strings.Contains(err.Error(), "confirm it once in an interactive terminal first") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureHostKeyAcceptedKnownHostsLookup(t *testing.T) {
	host := model.Host{
		Alias:    "demo",
		HostName: "203.0.113.10",
		User:     "root",
	}

	t.Run("known host returns nil", func(t *testing.T) {
		knownHosts := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(knownHosts, []byte("203.0.113.10 ssh-ed25519 AAAA\n"), 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		installFakeSSHWithKnownHosts(t, "yes", knownHosts)
		installFakeCommand(t, "ssh-keygen", "#!/bin/sh\necho '203.0.113.10 ssh-ed25519 AAAA'\nexit 0\n")

		if err := sshutil.EnsureHostKeyAcceptedContext(t.Context(), host, strings.NewReader(""), nil, nil); err != nil {
			t.Fatalf("expected known host to succeed, got %v", err)
		}
	})

	t.Run("exit code 1 treated as not found", func(t *testing.T) {
		knownHosts := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		installFakeSSHWithKnownHosts(t, "yes", knownHosts)
		installFakeCommand(t, "ssh-keygen", "#!/bin/sh\nexit 1\n")

		err := sshutil.EnsureHostKeyAcceptedContext(t.Context(), host, strings.NewReader(""), nil, nil)
		if err == nil {
			t.Fatal("expected untrusted host-key error")
		}
		if !strings.Contains(err.Error(), "StrictHostKeyChecking=yes") {
			t.Fatalf("expected StrictHostKeyChecking=yes error, got %v", err)
		}
	})

	t.Run("other exit code returns search error", func(t *testing.T) {
		knownHosts := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
			t.Fatalf("write known_hosts: %v", err)
		}
		installFakeSSHWithKnownHosts(t, "yes", knownHosts)
		installFakeCommand(t, "ssh-keygen", "#!/bin/sh\nexit 2\n")

		err := sshutil.EnsureHostKeyAcceptedContext(t.Context(), host, strings.NewReader(""), nil, nil)
		if err == nil {
			t.Fatal("expected known_hosts search error")
		}
		if !strings.Contains(err.Error(), "search known_hosts file") {
			t.Fatalf("expected search known_hosts file error, got %v", err)
		}
	})
}

func installFakeSSH(t *testing.T, strictHostKeyChecking string) {
	t.Helper()
	installFakeSSHWithKnownHosts(t, strictHostKeyChecking, "none")
}

func installFakeSSHWithKnownHosts(t *testing.T, strictHostKeyChecking, knownHostsPath string) {
	t.Helper()

	installFakeCommand(t, "ssh", `#!/bin/sh
if [ "$1" = "-G" ]; then
cat <<EOF
hostname 203.0.113.10
port 2222
stricthostkeychecking `+strictHostKeyChecking+`
userknownhostsfile `+knownHostsPath+`
globalknownhostsfile none
EOF
exit 0
fi
echo "unexpected ssh invocation: $*" >&2
exit 42
`)
}

func installFakeCommand(t *testing.T, name, script string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
