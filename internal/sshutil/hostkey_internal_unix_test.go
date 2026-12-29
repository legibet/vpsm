//go:build !windows

package sshutil

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vpsm/internal/model"
)

func TestResolveSSHConfigPassesOptionTerminatorBeforeDestination(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "ssh-args.txt")
	installRecordingFakeSSH(t, argsFile, `cat <<EOF
hostname 203.0.113.10
port 2222
stricthostkeychecking accept-new
userknownhostsfile none
globalknownhostsfile none
EOF
`)

	_, err := resolveSSHConfig(t.Context(), model.Host{
		Alias:    "-oProxyCommand=id",
		HostName: "203.0.113.10",
		User:     "ubuntu",
		Port:     2222,
		Source:   "/home/user/.ssh/config",
	})
	if err != nil {
		t.Fatalf("resolve ssh config: %v", err)
	}

	got := readRecordedArgs(t, argsFile)
	want := []string{"-G", "-p", "2222", "--", "ubuntu@203.0.113.10"}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected ssh -G args: got %#v want %#v", got, want)
	}
}

func TestConfirmUnknownHostKeyContextPassesOptionTerminatorBeforeDestination(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "ssh-args.txt")
	installRecordingFakeSSH(t, argsFile, "")

	err := confirmUnknownHostKeyContext(t.Context(), model.Host{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
		Source:   "/home/user/.ssh/vpsm.conf",
		Managed:  true,
	}, strings.NewReader(""), nil, nil)
	if err != nil {
		t.Fatalf("confirm unknown host key: %v", err)
	}

	got := readRecordedArgs(t, argsFile)
	want := []string{
		"-o", "PubkeyAuthentication=no",
		"-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no",
		"-o", "NumberOfPasswordPrompts=0",
		"--", "prod-1",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected confirm ssh args: got %#v want %#v", got, want)
	}
}

func installRecordingFakeSSH(t *testing.T, argsFile, body string) {
	t.Helper()

	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\n" + body + "exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func readRecordedArgs(t *testing.T, argsFile string) []string {
	t.Helper()

	content, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read recorded args: %v", err)
	}
	trimmed := strings.TrimRight(string(content), "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}
