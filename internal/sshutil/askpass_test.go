package sshutil

import (
	"bytes"
	"testing"
)

func TestRunAskpassDispatchesOnPrompt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		password   string
		passphrase string
		want       string
	}{
		{
			name:       "password prompt",
			args:       []string{"user@host's password:"},
			password:   "my-password",
			passphrase: "my-passphrase",
			want:       "my-password\n",
		},
		{
			name:       "empty prompt defaults to password",
			args:       nil,
			password:   "my-password",
			passphrase: "my-passphrase",
			want:       "my-password\n",
		},
		{
			name:       "passphrase prompt",
			args:       []string{"Enter passphrase for key '/home/user/.ssh/id_ed25519':"},
			password:   "my-password",
			passphrase: "my-passphrase",
			want:       "my-passphrase\n",
		},
		{
			name:       "passphrase capitalized",
			args:       []string{"Passphrase for key:"},
			password:   "my-password",
			passphrase: "my-passphrase",
			want:       "my-passphrase\n",
		},
		{
			name:       "passphrase mixed case across multiple args",
			args:       []string{"Enter", "PaSsPhRaSe", "for", "key:"},
			password:   "my-password",
			passphrase: "my-passphrase",
			want:       "my-passphrase\n",
		},
		{
			name:       "password with special characters verbatim",
			args:       []string{"user@host's password:"},
			password:   ` p@ss!^&|%PATH%$HOME"'` + "`" + `\ `,
			passphrase: "phrase",
			want:       ` p@ss!^&|%PATH%$HOME"'` + "`" + `\ ` + "\n",
		},
		{
			name:       "passphrase with special characters verbatim",
			args:       []string{"Enter passphrase for key:"},
			password:   "pw",
			passphrase: ` open!^&|%COMSPEC%$USER"'` + "`" + `\ `,
			want:       ` open!^&|%COMSPEC%$USER"'` + "`" + `\ ` + "\n",
		},
		{
			name:       "hostile cmd.exe metacharacters in keyboard-interactive prompt",
			args:       []string{`Password: " & calc.exe | whoami %COMSPEC%`},
			password:   "safe-pw",
			passphrase: "safe-pp",
			want:       "safe-pw\n",
		},
		{
			name:       "hostile POSIX shell metacharacters in keyboard-interactive prompt",
			args:       []string{`$(touch /tmp/pwned) ` + "`id`" + `; rm -rf / #`},
			password:   "safe-pw",
			passphrase: "safe-pp",
			want:       "safe-pw\n",
		},
		{
			name:       "hostile prompt containing passphrase keyword",
			args:       []string{`Enter passphrase & calc.exe | $(id) %TEMP%:`},
			password:   "safe-pw",
			passphrase: "safe-pp",
			want:       "safe-pp\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{
				askpassPasswordEnv:   tt.password,
				askpassPassphraseEnv: tt.passphrase,
			}

			var out bytes.Buffer
			if err := runAskpass(tt.args, func(k string) string { return env[k] }, &out); err != nil {
				t.Fatalf("run askpass: %v", err)
			}
			if got := out.String(); got != tt.want {
				t.Fatalf("expected %q, got %q", tt.want, got)
			}
		})
	}
}

func TestIsAskpassModeAndRunAskpassUseProcessEnv(t *testing.T) {
	t.Setenv(askpassModeEnv, "")
	if IsAskpassMode() {
		t.Fatal("expected IsAskpassMode to be false when unset")
	}

	t.Setenv(askpassModeEnv, "0")
	if IsAskpassMode() {
		t.Fatal("expected IsAskpassMode to be false for value 0")
	}

	t.Setenv(askpassModeEnv, "1")
	if !IsAskpassMode() {
		t.Fatal("expected IsAskpassMode to be true for value 1")
	}

	t.Setenv(askpassPasswordEnv, `pw!^&|%1"`)
	t.Setenv(askpassPassphraseEnv, `pp!^&|%2"`)

	var out bytes.Buffer
	if err := RunAskpass([]string{"user@host's password:"}, &out); err != nil {
		t.Fatalf("run askpass for password: %v", err)
	}
	if got, want := out.String(), `pw!^&|%1"`+"\n"; got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}

	out.Reset()
	if err := RunAskpass([]string{"Enter PASSPHRASE for key:"}, &out); err != nil {
		t.Fatalf("run askpass for passphrase: %v", err)
	}
	if got, want := out.String(), `pp!^&|%2"`+"\n"; got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}
