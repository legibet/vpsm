package sshconfig

import (
	"os"
	"path/filepath"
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

func TestUpsertManagedHostRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	tests := []struct {
		host    ImportedHost
		wantErr string
	}{
		{ImportedHost{Alias: "bad alias", HostName: "203.0.113.10"}, "whitespace"},
		{ImportedHost{Alias: "prod#1", HostName: "203.0.113.10"}, "'#'"},
		{ImportedHost{Alias: "-prod", HostName: "203.0.113.10"}, "start with '-'"},
		{ImportedHost{Alias: "prod", HostName: "203.0.113.10", Port: -1}, "between 1 and 65535"},
		{ImportedHost{Alias: "prod", HostName: "203.0.113.10", Port: 65536}, "between 1 and 65535"},
		{ImportedHost{Alias: "prod", HostName: "203.0.113.10\nProxyCommand id"}, "line breaks"},
		{ImportedHost{Alias: "prod", HostName: "203.0.113.10", LocalForward: []string{"8080 localhost:80\nProxyCommand id"}}, "line breaks"},
		{ImportedHost{Alias: "prod", HostName: "203.0.113.10", IdentityFile: `/tmp/bad"key`}, "double quotes"},
	}
	for _, tc := range tests {
		err := UpsertManagedHost(managedPath, tc.host)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("host %+v: expected error containing %q, got %v", tc.host, tc.wantErr, err)
		}
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected no managed hosts, got %d", len(hosts))
	}
}

func TestListManagedHostsMissingFileReturnsEmpty(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "does-not-exist.conf")
	hosts, err := ListManagedHosts(missingPath)
	if err != nil {
		t.Fatalf("list managed hosts on missing file: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected no managed hosts for missing file, got %+v", hosts)
	}
}

func TestUpsertOverlayUpdatesExistingEntry(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias: "prod-box",
		User:  "initial",
		Port:  2222,
	}); err != nil {
		t.Fatalf("initial upsert overlay: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias:   "prod-box",
		User:    "updated",
		Port:    2200,
		Overlay: false,
	}); err != nil {
		t.Fatalf("update upsert overlay: %v", err)
	}

	hosts, err := ListManagedHosts(managedPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host after update, got %d", len(hosts))
	}
	if !hosts[0].Overlay {
		t.Fatal("expected Overlay flag to remain true after update")
	}
	if hosts[0].User != "updated" {
		t.Fatalf("expected User %q, got %q", "updated", hosts[0].User)
	}
	if hosts[0].Port != 2200 {
		t.Fatalf("expected Port %d, got %d", 2200, hosts[0].Port)
	}

	content, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}
	text := string(content)
	if strings.Count(text, "Host prod-box") != 1 {
		t.Fatalf("expected single Host prod-box block, got %q", text)
	}
	if !strings.Contains(text, "# vpsm-overlay") {
		t.Fatalf("expected overlay comment, got %q", text)
	}
	if strings.Contains(text, "User initial") {
		t.Fatalf("expected previous User directive to be replaced, got %q", text)
	}
}

func TestEnsureManagedConfigQuotesSpacedPathAndIsIdempotent(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), "Jane Doe", ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("mkdir ssh dir: %v", err)
	}
	existing := "Host prod\n  HostName 10.0.0.1\n"
	if err := os.WriteFile(mainPath, []byte(existing), 0o600); err != nil {
		t.Fatalf("write main config: %v", err)
	}

	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("first ensure managed config: %v", err)
	}

	wantContent := `Include "` + managedPath + "\"\n\n" + existing
	content, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main config: %v", err)
	}
	if string(content) != wantContent {
		t.Fatalf("expected %q, got %q", wantContent, string(content))
	}

	modTime := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(mainPath, modTime, modTime); err != nil {
		t.Fatalf("set main config time: %v", err)
	}

	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("second ensure managed config: %v", err)
	}

	info, err := os.Stat(mainPath)
	if err != nil {
		t.Fatalf("stat main config: %v", err)
	}
	if !info.ModTime().Equal(modTime) {
		t.Fatalf("expected mod time %v unchanged, got %v", modTime, info.ModTime())
	}

	got, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main config after second call: %v", err)
	}
	if string(got) != wantContent {
		t.Fatalf("expected content unchanged, got %q", string(got))
	}
}

func TestHasManagedIncludeMatchesUnquotedAndQuotedPaths(t *testing.T) {
	t.Parallel()

	plainMain := filepath.Join(t.TempDir(), ".ssh", "config")
	plainManaged := filepath.Join(filepath.Dir(plainMain), "vpsm.conf")
	if !hasManagedInclude(plainMain, plainManaged, "Include "+plainManaged+"\n") {
		t.Fatal("expected unquoted non-spaced Include to match")
	}

	spacedMain := filepath.Join(t.TempDir(), "Jane Doe", ".ssh", "config")
	spacedManaged := filepath.Join(filepath.Dir(spacedMain), "vpsm.conf")
	if !hasManagedInclude(spacedMain, spacedManaged, `Include "`+spacedManaged+"\"\n") {
		t.Fatal("expected double-quoted spaced Include to match")
	}
	if hasManagedInclude(spacedMain, spacedManaged, "Include "+spacedManaged+"\n") {
		t.Fatal("expected unquoted spaced Include not to match")
	}
}

func TestSpacedIdentityFileRoundTripAndRewritePreservation(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), "Jane Doe", ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	managedKey := filepath.Join(sshDir, "My Keys", "id_lab")
	overlayKey := filepath.Join(sshDir, "Overlay Keys", "id_prod")

	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:        "lab-1",
		HostName:     "203.0.113.10",
		User:         "ubuntu",
		IdentityFile: managedKey,
	}); err != nil {
		t.Fatalf("upsert managed host: %v", err)
	}

	if err := UpsertOverlay(managedPath, ImportedHost{
		Alias:        "prod-box",
		IdentityFile: overlayKey,
	}); err != nil {
		t.Fatalf("upsert overlay: %v", err)
	}

	// Trigger a reload and rewrite of all entries via an unrelated host update.
	if err := UpsertManagedHost(managedPath, ImportedHost{
		Alias:    "web-1",
		HostName: "203.0.113.20",
		User:     "deploy",
	}); err != nil {
		t.Fatalf("upsert unrelated host: %v", err)
	}

	raw, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read managed config: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `  IdentityFile "`+managedKey+`"`) {
		t.Fatalf("expected quoted managed IdentityFile, got %q", text)
	}
	if !strings.Contains(text, `  IdentityFile "`+overlayKey+`"`) {
		t.Fatalf("expected quoted overlay IdentityFile, got %q", text)
	}

	for _, parseTarget := range []string{managedPath, mainPath} {
		hosts, err := ParsePath(parseTarget)
		if err != nil {
			t.Fatalf("parse %q: %v", parseTarget, err)
		}
		if len(hosts) != 3 {
			t.Fatalf("expected 3 hosts from %q, got %d: %+v", parseTarget, len(hosts), hosts)
		}
		byAlias := make(map[string]ImportedHost, len(hosts))
		for _, h := range hosts {
			byAlias[h.Alias] = h
		}
		if got := byAlias["lab-1"].IdentityFile; got != managedKey {
			t.Fatalf("parse %q: expected lab-1 IdentityFile %q, got %q", parseTarget, managedKey, got)
		}
		if got := byAlias["prod-box"].IdentityFile; got != overlayKey {
			t.Fatalf("parse %q: expected prod-box IdentityFile %q, got %q", parseTarget, overlayKey, got)
		}
		if !byAlias["prod-box"].Overlay {
			t.Fatalf("parse %q: expected prod-box Overlay to remain true", parseTarget)
		}
	}
}

func TestEnsureManagedConfigAndOverlayRejectDoubleQuotes(t *testing.T) {
	t.Parallel()

	sshDir := filepath.Join(t.TempDir(), ".ssh")
	mainPath := filepath.Join(sshDir, "config")
	badManagedPath := filepath.Join(sshDir, `bad"vpsm.conf`)

	err := EnsureManagedConfig(mainPath, badManagedPath)
	if err == nil || !strings.Contains(err.Error(), "double quotes") {
		t.Fatalf("expected double quotes error from EnsureManagedConfig, got %v", err)
	}
	if _, statErr := os.Stat(mainPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected main config not to be created on error, stat err: %v", statErr)
	}

	managedPath := filepath.Join(sshDir, "vpsm.conf")
	if err := EnsureManagedConfig(mainPath, managedPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}
	err = UpsertOverlay(managedPath, ImportedHost{
		Alias:        "prod-box",
		IdentityFile: `/tmp/bad"key`,
	})
	if err == nil || !strings.Contains(err.Error(), "double quotes") {
		t.Fatalf("expected double quotes error from UpsertOverlay, got %v", err)
	}
}
