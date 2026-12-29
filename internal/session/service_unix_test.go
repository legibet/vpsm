//go:build !windows

package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"vpsm/internal/model"
)

type stubHosts struct{}

func (stubHosts) Get(context.Context, string) (model.Host, error) {
	return model.Host{Alias: "demo", HostName: "127.0.0.1"}, nil
}

func TestConnectLetsSSHCleanUpWhenInterrupted(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	cleaned := filepath.Join(dir, "cleaned")
	script := "#!/bin/sh\ntrap 'touch \"" + cleaned + "\"; exit 255' INT\ntouch \"" + ready + "\"\nwhile :; do sleep 0.02; done\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- NewService(stubHosts{}, nil).Connect(ctx, "demo")
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake ssh did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected interrupted session to end cleanly, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ssh did not stop after interrupt")
	}
	if _, err := os.Stat(cleaned); err != nil {
		t.Fatalf("expected ssh to run its interrupt cleanup: %v", err)
	}
}

func TestIsUserInterruptErrorReturnsTrueForSIGINT(t *testing.T) {
	t.Parallel()

	err := exec.Command("sh", "-c", "kill -INT $$").Run()
	if !isUserInterruptError(err) {
		t.Fatalf("expected SIGINT exit to be treated as user interrupt, got %v", err)
	}
}

func TestIsUserInterruptErrorReturnsTrueForExit130(t *testing.T) {
	t.Parallel()

	err := exec.Command("sh", "-c", "exit 130").Run()
	if err == nil {
		t.Fatal("expected exit 130 error")
	}
	if !isUserInterruptError(err) {
		t.Fatalf("expected exit 130 to be treated as user interrupt, got %v", err)
	}
}

func TestIsUserInterruptErrorReturnsFalseForOtherExitCodes(t *testing.T) {
	t.Parallel()

	err := exec.Command("sh", "-c", "exit 255").Run()
	if err == nil {
		t.Fatal("expected exit 255 error")
	}
	if isUserInterruptError(err) {
		t.Fatalf("did not expect exit 255 to be treated as user interrupt: %v", err)
	}
}
