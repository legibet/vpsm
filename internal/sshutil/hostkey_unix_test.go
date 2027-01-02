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

func TestEnsureHostKeyAcceptedPreservesSpacesInKnownHostsPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Jane Doe", ".ssh")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir known_hosts dir: %v", err)
	}

	knownHosts := filepath.Join(dir, "my known_hosts")
	if err := os.WriteFile(knownHosts, []byte("203.0.113.10 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	missingKnownHosts := filepath.Join(dir, "missing known_hosts2")

	installFakeCommand(t, "ssh", `#!/bin/sh
if [ "$1" = "-G" ]; then
cat <<EOF
hostname 203.0.113.10
port 22
stricthostkeychecking yes
userknownhostsfile `+missingKnownHosts+` `+knownHosts+`
globalknownhostsfile none
EOF
exit 0
fi
echo "unexpected ssh invocation: $*" >&2
exit 42
`)

	installFakeCommand(t, "ssh-keygen", `#!/bin/sh
if [ "$1" = "-F" ] && [ "$2" = "203.0.113.10" ] && [ "$3" = "-f" ] && [ "$4" = "`+knownHosts+`" ]; then
  printf '# Host 203.0.113.10 found: line 1\n'
  exit 0
fi
echo "unexpected ssh-keygen invocation: $*" >&2
exit 1
`)

	err := sshutil.EnsureHostKeyAcceptedContext(t.Context(), model.Host{
		Alias:    "demo",
		HostName: "203.0.113.10",
		User:     "root",
	}, strings.NewReader(""), nil, nil)
	if err != nil {
		t.Fatalf("ensure host key with spaced known_hosts path: %v", err)
	}
}

func installFakeSSH(t *testing.T, strictHostKeyChecking string) {
	t.Helper()

	installFakeCommand(t, "ssh", `#!/bin/sh
if [ "$1" = "-G" ]; then
cat <<EOF
hostname 203.0.113.10
port 2222
stricthostkeychecking `+strictHostKeyChecking+`
userknownhostsfile none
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
