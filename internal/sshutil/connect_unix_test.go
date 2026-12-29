//go:build !windows

package sshutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigureInteractiveCancelSendsSIGTERMOnContextCancel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")
	signalFile := filepath.Join(dir, "signal")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	script := fmt.Sprintf(
		"trap 'echo term > %q; exit 0' TERM; echo ready > %q; while true; do sleep 0.02; done",
		signalFile,
		readyFile,
	)
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	configureInteractiveCancel(cmd)

	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("child did not become ready: %v", err)
	}

	cancel()

	if err := cmd.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected child to handle SIGTERM and exit cleanly, got %v", err)
	}

	got, err := os.ReadFile(signalFile)
	if err != nil {
		t.Fatalf("read signal file: %v", err)
	}
	if strings.TrimSpace(string(got)) != "term" {
		t.Fatalf("expected child to receive SIGTERM, got %q", string(got))
	}
}
