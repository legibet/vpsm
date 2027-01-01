package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"vpsm/internal/filexfer"
	"vpsm/internal/model"
	"vpsm/internal/secret"
	"vpsm/internal/sshutil"
	"vpsm/internal/ui"
)

type hostGetter interface {
	Get(ctx context.Context, alias string) (model.Host, error)
}

type metadataTracker interface {
	MarkConnected(ctx context.Context, alias string) error
}

type Service struct {
	hosts    hostGetter
	metadata metadataTracker
}

func NewService(hosts hostGetter, metadata metadataTracker) Service {
	return Service{
		hosts:    hosts,
		metadata: metadata,
	}
}

func (s Service) Connect(ctx context.Context, alias string) error {
	alias = strings.TrimSpace(alias)
	host, err := s.hosts.Get(ctx, alias)
	if err != nil {
		return err
	}

	creds, err := loadCredentials(alias)
	if err != nil {
		return err
	}
	if creds.Password != "" || creds.Passphrase != "" {
		if err := sshutil.EnsureHostKeyAcceptedContext(ctx, host, os.Stdin, os.Stdout, os.Stderr); err != nil {
			return err
		}
	}

	cmd, cleanup, err := sshutil.BuildCommandWithCredentials(ctx, host, creds)
	if err != nil {
		return err
	}
	defer cleanup()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	// The default SIGKILL would stop ssh before it restores the terminal.
	// Windows cannot send this signal, but the console delivers Ctrl+C to ssh.
	cmd.Cancel = func() error {
		return cmd.Process.Signal(os.Interrupt)
	}

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil || isUserInterruptError(err) {
			return nil
		}
		return fmt.Errorf("run ssh for %q: %w", alias, err)
	}

	return s.metadata.MarkConnected(ctx, alias)
}

func (s Service) RunFiles(ctx context.Context, alias string) error {
	alias = strings.TrimSpace(alias)
	host, err := s.hosts.Get(ctx, alias)
	if err != nil {
		return err
	}

	creds, err := loadCredentials(alias)
	if err != nil {
		return err
	}

	if err := sshutil.EnsureHostKeyAcceptedContext(ctx, host, os.Stdin, os.Stdout, os.Stderr); err != nil {
		return err
	}

	remoteFS, err := filexfer.OpenRemoteFSWithCredentials(ctx, host, creds)
	if err != nil {
		if creds.Password == "" && creds.Passphrase == "" {
			return fmt.Errorf("%w; files mode needs stored credentials or non-interactive key auth", err)
		}
		return err
	}
	defer func() {
		_ = remoteFS.Close()
	}()

	remoteDir, err := remoteFS.Getwd()
	if err != nil {
		return err
	}

	if err := s.metadata.MarkConnected(ctx, alias); err != nil {
		return err
	}

	return ui.RunFileBrowser(ui.FileBrowserOptions{
		Context:   ctx,
		Alias:     alias,
		RemoteDir: remoteDir,
		Remote:    remoteFS,
	})
}

func (s Service) BuildFilesCommand(alias string) (*exec.Cmd, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve vpsm binary: %w", err)
	}

	return exec.Command(bin, "files", alias), nil
}

func loadCredentials(alias string) (sshutil.AuthCredentials, error) {
	password, _, err := secret.GetPasswordIfExists(alias)
	if err != nil {
		return sshutil.AuthCredentials{}, err
	}
	passphrase, _, err := secret.GetPassphraseIfExists(alias)
	if err != nil {
		return sshutil.AuthCredentials{}, err
	}
	return sshutil.AuthCredentials{
		Password:   password,
		Passphrase: passphrase,
	}, nil
}

// isUserInterruptError reports whether ssh was ended by Ctrl+C, either directly
// or through a remote shell that returned 130.
func isUserInterruptError(err error) bool {
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return false
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	return exitErr.ExitCode() == 130 || (ok && status.Signaled() && status.Signal() == syscall.SIGINT)
}
