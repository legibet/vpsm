//go:build !windows

package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"vpsm/internal/model"
)

func TestIsUserInterruptErrorReturnsTrueForContextCanceled(t *testing.T) {
	t.Parallel()

	if !isUserInterruptError(context.Canceled) {
		t.Fatal("expected context.Canceled to be treated as user interrupt")
	}
	if !isUserInterruptError(fmt.Errorf("wrapped: %w", context.Canceled)) {
		t.Fatal("expected wrapped context.Canceled to be treated as user interrupt")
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

func TestIsUserInterruptErrorReturnsTrueForSIGINTTermination(t *testing.T) {
	t.Parallel()

	err := exec.Command("sh", "-c", "kill -INT $$").Run()
	if err == nil {
		t.Fatal("expected SIGINT termination error")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
		t.Fatalf("expected signal exit with code -1, got %v", err)
	}
	if !isUserInterruptError(err) {
		t.Fatalf("expected SIGINT termination to be treated as user interrupt, got %v", err)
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

func TestIsUserInterruptErrorReturnsFalseForSIGKILLTermination(t *testing.T) {
	t.Parallel()

	err := exec.Command("sh", "-c", "kill -KILL $$").Run()
	if err == nil {
		t.Fatal("expected SIGKILL termination error")
	}
	if isUserInterruptError(err) {
		t.Fatalf("did not expect SIGKILL termination to be treated as user interrupt: %v", err)
	}
}

func TestConnectReturnsNilWhenInterruptedBySIGINT(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "ssh.pid")
	writeFakeSSH(t, dir, fmt.Sprintf("#!/bin/sh\necho $$ > %q\nwhile true; do sleep 0.05; done\n", pidFile))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tracker := &recordingMetadataTracker{}
	svc := NewService(staticHostGetter{host: model.Host{Alias: "demo", HostName: "127.0.0.1"}}, tracker)

	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	done := make(chan error, 1)
	go func() {
		done <- svc.Connect(ctx, "demo")
	}()

	childPID := waitForPIDFile(t, pidFile)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("send SIGINT to self: %v", err)
	}
	if err := syscall.Kill(childPID, syscall.SIGINT); err != nil {
		t.Fatalf("send SIGINT to fake ssh: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil on SIGINT interrupt, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Connect to finish after SIGINT")
	}

	if ctx.Err() != nil {
		t.Fatalf("expected signal context not to be canceled by SIGINT, got %v", ctx.Err())
	}
	if tracker.called {
		t.Fatal("did not expect MarkConnected to be called for interrupted session")
	}
}

func TestConnectMarksConnectedAfterSIGINTOccursDuringSession(t *testing.T) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ssh.ready")
	releaseFile := filepath.Join(dir, "ssh.release")
	writeFakeSSH(t, dir, fmt.Sprintf("#!/bin/sh\ntrap '' INT\necho $$ > %q\nwhile [ ! -f %q ]; do sleep 0.02; done\nexit 0\n", readyFile, releaseFile))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tracker := &recordingMetadataTracker{}
	svc := NewService(staticHostGetter{host: model.Host{Alias: "demo", HostName: "127.0.0.1"}}, tracker)

	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	done := make(chan error, 1)
	go func() {
		done <- svc.Connect(ctx, "demo")
	}()

	_ = waitForPIDFile(t, readyFile)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("send SIGINT to self: %v", err)
	}
	if err := os.WriteFile(releaseFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write release file: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after normal exit, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Connect to finish")
	}

	if !tracker.called {
		t.Fatal("expected MarkConnected to be called after normal exit")
	}
	if tracker.ctxErr != nil {
		t.Fatalf("expected MarkConnected context to remain uncanceled, got %v", tracker.ctxErr)
	}
}

func writeFakeSSH(t *testing.T, dir, script string) {
	t.Helper()

	sshPath := filepath.Join(dir, "ssh")
	if err := os.WriteFile(sshPath, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake ssh: %v", err)
	}
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pid file %s", path)
	return 0
}

type staticHostGetter struct {
	host model.Host
}

func (g staticHostGetter) Get(context.Context, string) (model.Host, error) {
	return g.host, nil
}

type recordingMetadataTracker struct {
	called bool
	ctxErr error
}

func (r *recordingMetadataTracker) MarkConnected(ctx context.Context, _ string) error {
	r.called = true
	r.ctxErr = ctx.Err()
	return ctx.Err()
}
