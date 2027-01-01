package sshutil

import (
	"bytes"
	"net"
	"strings"
	"testing"

	"vpsm/internal/model"
)

func setAskpassEnvFromCmd(t *testing.T, env []string) (addr, token string) {
	t.Helper()

	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case askpassModeEnv:
			t.Setenv(askpassModeEnv, val)
		case askpassAddrEnv:
			addr = val
			t.Setenv(askpassAddrEnv, val)
		case askpassTokenEnv:
			token = val
			t.Setenv(askpassTokenEnv, val)
		}
	}
	if addr == "" || token == "" {
		t.Fatalf("missing askpass broker env vars: addr=%q tokenLen=%d", addr, len(token))
	}
	return addr, token
}

func TestRunAskpassValidPasswordPrompts(t *testing.T) {
	secret := `p@ss !^&|%PATH%$HOME"'`

	tests := []struct {
		name   string
		host   model.Host
		prompt string
	}{
		{
			name:   "user and hostname",
			host:   model.Host{Alias: "demo", HostName: "10.0.0.5", User: "root"},
			prompt: "root@10.0.0.5's password: ",
		},
		{
			name:   "user and alias",
			host:   model.Host{Alias: "demo", HostName: "10.0.0.5", User: "root"},
			prompt: "root@demo's password: ",
		},
		{
			name:   "keyboard interactive prompt",
			host:   model.Host{Alias: "demo", HostName: "prod.example.com", User: "alice"},
			prompt: "(alice@PROD.EXAMPLE.COM) Password: ",
		},
		{
			name:   "pam password for prompt",
			host:   model.Host{Alias: "demo", HostName: "10.0.0.5", User: "root"},
			prompt: "Password for root@10.0.0.5: ",
		},
		{
			name:   "ipv6 bracketed host",
			host:   model.Host{Alias: "v6", HostName: "2001:db8::1", User: "root"},
			prompt: "root@[2001:db8::1]'s password: ",
		},
		{
			name:   "default os user when host user unset",
			host:   model.Host{Alias: "demo", HostName: "10.0.0.5"},
			prompt: "currentuser@10.0.0.5's password: ",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), tc.host, AuthCredentials{Password: secret})
			if err != nil {
				t.Fatalf("build command: %v", err)
			}
			defer cleanup()

			setAskpassEnvFromCmd(t, cmd.Env)

			var stdout bytes.Buffer
			if err := RunAskpass([]string{tc.prompt}, &stdout); err != nil {
				t.Fatalf("RunAskpass(%q) unexpected error: %v", tc.prompt, err)
			}
			if got := stdout.String(); got != secret+"\n" {
				t.Fatalf("expected %q, got %q", secret+"\n", got)
			}
		})
	}
}

func TestRunAskpassValidPassphrasePrompts(t *testing.T) {
	tests := []string{
		"Enter passphrase for key '/home/user/.ssh/id_ed25519': ",
		"Passphrase for key: ",
	}

	for _, prompt := range tests {
		t.Run(prompt, func(t *testing.T) {
			cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
				Alias:    "demo",
				HostName: "10.0.0.5",
				User:     "root",
			}, AuthCredentials{Passphrase: "key phrase"})
			if err != nil {
				t.Fatalf("build command: %v", err)
			}
			defer cleanup()

			setAskpassEnvFromCmd(t, cmd.Env)

			var stdout bytes.Buffer
			if err := RunAskpass([]string{prompt}, &stdout); err != nil {
				t.Fatalf("RunAskpass(%q) unexpected error: %v", prompt, err)
			}
			if got := stdout.String(); got != "key phrase\n" {
				t.Fatalf("expected %q, got %q", "key phrase\n", got)
			}
		})
	}
}

func TestRunAskpassRejectsUnexpectedPrompts(t *testing.T) {
	host := model.Host{
		Alias:    "prod",
		HostName: "10.0.0.5",
		User:     "alice",
	}

	rejectedPrompts := []struct {
		name   string
		prompt string
	}{
		{
			name:   "jump host different alias",
			prompt: "alice@bastion's password: ",
		},
		{
			name:   "jump host different ip",
			prompt: "alice@10.0.0.1's password: ",
		},
		{
			name:   "prefix collision ip",
			prompt: "alice@10.0.0.50's password: ",
		},
		{
			name:   "suffix domain collision",
			prompt: "alice@10.0.0.5.evil.com's password: ",
		},
		{
			name:   "wrong user on target host",
			prompt: "bob@10.0.0.5's password: ",
		},
		{
			name:   "generic password prompt",
			prompt: "Password: ",
		},
		{
			name:   "host key authenticity confirmation",
			prompt: "The authenticity of host '10.0.0.5 (10.0.0.5)' can't be established.\nED25519 key fingerprint is SHA256:abc.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ",
		},
		{
			name:   "yes no confirmation",
			prompt: "Are you sure you want to continue connecting (yes/no)? ",
		},
		{
			name:   "empty prompt",
			prompt: "",
		},
	}

	cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), host, AuthCredentials{
		Password:   "target-secret",
		Passphrase: "key-secret",
	})
	if err != nil {
		t.Fatalf("build command: %v", err)
	}
	defer cleanup()

	setAskpassEnvFromCmd(t, cmd.Env)

	for _, tc := range rejectedPrompts {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			err := RunAskpass([]string{tc.prompt}, &stdout)
			if err == nil {
				t.Fatalf("expected error for rejected prompt %q", tc.prompt)
			}
			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout on rejection, got %q", stdout.String())
			}
		})
	}
}

func TestRunAskpassRejectsEmptyCredentials(t *testing.T) {
	t.Run("passphrase only rejects password prompt", func(t *testing.T) {
		cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
			Alias:    "demo",
			HostName: "10.0.0.5",
			User:     "root",
		}, AuthCredentials{Passphrase: "key-only"})
		if err != nil {
			t.Fatalf("build command: %v", err)
		}
		defer cleanup()

		setAskpassEnvFromCmd(t, cmd.Env)

		var stdout bytes.Buffer
		if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err == nil {
			t.Fatal("expected error when password is not stored")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout, got %q", stdout.String())
		}
	})

	t.Run("password only rejects passphrase prompt", func(t *testing.T) {
		cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), model.Host{
			Alias:    "demo",
			HostName: "10.0.0.5",
			User:     "root",
		}, AuthCredentials{Password: "pw-only"})
		if err != nil {
			t.Fatalf("build command: %v", err)
		}
		defer cleanup()

		setAskpassEnvFromCmd(t, cmd.Env)

		var stdout bytes.Buffer
		if err := RunAskpass([]string{"Enter passphrase for key '/home/user/.ssh/id_ed25519': "}, &stdout); err == nil {
			t.Fatal("expected error when passphrase is not stored")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout, got %q", stdout.String())
		}
	})
}

func TestRunAskpassRejectsInvalidTokenAndReplay(t *testing.T) {
	host := model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}

	cmd, cleanup, err := BuildCommandWithCredentials(t.Context(), host, AuthCredentials{
		Password:   "pw-once",
		Passphrase: "pp-once",
	})
	if err != nil {
		t.Fatalf("build command: %v", err)
	}
	defer cleanup()

	addr, validToken := setAskpassEnvFromCmd(t, cmd.Env)

	// Invalid token must be rejected without consuming credentials.
	t.Setenv(askpassTokenEnv, strings.Repeat("0", len(validToken)))
	var stdout bytes.Buffer
	if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err == nil {
		t.Fatal("expected error for invalid token")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout for invalid token, got %q", stdout.String())
	}

	// Restore valid token: passphrase works once, then replay fails.
	t.Setenv(askpassTokenEnv, validToken)
	stdout.Reset()
	if err := RunAskpass([]string{"Enter passphrase for key '/home/user/.ssh/id_ed25519': "}, &stdout); err != nil {
		t.Fatalf("first passphrase request failed: %v", err)
	}
	if stdout.String() != "pp-once\n" {
		t.Fatalf("expected passphrase, got %q", stdout.String())
	}

	stdout.Reset()
	if err := RunAskpass([]string{"Enter passphrase for key '/home/user/.ssh/id_ed25519': "}, &stdout); err == nil {
		t.Fatal("expected replay error for second passphrase request")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout on passphrase replay, got %q", stdout.String())
	}

	// Password is still available once, then broker closes and rejects replay.
	stdout.Reset()
	if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err != nil {
		t.Fatalf("first password request failed: %v", err)
	}
	if stdout.String() != "pw-once\n" {
		t.Fatalf("expected password, got %q", stdout.String())
	}

	stdout.Reset()
	if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err == nil {
		t.Fatal("expected replay error for second password request")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout on password replay, got %q", stdout.String())
	}

	// Broker listener should be closed once all credentials are consumed.
	if conn, dialErr := net.DialTimeout("tcp", addr, askpassIOTimeout); dialErr == nil {
		_ = conn.Close()
		t.Fatal("expected broker listener to close after all credentials were consumed")
	}
}

func TestAskpassBrokerCleanupZeroesSecretsAndClosesListener(t *testing.T) {
	broker, addr, token, err := startAskpassBroker(model.Host{
		Alias:    "demo",
		HostName: "10.0.0.5",
		User:     "root",
	}, AuthCredentials{
		Password:   "secret-pw",
		Passphrase: "secret-pp",
	})
	if err != nil {
		t.Fatalf("start broker: %v", err)
	}

	passwordBacking := broker.password
	passphraseBacking := broker.passphrase
	tokenBacking := broker.token

	broker.Close()

	for i, b := range passwordBacking {
		if b != 0 {
			t.Fatalf("password byte %d was not zeroed", i)
		}
	}
	for i, b := range passphraseBacking {
		if b != 0 {
			t.Fatalf("passphrase byte %d was not zeroed", i)
		}
	}
	for i, b := range tokenBacking {
		if b != 0 {
			t.Fatalf("token byte %d was not zeroed", i)
		}
	}

	t.Setenv(askpassAddrEnv, addr)
	t.Setenv(askpassTokenEnv, token)

	var stdout bytes.Buffer
	if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err == nil {
		t.Fatal("expected error after broker cleanup")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout after broker cleanup, got %q", stdout.String())
	}
}

func TestRunAskpassMissingEnvConfig(t *testing.T) {
	t.Setenv(askpassAddrEnv, "")
	t.Setenv(askpassTokenEnv, "")

	var stdout bytes.Buffer
	if err := RunAskpass([]string{"root@10.0.0.5's password: "}, &stdout); err == nil {
		t.Fatal("expected error when broker env vars are missing")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout when broker env vars are missing, got %q", stdout.String())
	}
}
