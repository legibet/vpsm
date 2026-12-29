package sshconfig

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEnsureManagedConfigAddsIncludeAtTop(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("mkdir ssh dir: %v", err)
	}
	if err := os.WriteFile(mainPath, []byte("Host prod\n  HostName 10.0.0.1\n"), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}

	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	content, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main config: %v", err)
	}
	if !strings.HasPrefix(string(content), "Include "+managedPath+"\n") {
		t.Fatalf("expected managed include at top, got %q", string(content))
	}
}

func TestEnsureManagedConfigDoesNotRewriteExistingInclude(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("mkdir ssh dir: %v", err)
	}
	content := "Include " + managedPath + "\n\nHost prod\n  HostName 10.0.0.1\n"
	if err := os.WriteFile(mainPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}

	modTime := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(mainPath, modTime, modTime); err != nil {
		t.Fatalf("set main config time: %v", err)
	}

	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	info, err := os.Stat(mainPath)
	if err != nil {
		t.Fatalf("stat main config: %v", err)
	}
	if !info.ModTime().Equal(modTime) {
		t.Fatalf("expected mod time %v, got %v", modTime, info.ModTime())
	}

	got, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main config: %v", err)
	}
	if string(got) != content {
		t.Fatalf("expected content unchanged, got %q", string(got))
	}
}

func TestUpsertAndDeleteManagedHost(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:        "lab-1",
		DisplayName:  "Lab Primary",
		HostName:     "203.0.113.10",
		User:         "ubuntu",
		Port:         2202,
		IdentityFile: "~/.ssh/id_lab",
	}); err != nil {
		t.Fatalf("upsert managed host: %v", err)
	}

	hosts, err := ParsePath(mainPath)
	if err != nil {
		t.Fatalf("parse main config: %v", err)
	}
	if len(hosts) != 1 || hosts[0].Alias != "lab-1" || hosts[0].DisplayName != "Lab Primary" || hosts[0].IdentityFile != "~/.ssh/id_lab" {
		t.Fatalf("unexpected parsed hosts: %+v", hosts)
	}
	content, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config after upsert: %v", err)
	}
	if !strings.Contains(string(content), "# vpsm-name: Lab Primary") {
		t.Fatalf("expected managed config to store display name comment, got %q", string(content))
	}

	if err := DeleteManagedHost(managedPath, "lab-1"); err != nil {
		t.Fatalf("delete managed host: %v", err)
	}

	hosts, err = ParsePath(mainPath)
	if err != nil {
		t.Fatalf("parse main config after delete: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected no hosts after delete, got %+v", hosts)
	}
	content, err = os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}
	if !strings.Contains(string(content), "Managed by vpsm") {
		t.Fatalf("expected managed header, got %q", string(content))
	}
}

func TestUpsertManagedHostWritesNetworkDirectives(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:         "app-1",
		HostName:      "10.0.0.5",
		User:          "deploy",
		ProxyJump:     "bastion",
		ForwardAgent:  "yes",
		LocalForward:  []string{"8080:localhost:80"},
		RemoteForward: []string{"9090:localhost:9090"},
	}); err != nil {
		t.Fatalf("upsert managed host: %v", err)
	}

	content, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}

	text := string(content)
	if !strings.Contains(text, "ProxyJump bastion") {
		t.Fatalf("expected ProxyJump in config, got %q", text)
	}
	if !strings.Contains(text, "ForwardAgent yes") {
		t.Fatalf("expected ForwardAgent in config, got %q", text)
	}
	if !strings.Contains(text, "LocalForward 8080:localhost:80") {
		t.Fatalf("expected LocalForward in config, got %q", text)
	}
	if !strings.Contains(text, "RemoteForward 9090:localhost:9090") {
		t.Fatalf("expected RemoteForward in config, got %q", text)
	}

	// Round-trip: parse and verify
	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d", len(hosts))
	}
	h := hosts[0]
	if h.ProxyJump != "bastion" {
		t.Fatalf("expected ProxyJump %q, got %q", "bastion", h.ProxyJump)
	}
	if h.ForwardAgent != "yes" {
		t.Fatalf("expected ForwardAgent %q, got %q", "yes", h.ForwardAgent)
	}
	if len(h.LocalForward) != 1 || h.LocalForward[0] != "8080:localhost:80" {
		t.Fatalf("unexpected LocalForward: %v", h.LocalForward)
	}
	if len(h.RemoteForward) != 1 || h.RemoteForward[0] != "9090:localhost:9090" {
		t.Fatalf("unexpected RemoteForward: %v", h.RemoteForward)
	}
}

func TestUpsertOverlayWritesPartialBlock(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "prod-box",
		User:  "deploy",
	}); err != nil {
		t.Fatalf("upsert overlay: %v", err)
	}

	content, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, "# vpsm-overlay") {
		t.Fatalf("expected overlay comment, got %q", text)
	}
	if !strings.Contains(text, "Host prod-box") {
		t.Fatalf("expected Host line, got %q", text)
	}
	if !strings.Contains(text, "User deploy") {
		t.Fatalf("expected User directive, got %q", text)
	}
	// Should NOT have HostName since we didn't set it.
	if strings.Contains(text, "HostName") {
		t.Fatalf("expected no HostName in overlay, got %q", text)
	}
}

func TestOverlayRoundTripsOverlayFlag(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "test-box",
		User:  "admin",
		Port:  2222,
	}); err != nil {
		t.Fatalf("upsert overlay: %v", err)
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d", len(hosts))
	}
	if !hosts[0].Overlay {
		t.Fatal("expected Overlay flag to be true after round-trip")
	}
	if hosts[0].User != "admin" {
		t.Fatalf("expected User %q, got %q", "admin", hosts[0].User)
	}
	if hosts[0].Port != 2222 {
		t.Fatalf("expected Port %d, got %d", 2222, hosts[0].Port)
	}
	// HostName should be empty (not defaulted) for overlays.
	if hosts[0].HostName != "" {
		t.Fatalf("expected empty HostName for overlay, got %q", hosts[0].HostName)
	}
}

func TestOverlayIdentityFileAddsIdentitiesOnly(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias:        "key-box",
		IdentityFile: "~/.ssh/vpsm/key-box",
	}); err != nil {
		t.Fatalf("upsert overlay: %v", err)
	}

	content, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, "IdentityFile ~/.ssh/vpsm/key-box") {
		t.Fatalf("expected IdentityFile directive, got %q", text)
	}
	if !strings.Contains(text, "IdentitiesOnly yes") {
		t.Fatalf("expected IdentitiesOnly yes, got %q", text)
	}
}

func TestOverlayCoexistsWithFullManagedHost(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	// Add a full managed host.
	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "full-host",
		HostName: "10.0.0.1",
		User:     "root",
	}); err != nil {
		t.Fatalf("upsert full host: %v", err)
	}

	// Add an overlay.
	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "overlay-host",
		User:  "deploy",
	}); err != nil {
		t.Fatalf("upsert overlay: %v", err)
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 hosts, got %d", len(hosts))
	}

	// Verify both types are correctly preserved.
	var full, overlay *ImportedHost
	for i := range hosts {
		if hosts[i].Alias == "full-host" {
			full = &hosts[i]
		}
		if hosts[i].Alias == "overlay-host" {
			overlay = &hosts[i]
		}
	}
	if full == nil || overlay == nil {
		t.Fatal("expected both full and overlay hosts")
	}
	if full.Overlay {
		t.Fatal("expected full host to not be overlay")
	}
	if !overlay.Overlay {
		t.Fatal("expected overlay host to be overlay")
	}
}

func TestUpsertManagedHostRejectsInvalidAlias(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "bad alias",
		HostName: "203.0.113.10",
	})
	if err == nil {
		t.Fatal("expected invalid alias error")
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected no managed hosts, got %d", len(hosts))
	}
}

func TestValidateAliasRejectsHashAndControlCharsAndRoundTrips(t *testing.T) {
	t.Parallel()

	invalid := []struct {
		name    string
		alias   string
		wantErr string
	}{
		{"hash middle", "prod#1", "'#'"},
		{"hash prefix", "#prod", "'#'"},
		{"newline middle", "prod\nHost *", "control characters"},
		{"newline trailing", "prod\n", "control characters"},
		{"carriage return", "prod\r1", "control characters"},
		{"nul byte", "prod\x001", "control characters"},
		{"escape char", "prod\x1b1", "control characters"},
		{"tab char", "prod\t1", "control characters"},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateAlias(tc.alias)
			if err == nil {
				t.Fatalf("ValidateAlias(%q): expected error, got nil", tc.alias)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateAlias(%q): expected error containing %q, got %q", tc.alias, tc.wantErr, err.Error())
			}
		})
	}

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	validAliases := []string{"web-01", "prod_api.internal", "node@1", "db:primary"}
	for _, alias := range validAliases {
		if err := ValidateAlias(alias); err != nil {
			t.Fatalf("ValidateAlias(%q): unexpected error: %v", alias, err)
		}
		if err := UpsertManagedHost(managedPath, ImportedHost{
			Alias:    alias,
			HostName: "10.0.0.1",
		}); err != nil {
			t.Fatalf("UpsertManagedHost(%q): %v", alias, err)
		}
	}

	parsed, err := ParsePath(managedPath)
	if err != nil {
		t.Fatalf("ParsePath: %v", err)
	}
	gotAliases := make([]string, 0, len(parsed))
	for _, h := range parsed {
		gotAliases = append(gotAliases, h.Alias)
	}
	slices.Sort(validAliases)
	if !slices.Equal(gotAliases, validAliases) {
		t.Fatalf("round-trip aliases = %v, want %v", gotAliases, validAliases)
	}
}

func TestUpsertManagedHostRejectsControlCharsWithoutModifyingFile(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}
	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "existing",
		HostName: "10.0.0.1",
	}); err != nil {
		t.Fatalf("seed managed host: %v", err)
	}
	before, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read seeded config: %v", err)
	}

	payloads := []struct {
		name string
		val  string
	}{
		{"newline", "ok\nProxyCommand sh -c id"},
		{"cr", "ok\rHost *"},
		{"nul", "ok\x00bad"},
		{"esc", "ok\x1bbad"},
		{"tab", "ok\tbad"},
	}

	fieldSetters := []struct {
		name string
		set  func(h *ImportedHost, v string)
	}{
		{"Alias", func(h *ImportedHost, v string) { h.Alias = v }},
		{"DisplayName", func(h *ImportedHost, v string) { h.DisplayName = v }},
		{"HostName", func(h *ImportedHost, v string) { h.HostName = v }},
		{"User", func(h *ImportedHost, v string) { h.User = v }},
		{"IdentityFile", func(h *ImportedHost, v string) { h.IdentityFile = v }},
		{"ProxyJump", func(h *ImportedHost, v string) { h.ProxyJump = v }},
		{"ProxyCommand", func(h *ImportedHost, v string) { h.ProxyCommand = v }},
		{"ForwardAgent", func(h *ImportedHost, v string) { h.ForwardAgent = v }},
		{"LocalForward", func(h *ImportedHost, v string) { h.LocalForward = []string{v} }},
		{"RemoteForward", func(h *ImportedHost, v string) { h.RemoteForward = []string{v} }},
	}

	for _, field := range fieldSetters {
		for _, payload := range payloads {
			host := ImportedHost{
				Alias:    "web-1",
				HostName: "203.0.113.10",
			}
			field.set(&host, payload.val)

			err := UpsertManagedHost(managedPath, host)
			if err == nil {
				t.Fatalf("UpsertManagedHost %s=%s: expected error, got nil", field.name, payload.name)
			}
			if !strings.Contains(err.Error(), "control characters") {
				t.Fatalf("UpsertManagedHost %s=%s: expected control-character error, got %q", field.name, payload.name, err.Error())
			}

			overlay := ImportedHost{
				Alias: "sys-1",
			}
			field.set(&overlay, payload.val)

			err = UpsertOverlay(managedPath, overlay)
			if err == nil {
				t.Fatalf("UpsertOverlay %s=%s: expected error, got nil", field.name, payload.name)
			}
			if !strings.Contains(err.Error(), "control characters") {
				t.Fatalf("UpsertOverlay %s=%s: expected control-character error, got %q", field.name, payload.name, err.Error())
			}
		}
	}

	after, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read config after rejected upserts: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("expected managed config unchanged after rejected upserts;\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestUpsertValidatesPortBounds(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	for _, badPort := range []int{-22, -1, 65536, 100000} {
		if err := UpsertManagedHost(managedPath, ImportedHost{
			Alias:    "bad-managed",
			HostName: "10.0.0.1",
			Port:     badPort,
		}); err == nil || !strings.Contains(err.Error(), "1 and 65535") {
			t.Fatalf("UpsertManagedHost port %d: expected port range error, got %v", badPort, err)
		}

		if err := UpsertOverlay(managedPath, ImportedHost{
			Alias: "bad-overlay",
			Port:  badPort,
		}); err == nil || !strings.Contains(err.Error(), "1 and 65535") {
			t.Fatalf("UpsertOverlay port %d: expected port range error, got %v", badPort, err)
		}
	}

	// Port 0 is allowed as default-to-22 for managed hosts and unset for overlays.
	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "default-port",
		HostName: "10.0.0.1",
		Port:     0,
	}); err != nil {
		t.Fatalf("UpsertManagedHost port 0: %v", err)
	}
	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "max-port",
		HostName: "10.0.0.2",
		Port:     65535,
	}); err != nil {
		t.Fatalf("UpsertManagedHost port 65535: %v", err)
	}
	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "unset-overlay",
		User:  "deploy",
		Port:  0,
	}); err != nil {
		t.Fatalf("UpsertOverlay port 0: %v", err)
	}
	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "min-overlay",
		Port:  1,
	}); err != nil {
		t.Fatalf("UpsertOverlay port 1: %v", err)
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("ListManagedHosts: %v", err)
	}
	byAlias := make(map[string]ImportedHost, len(hosts))
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	if byAlias["default-port"].Port != 22 {
		t.Fatalf("expected default-port to normalize to 22, got %d", byAlias["default-port"].Port)
	}
	if byAlias["max-port"].Port != 65535 {
		t.Fatalf("expected max-port 65535, got %d", byAlias["max-port"].Port)
	}
	if byAlias["unset-overlay"].Port != 0 {
		t.Fatalf("expected unset-overlay port 0, got %d", byAlias["unset-overlay"].Port)
	}
	if byAlias["min-overlay"].Port != 1 {
		t.Fatalf("expected min-overlay port 1, got %d", byAlias["min-overlay"].Port)
	}
}

func TestNormalizeHostTrimsForwardsAndPreservesValidSingleLineValues(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:         "app-1",
		HostName:      "10.0.0.5",
		IdentityFile:  "~/.ssh/id_ed25519",
		ProxyCommand:  "ssh -W %h:%p bastion",
		LocalForward:  []string{"  8080:localhost:80  ", "   ", "", "127.0.0.1:8443 localhost:443"},
		RemoteForward: []string{"", "  9090:localhost:9090  ", " "},
	}); err != nil {
		t.Fatalf("UpsertManagedHost: %v", err)
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("ListManagedHosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d", len(hosts))
	}
	h := hosts[0]
	if h.ProxyCommand != "ssh -W %h:%p bastion" {
		t.Fatalf("ProxyCommand = %q, want %q", h.ProxyCommand, "ssh -W %h:%p bastion")
	}
	if h.IdentityFile != "~/.ssh/id_ed25519" {
		t.Fatalf("IdentityFile = %q, want %q", h.IdentityFile, "~/.ssh/id_ed25519")
	}
	wantLocal := []string{"8080:localhost:80", "127.0.0.1:8443 localhost:443"}
	if !slices.Equal(h.LocalForward, wantLocal) {
		t.Fatalf("LocalForward = %v, want %v", h.LocalForward, wantLocal)
	}
	wantRemote := []string{"9090:localhost:9090"}
	if !slices.Equal(h.RemoteForward, wantRemote) {
		t.Fatalf("RemoteForward = %v, want %v", h.RemoteForward, wantRemote)
	}
}

func TestAtomicWritePermissionsAndFailureCleanup(t *testing.T) {
	t.Parallel()

	t.Run("preserves 0600 permissions and leaves no temp files", func(t *testing.T) {
		t.Parallel()
		sshDir := filepath.Join(t.TempDir(), ".ssh")
		mainPath := filepath.Join(sshDir, "config")
		managedPath := filepath.Join(sshDir, "vpsm.conf")
		if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
			t.Fatalf("EnsureManagedConfig: %v", err)
		}
		if err := UpsertManagedHost(managedPath, ImportedHost{
			Alias:    "web-1",
			HostName: "10.0.0.1",
		}); err != nil {
			t.Fatalf("UpsertManagedHost: %v", err)
		}

		if runtime.GOOS != "windows" {
			for _, path := range []string{mainPath, managedPath} {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatalf("stat %s: %v", path, err)
				}
				if got := info.Mode().Perm(); got != 0o600 {
					t.Fatalf("%s mode = %o, want 600", path, got)
				}
			}
		}

		entries, err := os.ReadDir(sshDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".tmp-") {
				t.Fatalf("found leftover temp file %q", entry.Name())
			}
		}
	})

	t.Run("cleans up temp file when rename fails", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		targetDir := filepath.Join(dir, "vpsm.conf")
		if err := os.Mkdir(targetDir, 0o700); err != nil {
			t.Fatalf("mkdir target dir: %v", err)
		}

		if err := writeFileAtomic(targetDir, []byte("data"), 0o600); err == nil {
			t.Fatal("expected error when renaming onto directory")
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".tmp-") {
				t.Fatalf("found leftover temp file %q after rename failure", entry.Name())
			}
		}
	})

	t.Run("keeps previous file intact on write failure", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("read-only directory permission check requires non-root unix")
		}

		sshDir := filepath.Join(t.TempDir(), ".ssh")
		managedPath := filepath.Join(sshDir, "vpsm.conf")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			t.Fatalf("mkdir sshDir: %v", err)
		}
		if err := UpsertManagedHost(managedPath, ImportedHost{
			Alias:    "keep-me",
			HostName: "10.0.0.1",
		}); err != nil {
			t.Fatalf("seed host: %v", err)
		}
		before, err := os.ReadFile(managedPath)
		if err != nil {
			t.Fatalf("read seeded file: %v", err)
		}

		if err := os.Chmod(sshDir, 0o500); err != nil {
			t.Fatalf("chmod read-only: %v", err)
		}
		t.Cleanup(func() {
			_ = os.Chmod(sshDir, 0o700)
		})

		if err := UpsertManagedHost(managedPath, ImportedHost{
			Alias:    "new-host",
			HostName: "10.0.0.2",
		}); err == nil {
			t.Fatal("expected error writing to read-only directory")
		}

		after, err := os.ReadFile(managedPath)
		if err != nil {
			t.Fatalf("read file after failed write: %v", err)
		}
		if string(after) != string(before) {
			t.Fatalf("expected previous file intact;\nbefore:\n%s\nafter:\n%s", before, after)
		}

		entries, err := os.ReadDir(sshDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".tmp-") {
				t.Fatalf("found leftover temp file %q", entry.Name())
			}
		}
	})
}
