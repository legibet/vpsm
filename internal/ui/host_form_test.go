package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"vpsm/internal/model"
)

func TestAddFormValidationAndValues(t *testing.T) {
	t.Parallel()

	t.Run("missing alias", func(t *testing.T) {
		t.Parallel()
		form := newAddForm()
		form.inputs[fieldHostName].SetValue("203.0.113.10")
		if _, err := form.createValues(); err == nil || err.Error() != "alias is required" {
			t.Fatalf("expected 'alias is required', got %v", err)
		}
	})

	t.Run("missing host", func(t *testing.T) {
		t.Parallel()
		form := newAddForm()
		form.inputs[fieldAlias].SetValue("web-01")
		if _, err := form.createValues(); err == nil || err.Error() != "host is required" {
			t.Fatalf("expected 'host is required', got %v", err)
		}
	})

	t.Run("invalid port", func(t *testing.T) {
		t.Parallel()
		for _, port := range []string{"0", "-22", "65536", "abc"} {
			form := newAddForm()
			form.inputs[fieldAlias].SetValue("web-01")
			form.inputs[fieldHostName].SetValue("203.0.113.10")
			form.inputs[fieldPort].SetValue(port)
			if _, err := form.createValues(); err == nil || err.Error() != "port must be between 1 and 65535" {
				t.Fatalf("port %q: expected 'port must be between 1 and 65535', got %v", port, err)
			}
		}
	})

	t.Run("blank port defaults to 22 and preserves raw credentials", func(t *testing.T) {
		t.Parallel()
		form := newAddForm()
		form.inputs[fieldAlias].SetValue("  web-01  ")
		form.inputs[fieldDisplayName].SetValue("  Web Primary  ")
		form.inputs[fieldHostName].SetValue("  203.0.113.10  ")
		form.inputs[fieldUser].SetValue("  deploy  ")
		form.inputs[fieldPort].SetValue("")
		form.inputs[fieldIdentityFile].SetValue("  ~/.ssh/id_ed25519  ")
		form.inputs[fieldPassword].SetValue("  pw with spaces  ")
		form.inputs[fieldPassphrase].SetValue("  pp with spaces  ")

		got, err := form.createValues()
		if err != nil {
			t.Fatalf("createValues: %v", err)
		}
		if got.Alias != "web-01" || got.DisplayName != "Web Primary" || got.HostName != "203.0.113.10" || got.User != "deploy" {
			t.Fatalf("unexpected trimmed basic fields: %+v", got)
		}
		if got.Port != 22 {
			t.Fatalf("expected default port 22, got %d", got.Port)
		}
		if got.IdentityFile != "~/.ssh/id_ed25519" {
			t.Fatalf("expected trimmed identity file, got %q", got.IdentityFile)
		}
		if got.Password != "  pw with spaces  " {
			t.Fatalf("expected untrimmed password, got %q", got.Password)
		}
		if got.Passphrase != "  pp with spaces  " {
			t.Fatalf("expected untrimmed passphrase, got %q", got.Passphrase)
		}
	})
}

func TestEditFormPort(t *testing.T) {
	t.Parallel()

	// Port is 0 when neither the overlay nor the system host sets it.
	for port, want := range map[int]int{0: 22, 21: 21, 2222: 2222} {
		form := newEditForm(model.Host{Alias: "demo", HostName: "10.0.0.1", Port: port})
		got, err := form.updateValues()
		if err != nil {
			t.Fatalf("port %d: updateValues: %v", port, err)
		}
		if got.Port != want {
			t.Fatalf("port %d: got %d, want %d", port, got.Port, want)
		}
	}
}

func TestEditFormCtrlXTogglePasswordAndPassphrase(t *testing.T) {
	t.Parallel()

	ctrlX := tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}

	t.Run("password toggle when stored", func(t *testing.T) {
		t.Parallel()
		form := newEditForm(model.Host{
			Alias:          "demo",
			HostName:       "10.0.0.1",
			Managed:        true,
			PasswordStored: true,
		})
		_ = form.setFocus(fieldPassword)
		form.inputs[fieldPassword].SetValue("typed-pw")

		_, action := form.update(ctrlX)
		if action != hostFormNone {
			t.Fatalf("expected hostFormNone, got %v", action)
		}
		if !form.clearPassword {
			t.Fatal("expected clearPassword to be true after ctrl+x")
		}
		if form.inputs[fieldPassword].Value() != "" {
			t.Fatalf("expected password input to be cleared, got %q", form.inputs[fieldPassword].Value())
		}

		// Second ctrl+x toggles it back off.
		_, _ = form.update(ctrlX)
		if form.clearPassword {
			t.Fatal("expected clearPassword to be false after second ctrl+x")
		}

		// Typing resets clearPassword to false.
		_, _ = form.update(ctrlX)
		if !form.clearPassword {
			t.Fatal("expected clearPassword to be true before typing")
		}
		_, _ = form.update(tea.PasteMsg{Content: "new-pw"})
		if form.clearPassword {
			t.Fatal("expected clearPassword to reset when typing new password")
		}
	})

	t.Run("passphrase toggle when focused on passphrase", func(t *testing.T) {
		t.Parallel()
		form := newEditForm(model.Host{
			Alias:            "demo",
			HostName:         "10.0.0.1",
			Managed:          true,
			PasswordStored:   true,
			PassphraseStored: true,
		})
		_ = form.setFocus(fieldPassphrase)
		form.inputs[fieldPassphrase].SetValue("typed-pp")

		_, _ = form.update(ctrlX)
		if !form.clearPassphrase {
			t.Fatal("expected clearPassphrase to be true after ctrl+x on passphrase field")
		}
		if form.clearPassword {
			t.Fatal("did not expect clearPassword to toggle when focused on passphrase")
		}
		if form.inputs[fieldPassphrase].Value() != "" {
			t.Fatalf("expected passphrase input to be cleared, got %q", form.inputs[fieldPassphrase].Value())
		}

		_, _ = form.update(tea.PasteMsg{Content: "new-pp"})
		if form.clearPassphrase {
			t.Fatal("expected clearPassphrase to reset when typing new passphrase")
		}
	})

	t.Run("no-op when credential not stored", func(t *testing.T) {
		t.Parallel()
		form := newEditForm(model.Host{
			Alias:    "demo",
			HostName: "10.0.0.1",
			Managed:  true,
		})
		_ = form.setFocus(fieldPassword)
		_, _ = form.update(ctrlX)
		if form.clearPassword {
			t.Fatal("did not expect clearPassword to toggle when not stored")
		}

		_ = form.setFocus(fieldPassphrase)
		_, _ = form.update(ctrlX)
		if form.clearPassphrase {
			t.Fatal("did not expect clearPassphrase to toggle when not stored")
		}
	})
}

func TestCredentialStatusText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		label    string
		value    string
		stored   bool
		clearing bool
		want     string
	}{
		{
			name:  "password replace",
			label: "Password",
			value: "secret",
			want:  "Password: will replace stored password on save",
		},
		{
			name:   "password stored",
			label:  "Password",
			stored: true,
			want:   "Password: already stored; leave blank to keep it",
		},
		{
			name:  "password not stored",
			label: "Password",
			want:  "Password: not stored",
		},
		{
			name:     "passphrase clear",
			label:    "Passphrase",
			stored:   true,
			clearing: true,
			want:     "Passphrase: will clear stored passphrase on save",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := credentialStatusText(tc.label, tc.value, tc.stored, tc.clearing)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHostFormSystemOverlayFocusAndView(t *testing.T) {
	t.Parallel()

	systemHost := model.Host{
		Alias:        "prod-box",
		HostName:     "10.0.0.1",
		User:         "root",
		Port:         22,
		Managed:      false,
		LocalForward: []string{"8080:localhost:80"},
	}
	form := newEditForm(systemHost)
	_ = form.init()

	if form.focusIndex != fieldDisplayName {
		t.Fatalf("expected initial focus on fieldDisplayName for system host, got %d", form.focusIndex)
	}
	for _, ro := range []int{fieldAlias, fieldLocalForward, fieldRemoteForward} {
		if form.isEditable(ro) {
			t.Fatalf("expected field %d to be read-only for system host", ro)
		}
	}

	rendered := ansi.Strip(form.view(newStyles(), 70, 50))
	if !strings.Contains(rendered, "Edit Server") || !strings.Contains(rendered, "Editing: prod-box") {
		t.Fatalf("expected edit header in view, got %q", rendered)
	}
	if !strings.Contains(rendered, "prod-box (read-only)") {
		t.Fatalf("expected read-only alias in view, got %q", rendered)
	}
	if !strings.Contains(rendered, "8080:localhost:80 (read-only)") {
		t.Fatalf("expected read-only LocalForward in view, got %q", rendered)
	}
	if !strings.Contains(rendered, "- (read-only)") {
		t.Fatalf("expected read-only placeholder for empty RemoteFwd in view, got %q", rendered)
	}
	if !strings.Contains(rendered, "Password: not stored") || !strings.Contains(rendered, "Passphrase: not stored") {
		t.Fatalf("expected credential status lines in edit view, got %q", rendered)
	}
}

func TestHostFormViewError(t *testing.T) {
	t.Parallel()

	t.Run("add mode shows error without credential status", func(t *testing.T) {
		t.Parallel()
		form := newAddForm()
		_ = form.init()
		form.errorText = "alias is required"

		rendered := ansi.Strip(form.view(newStyles(), 70, 50))
		if !strings.Contains(rendered, "New Server") {
			t.Fatalf("expected 'New Server' header, got %q", rendered)
		}
		if strings.Contains(rendered, "Password: not stored") {
			t.Fatalf("did not expect credential status in add view, got %q", rendered)
		}
		if !strings.Contains(rendered, "alias is required") {
			t.Fatalf("expected error text in add view, got %q", rendered)
		}
	})

	t.Run("edit mode places error directly after passphrase status", func(t *testing.T) {
		t.Parallel()
		form := newEditForm(model.Host{Alias: "demo", HostName: "10.0.0.1", Managed: true})
		_ = form.init()
		form.errorText = "host is required"

		rendered := ansi.Strip(form.view(newStyles(), 70, 50))
		lines := strings.Split(rendered, "\n")
		passphraseIdx, errIdx := -1, -1
		for i, line := range lines {
			if strings.Contains(line, "Passphrase: not stored") {
				passphraseIdx = i
			}
			if strings.Contains(line, "host is required") {
				errIdx = i
			}
		}
		if passphraseIdx < 0 || errIdx < 0 {
			t.Fatalf("expected passphrase status and error lines in edit view, got %q", rendered)
		}
		if errIdx != passphraseIdx+1 {
			t.Fatalf("expected error directly after passphrase status (line %d), got line %d", passphraseIdx+1, errIdx)
		}
	})
}

func TestHostFormViewErrorPinnedWhenScrolled(t *testing.T) {
	t.Parallel()

	type focusCase struct {
		name  string
		field int
		label string
	}

	modes := []struct {
		name   string
		build  func() hostForm
		focus  []focusCase
		errMsg string
	}{
		{
			name:   "add",
			build:  newAddForm,
			errMsg: "alias is required",
			focus: []focusCase{
				{name: "top", field: fieldAlias, label: "Alias *"},
				{name: "middle", field: fieldPassword, label: "Password"},
				{name: "bottom", field: fieldRemoteForward, label: "RemoteFwd"},
			},
		},
		{
			name: "managed edit",
			build: func() hostForm {
				return newEditForm(model.Host{Alias: "demo", HostName: "10.0.0.1", Managed: true})
			},
			errMsg: "host is required",
			focus: []focusCase{
				{name: "top", field: fieldAlias, label: "Alias *"},
				{name: "middle", field: fieldPassword, label: "Password"},
				{name: "bottom", field: fieldRemoteForward, label: "RemoteFwd"},
			},
		},
		{
			name: "system edit",
			build: func() hostForm {
				return newEditForm(model.Host{Alias: "prod-box", HostName: "10.0.0.2", Managed: false})
			},
			errMsg: "failed to save overlay",
			focus: []focusCase{
				{name: "top", field: fieldDisplayName, label: "Name"},
				{name: "middle", field: fieldPassword, label: "Password"},
				{name: "bottom", field: fieldForwardAgent, label: "ForwardAgent"},
			},
		},
	}

	// Panel heights 22 and 28 correspond to 24-row and 30-row terminals
	// (2 rows reserved for status and footer bars; availableHeight 18 and 24).
	for _, height := range []int{22, 28} {
		for _, mode := range modes {
			for _, fc := range mode.focus {
				t.Run(fmt.Sprintf("h%d/%s/%s", height, mode.name, fc.name), func(t *testing.T) {
					t.Parallel()
					form := mode.build()
					_ = form.init()
					_ = form.setFocus(fc.field)
					form.errorText = mode.errMsg

					rendered := form.view(newStyles(), 70, height)
					plain := ansi.Strip(rendered)

					if !strings.Contains(plain, mode.errMsg) {
						t.Fatalf("expected pinned error %q in rendered view:\n%s", mode.errMsg, plain)
					}
					if !strings.Contains(plain, fc.label) {
						t.Fatalf("expected focused field %q in rendered view:\n%s", fc.label, plain)
					}
					if gotHeight := lipgloss.Height(rendered); gotHeight != height {
						t.Fatalf("expected panel height %d, got %d", height, gotHeight)
					}
				})
			}
		}
	}
}

func TestHostFormViewLongWrappedError(t *testing.T) {
	t.Parallel()

	longErr := "failed to save SSH host configuration: permission denied while writing ~/.ssh/vpsm.conf and updating managed include block"

	for _, tc := range []struct {
		name  string
		build func() hostForm
		label string
	}{
		{name: "add", build: newAddForm, label: "Alias *"},
		{
			name: "edit",
			build: func() hostForm {
				return newEditForm(model.Host{Alias: "demo", HostName: "10.0.0.1", Managed: true})
			},
			label: "Alias *",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			form := tc.build()
			_ = form.init()
			form.errorText = longErr

			rendered := form.view(newStyles(), 48, 22)
			plain := ansi.Strip(rendered)

			for _, token := range []string{"failed to save", "permission denied", "include block"} {
				if !strings.Contains(plain, token) {
					t.Fatalf("expected wrapped error fragment %q in view:\n%s", token, plain)
				}
			}
			if !strings.Contains(plain, tc.label) {
				t.Fatalf("expected focused field %q in view:\n%s", tc.label, plain)
			}
			if gotHeight := lipgloss.Height(rendered); gotHeight != 22 {
				t.Fatalf("expected panel height 22, got %d", gotHeight)
			}
		})
	}
}

func TestHostFormViewMinimalHeights(t *testing.T) {
	t.Parallel()

	longErr := "failed to save SSH host configuration: permission denied while writing ~/.ssh/vpsm.conf"

	for _, height := range []int{6, 5, 4, 2, 0} {
		for _, errMsg := range []string{"alias is required", longErr} {
			for _, editMode := range []bool{false, true} {
				t.Run(fmt.Sprintf("h%d/edit_%t/len_%d", height, editMode, len(errMsg)), func(t *testing.T) {
					t.Parallel()
					var form hostForm
					if editMode {
						form = newEditForm(model.Host{Alias: "demo", HostName: "10.0.0.1", Managed: true})
					} else {
						form = newAddForm()
					}
					_ = form.init()
					form.errorText = errMsg

					rendered := form.view(newStyles(), 48, height)
					plain := ansi.Strip(rendered)

					expectedPrefix := "alias is required"
					if errMsg == longErr {
						expectedPrefix = "failed to save"
					}
					if !strings.Contains(plain, expectedPrefix) {
						t.Fatalf("expected error prefix %q at height %d:\n%s", expectedPrefix, height, plain)
					}
					if height == 6 && !strings.Contains(plain, "Alias *") {
						t.Fatalf("expected focused field visible alongside error at height 6:\n%s", plain)
					}
				})
			}
		}
	}
}

func TestScrollFormContentNonPositiveHeight(t *testing.T) {
	t.Parallel()

	for _, h := range []int{0, -1, -5} {
		if got := scrollFormContent("line1\nline2\nline3", 1, h); got != "" {
			t.Fatalf("scrollFormContent(height=%d) = %q, want empty string", h, got)
		}
	}
}
