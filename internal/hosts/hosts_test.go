package hosts

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"vpsm/internal/config"
	"vpsm/internal/model"
	"vpsm/internal/sshconfig"
	"vpsm/internal/sshutil"
	"vpsm/internal/store"
)

func TestAddManagedHostTrimsAliasBeforeDuplicateCheck(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths := testPaths(t)
	st, err := store.Open(paths.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	if err := sshconfig.EnsureManagedConfig(paths.SSHConfigPath, paths.ManagedConfigPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	svc := NewHostService(paths, st)
	if err := svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
	}); err != nil {
		t.Fatalf("add managed host: %v", err)
	}

	err = svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:    " prod-1 ",
		HostName: "203.0.113.11",
	})
	if err == nil {
		t.Fatal("expected duplicate alias error")
	}

	hosts, err := sshconfig.ListManagedHosts(paths.ManagedConfigPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected exactly one managed host, got %d", len(hosts))
	}
	if hosts[0].Alias != "prod-1" {
		t.Fatalf("expected trimmed alias %q, got %q", "prod-1", hosts[0].Alias)
	}
	if hosts[0].HostName != "203.0.113.10" {
		t.Fatalf("expected original host to remain unchanged, got %q", hosts[0].HostName)
	}
}

func TestAddManagedHostPreservesMultipleForwardRules(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths := testPaths(t)
	st, err := store.Open(paths.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	if err := sshconfig.EnsureManagedConfig(paths.SSHConfigPath, paths.ManagedConfigPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	svc := NewHostService(paths, st)

	// Simulate form input with comma-separated forward rules
	err = svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:         "fwd-test",
		HostName:      "10.0.0.5",
		LocalForward:  "8080:localhost:80, 9090:localhost:9090",
		RemoteForward: "3000:localhost:3000, 4000:localhost:4000",
	})
	if err != nil {
		t.Fatalf("add managed host: %v", err)
	}

	hosts, err := sshconfig.ListManagedHosts(paths.ManagedConfigPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d", len(hosts))
	}

	h := hosts[0]
	if len(h.LocalForward) != 2 {
		t.Fatalf("expected 2 LocalForward entries, got %d: %v", len(h.LocalForward), h.LocalForward)
	}
	if h.LocalForward[0] != "8080:localhost:80" || h.LocalForward[1] != "9090:localhost:9090" {
		t.Fatalf("unexpected LocalForward: %v", h.LocalForward)
	}
	if len(h.RemoteForward) != 2 {
		t.Fatalf("expected 2 RemoteForward entries, got %d: %v", len(h.RemoteForward), h.RemoteForward)
	}
	if h.RemoteForward[0] != "3000:localhost:3000" || h.RemoteForward[1] != "4000:localhost:4000" {
		t.Fatalf("unexpected RemoteForward: %v", h.RemoteForward)
	}
}

func TestUpdateManagedHostPersistsProxyCommand(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "root",
		ProxyCommand: "ssh -W %h:%p old-bastion",
	}
	passwords := newFakeSecretStore()
	metadata := newFakeMetadataStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
	}

	err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "ubuntu",
		ProxyCommand: "ssh -W %h:%p bastion",
	})
	if err != nil {
		t.Fatalf("update managed host: %v", err)
	}

	host, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get managed host: %v", err)
	}
	if !ok {
		t.Fatal("expected managed host to still exist")
	}
	if host.ProxyCommand != "ssh -W %h:%p bastion" {
		t.Fatalf("expected ProxyCommand to be updated, got %q", host.ProxyCommand)
	}
	if host.User != "ubuntu" {
		t.Fatalf("expected updated user %q, got %q", "ubuntu", host.User)
	}
}

func TestAddManagedHostRejectsInvalidAliasBeforeWriting(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths := testPaths(t)
	st, err := store.Open(paths.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	if err := sshconfig.EnsureManagedConfig(paths.SSHConfigPath, paths.ManagedConfigPath); err != nil {
		t.Fatalf("ensure managed config: %v", err)
	}

	svc := NewHostService(paths, st)
	err = svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:    "bad alias",
		HostName: "203.0.113.10",
	})
	if err == nil {
		t.Fatal("expected invalid alias error")
	}

	hosts, err := sshconfig.ListManagedHosts(paths.ManagedConfigPath)
	if err != nil {
		t.Fatalf("list managed hosts: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected no managed hosts, got %d", len(hosts))
	}
}

func TestAddManagedHostRollsBackWhenPasswordWriteFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	passwords := newFakeSecretStore()
	passwords.failSetOnce = true
	metadata := newFakeMetadataStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
	}

	err := svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		Password: "secret",
	})
	if err == nil {
		t.Fatal("expected password write error")
	}

	if _, ok, _ := managed.Get("prod-1"); ok {
		t.Fatal("expected managed host rollback to remove alias")
	}
	if _, ok, _ := passwords.GetIfExists("prod-1"); ok {
		t.Fatal("expected password rollback to remove stored secret")
	}
}

func TestAddManagedHostRollsBackWhenPassphraseWriteFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	passwords := newFakeSecretStore()
	passphrases := newFakeSecretStore()
	passphrases.failSetOnce = true
	metadata := newFakeMetadataStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     metadata,
	}

	err := svc.AddManagedHost(ctx, AddManagedHostInput{
		Alias:      "prod-1",
		HostName:   "203.0.113.10",
		Password:   "pw",
		Passphrase: "pp",
	})
	if err == nil {
		t.Fatal("expected passphrase write error")
	}

	if _, ok, _ := managed.Get("prod-1"); ok {
		t.Fatal("expected managed host rollback to remove alias")
	}
	if _, ok, _ := passwords.GetIfExists("prod-1"); ok {
		t.Fatal("expected password rollback to remove stored secret")
	}
	if _, ok, _ := passphrases.GetIfExists("prod-1"); ok {
		t.Fatal("expected passphrase rollback to remove stored secret")
	}
}

func TestDeleteManagedHostDeletesPassphrase(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "pw"
	passphrases := newFakeSecretStore()
	passphrases.values["prod-1"] = "pp"
	metadata := newFakeMetadataStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     metadata,
	}

	if err := svc.DeleteManagedHost(ctx, "prod-1"); err != nil {
		t.Fatalf("delete managed host: %v", err)
	}

	if _, ok, _ := passwords.GetIfExists("prod-1"); ok {
		t.Fatal("expected password to be deleted")
	}
	if _, ok, _ := passphrases.GetIfExists("prod-1"); ok {
		t.Fatal("expected passphrase to be deleted")
	}
}

func TestUpdateManagedHostRollsBackWhenPasswordWriteFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "old-secret"
	passwords.failSetOnce = true
	metadata := newFakeMetadataStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
	}

	err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
		Alias:    "prod-1",
		HostName: "203.0.113.11",
		User:     "ubuntu",
		Password: "new-secret",
	})
	if err == nil {
		t.Fatal("expected password write error")
	}

	host, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get managed host: %v", err)
	}
	if !ok {
		t.Fatal("expected managed host to be restored")
	}
	if host.HostName != "203.0.113.10" || host.User != "root" {
		t.Fatalf("expected original host state, got %+v", host)
	}

	password, ok, err := passwords.GetIfExists("prod-1")
	if err != nil {
		t.Fatalf("get password: %v", err)
	}
	if !ok || password != "old-secret" {
		t.Fatalf("expected original password to be restored, got %q", password)
	}
}

func TestUpdateManagedHostPassphraseFailurePreservesUntouchedPassword(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "stored-password"
	passphrases := newFakeSecretStore()
	passphrases.failSetOnce = true

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     newFakeMetadataStore(),
	}

	err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
		Alias:      "prod-1",
		HostName:   "203.0.113.11",
		User:       "ubuntu",
		Passphrase: "new-passphrase",
	})
	if err == nil {
		t.Fatal("expected passphrase write error")
	}

	host, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get managed host: %v", err)
	}
	if !ok || host.HostName != "203.0.113.10" || host.User != "root" {
		t.Fatalf("expected original host state, got %+v", host)
	}

	password, ok, err := passwords.GetIfExists("prod-1")
	if err != nil {
		t.Fatalf("get password: %v", err)
	}
	if !ok || password != "stored-password" {
		t.Fatalf("expected untouched password to remain, got %q", password)
	}
}

func TestDeleteManagedHostRestoresStateWhenDeleteMetadataFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "secret"
	metadata := newFakeMetadataStore()
	metadata.hosts["prod-1"] = model.Host{Alias: "prod-1", Favorite: true}
	metadata.deleteErr = errors.New("delete metadata failed")

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
	}

	err := svc.DeleteManagedHost(ctx, "prod-1")
	if err == nil {
		t.Fatal("expected metadata delete error")
	}

	host, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get managed host: %v", err)
	}
	if !ok || host.HostName != "203.0.113.10" {
		t.Fatalf("expected managed host to be restored, got %+v", host)
	}

	password, ok, err := passwords.GetIfExists("prod-1")
	if err != nil {
		t.Fatalf("get password: %v", err)
	}
	if !ok || password != "secret" {
		t.Fatalf("expected password to be restored, got %q", password)
	}

	if _, err := metadata.GetHost(ctx, "prod-1"); err != nil {
		t.Fatalf("expected metadata to remain, got %v", err)
	}
}

func TestUpdateSystemHostOverlayPreservesExistingOverrideOnSecretOnlyUpdate(t *testing.T) {
	t.Parallel()

	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:   "prod-1",
		User:    "ubuntu",
		Overlay: true,
	}
	managed.systemHosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
		Port:     22,
	}
	passwords := newFakeSecretStore()

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     newFakeMetadataStore(),
	}

	err := svc.UpdateSystemHostOverlay(UpdateManagedHostInput{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "ubuntu",
		Port:     22,
		Password: "new-secret",
	})
	if err != nil {
		t.Fatalf("update system host overlay: %v", err)
	}

	overlay, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get overlay: %v", err)
	}
	if !ok {
		t.Fatal("expected overlay to remain")
	}
	if !overlay.Overlay || overlay.User != "ubuntu" {
		t.Fatalf("expected existing overlay to be preserved, got %+v", overlay)
	}
	password, ok, err := passwords.GetIfExists("prod-1")
	if err != nil {
		t.Fatalf("get password: %v", err)
	}
	if !ok || password != "new-secret" {
		t.Fatalf("expected stored password to be updated, got %q", password)
	}
}

func TestUpdateSystemHostOverlayRestoresOverlayWhenSecretWriteFails(t *testing.T) {
	t.Parallel()

	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		User:         "ubuntu",
		IdentityFile: "~/.ssh/id_prod",
		Overlay:      true,
	}
	managed.systemHosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "root",
		Port:         22,
		IdentityFile: "~/.ssh/id_root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "old-secret"
	passwords.failSetOnce = true

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     newFakeMetadataStore(),
	}

	err := svc.UpdateSystemHostOverlay(UpdateManagedHostInput{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "ubuntu",
		Port:         22,
		IdentityFile: "~/.ssh/id_prod",
		Password:     "new-secret",
	})
	if err == nil {
		t.Fatal("expected password write error")
	}

	overlay, ok, getErr := managed.Get("prod-1")
	if getErr != nil {
		t.Fatalf("get overlay: %v", getErr)
	}
	if !ok {
		t.Fatal("expected overlay to be restored")
	}
	if !overlay.Overlay || overlay.User != "ubuntu" || overlay.IdentityFile != "~/.ssh/id_prod" {
		t.Fatalf("expected original overlay to be restored, got %+v", overlay)
	}

	password, ok, getErr := passwords.GetIfExists("prod-1")
	if getErr != nil {
		t.Fatalf("get password: %v", getErr)
	}
	if !ok || password != "old-secret" {
		t.Fatalf("expected original password to remain, got %q", password)
	}
}

func TestUpdateSystemHostOverlayPassphraseFailurePreservesUntouchedPassword(t *testing.T) {
	t.Parallel()

	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		User:         "ubuntu",
		IdentityFile: "~/.ssh/id_prod",
		Overlay:      true,
	}
	managed.systemHosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "root",
		Port:         22,
		IdentityFile: "~/.ssh/id_root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "stored-password"
	passphrases := newFakeSecretStore()
	passphrases.failSetOnce = true

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     newFakeMetadataStore(),
	}

	err := svc.UpdateSystemHostOverlay(UpdateManagedHostInput{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "deploy",
		Port:         22,
		IdentityFile: "~/.ssh/id_prod",
		Passphrase:   "new-passphrase",
	})
	if err == nil {
		t.Fatal("expected passphrase write error")
	}

	overlay, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get overlay: %v", err)
	}
	if !ok || !overlay.Overlay || overlay.User != "ubuntu" || overlay.IdentityFile != "~/.ssh/id_prod" {
		t.Fatalf("expected original overlay to be restored, got %+v", overlay)
	}

	password, ok, err := passwords.GetIfExists("prod-1")
	if err != nil {
		t.Fatalf("get password: %v", err)
	}
	if !ok || password != "stored-password" {
		t.Fatalf("expected untouched password to remain, got %q", password)
	}
}

func TestSetupManagedHostKeyWritesBackIdentityFile(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "secret"
	metadata := newFakeMetadataStore()
	keySetup := &fakeKeySetupRunner{
		result: keySetupResult{IdentityFile: "~/.ssh/vpsm/prod-1_ed25519"},
	}

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
		keySetup:     keySetup,
	}

	if err := svc.SetupManagedHostKey(ctx, "prod-1", nil, nil, nil); err != nil {
		t.Fatalf("setup managed host key: %v", err)
	}

	host, ok, err := managed.Get("prod-1")
	if err != nil {
		t.Fatalf("get managed host: %v", err)
	}
	if !ok {
		t.Fatal("expected managed host to remain")
	}
	if host.IdentityFile != "~/.ssh/vpsm/prod-1_ed25519" {
		t.Fatalf("unexpected identity file: %q", host.IdentityFile)
	}
	if keySetup.lastAlias != "prod-1" {
		t.Fatalf("expected key setup to target prod-1, got %q", keySetup.lastAlias)
	}
	if keySetup.lastCreds.Password != "secret" {
		t.Fatalf("expected stored password to be passed through, got %q", keySetup.lastCreds.Password)
	}
}

func TestSetupManagedHostKeyPassesBothCredentials(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:    "prod-1",
		HostName: "203.0.113.10",
		User:     "root",
	}
	passwords := newFakeSecretStore()
	passwords.values["prod-1"] = "pw"
	passphrases := newFakeSecretStore()
	passphrases.values["prod-1"] = "pp"
	metadata := newFakeMetadataStore()
	keySetup := &fakeKeySetupRunner{
		result: keySetupResult{IdentityFile: "~/.ssh/vpsm/prod-1_ed25519"},
	}

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     metadata,
		keySetup:     keySetup,
	}

	if err := svc.SetupManagedHostKey(ctx, "prod-1", nil, nil, nil); err != nil {
		t.Fatalf("setup managed host key: %v", err)
	}

	if keySetup.lastCreds.Password != "pw" {
		t.Fatalf("expected password %q, got %q", "pw", keySetup.lastCreds.Password)
	}
	if keySetup.lastCreds.Passphrase != "pp" {
		t.Fatalf("expected passphrase %q, got %q", "pp", keySetup.lastCreds.Passphrase)
	}
}

func TestSetupManagedHostKeyLeavesConfigUntouchedWhenIdentityFileUnchanged(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{
		Alias:        "prod-1",
		HostName:     "203.0.113.10",
		User:         "root",
		IdentityFile: "~/.ssh/id_existing",
	}
	passwords := newFakeSecretStore()
	metadata := newFakeMetadataStore()
	keySetup := &fakeKeySetupRunner{
		result: keySetupResult{IdentityFile: "~/.ssh/id_existing"},
	}

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  newFakeSecretStore(),
		metadata:     metadata,
		keySetup:     keySetup,
	}

	if err := svc.SetupManagedHostKey(ctx, "prod-1", nil, nil, nil); err != nil {
		t.Fatalf("setup managed host key: %v", err)
	}

	if keySetup.calls != 1 {
		t.Fatalf("expected exactly one key setup call, got %d", keySetup.calls)
	}
	if managed.hosts["prod-1"].IdentityFile != "~/.ssh/id_existing" {
		t.Fatalf("expected identity file to stay unchanged, got %q", managed.hosts["prod-1"].IdentityFile)
	}
}

func TestAddManagedHostFavoriteRollbackOrderAndJoinedErrors(t *testing.T) {
	t.Parallel()

	t.Run("ensure host failure skips restoreFavorite", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		var ops []string
		record := func(op string) { ops = append(ops, op) }

		ensureErr := errors.New("ensure host failed")
		ppRollbackErr := errors.New("passphrase rollback failed")
		pwRollbackErr := errors.New("password rollback failed")
		hostRollbackErr := errors.New("host rollback failed")

		managed := newFakeManagedHostStore()
		managed.onOp = record
		managed.deleteErr = hostRollbackErr

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.onOp = record
		passwords.deleteErr = pwRollbackErr

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.onOp = record
		passphrases.deleteErr = ppRollbackErr

		metadata := newFakeMetadataStore()
		metadata.onOp = record
		metadata.ensureErr = ensureErr

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     metadata,
		}

		err := svc.AddManagedHost(ctx, AddManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.10",
			Password:   "pw",
			Passphrase: "pp",
			Favorite:   true,
		})
		for _, wantErr := range []error{ensureErr, ppRollbackErr, pwRollbackErr, hostRollbackErr} {
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected error %v to wrap %v", err, wantErr)
			}
		}

		wantOps := []string{
			"host:upsert:prod-1",
			"password:set:prod-1",
			"passphrase:set:prod-1",
			"passphrase:delete:prod-1",
			"password:delete:prod-1",
			"host:delete:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})

	t.Run("set favorite failure restores favorite first", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		var ops []string
		record := func(op string) { ops = append(ops, op) }

		setFavErr := errors.New("set favorite failed")
		favRollbackErr := errors.New("favorite rollback failed")
		ppRollbackErr := errors.New("passphrase rollback failed")
		pwRollbackErr := errors.New("password rollback failed")
		hostRollbackErr := errors.New("host rollback failed")

		managed := newFakeManagedHostStore()
		managed.onOp = record
		managed.deleteErr = hostRollbackErr

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.onOp = record
		passwords.deleteErr = pwRollbackErr

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.onOp = record
		passphrases.deleteErr = ppRollbackErr

		metadata := newFakeMetadataStore()
		metadata.onOp = record
		metadata.updateErr = setFavErr
		metadata.deleteErr = favRollbackErr

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     metadata,
		}

		err := svc.AddManagedHost(ctx, AddManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.10",
			Password:   "pw",
			Passphrase: "pp",
			Favorite:   true,
		})
		for _, wantErr := range []error{setFavErr, favRollbackErr, ppRollbackErr, pwRollbackErr, hostRollbackErr} {
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected error %v to wrap %v", err, wantErr)
			}
		}

		wantOps := []string{
			"host:upsert:prod-1",
			"password:set:prod-1",
			"passphrase:set:prod-1",
			"metadata:setFavorite:prod-1",
			"metadata:delete:prod-1",
			"passphrase:delete:prod-1",
			"password:delete:prod-1",
			"host:delete:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})
}

func TestUpdateManagedHostRollbackOrderUntouchedSecretAndJoinedErrors(t *testing.T) {
	t.Parallel()

	t.Run("untouched password is never read or written on passphrase failure", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		var ops []string
		record := func(op string) { ops = append(ops, op) }

		managed := newFakeManagedHostStore()
		managed.hosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", HostName: "203.0.113.10", User: "root"}
		managed.onOp = record

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.values["prod-1"] = "stored-password"
		passwords.onOp = record

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.values["prod-1"] = "old-pp"
		passphrases.failSetOnce = true
		passphrases.onOp = record

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     newFakeMetadataStore(),
		}

		err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.11",
			User:       "ubuntu",
			Passphrase: "new-pp",
		})
		if err == nil {
			t.Fatal("expected passphrase write error")
		}
		if passwords.getCalls != 0 || passwords.setCalls != 0 || passwords.deleteCalls != 0 {
			t.Fatalf("expected untouched password store to have zero calls, got get=%d set=%d delete=%d", passwords.getCalls, passwords.setCalls, passwords.deleteCalls)
		}

		wantOps := []string{
			"host:upsert:prod-1",
			"passphrase:set:prod-1",
			"passphrase:set:prod-1",
			"host:upsert:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})

	t.Run("touched secrets rollback in LIFO order and join errors", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		var ops []string
		record := func(op string) { ops = append(ops, op) }

		ppWriteErr := errors.New("passphrase write failed")
		ppRollbackErr := errors.New("passphrase rollback failed")
		pwRollbackErr := errors.New("password rollback failed")
		hostRollbackErr := errors.New("host rollback failed")

		managed := newFakeManagedHostStore()
		managed.hosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", HostName: "203.0.113.10"}
		managed.onOp = record
		managed.upsertErrAfter = 1
		managed.upsertErr = hostRollbackErr

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.values["prod-1"] = "old-pw"
		passwords.onOp = record
		passwords.setErrAfter = 1
		passwords.setErr = pwRollbackErr

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.values["prod-1"] = "old-pp"
		passphrases.onOp = record
		passphrases.setErrs = []error{ppWriteErr, ppRollbackErr}

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     newFakeMetadataStore(),
		}

		err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.11",
			Password:   "new-pw",
			Passphrase: "new-pp",
		})
		for _, wantErr := range []error{ppWriteErr, ppRollbackErr, pwRollbackErr, hostRollbackErr} {
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected error %v to wrap %v", err, wantErr)
			}
		}

		wantOps := []string{
			"host:upsert:prod-1",
			"password:set:prod-1",
			"passphrase:set:prod-1",
			"passphrase:set:prod-1",
			"password:set:prod-1",
			"host:upsert:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})
}

func TestDeleteManagedHostMetadataFailureRollbackOrderAndJoinedErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var ops []string
	record := func(op string) { ops = append(ops, op) }

	metaErr := errors.New("delete metadata failed")
	ppRollbackErr := errors.New("passphrase rollback failed")
	pwRollbackErr := errors.New("password rollback failed")
	hostRollbackErr := errors.New("host rollback failed")

	managed := newFakeManagedHostStore()
	managed.hosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", HostName: "203.0.113.10"}
	managed.onOp = record
	managed.upsertErr = hostRollbackErr

	passwords := newFakeSecretStore()
	passwords.name = "password"
	passwords.values["prod-1"] = "pw"
	passwords.onOp = record
	passwords.setErr = pwRollbackErr

	passphrases := newFakeSecretStore()
	passphrases.name = "passphrase"
	passphrases.values["prod-1"] = "pp"
	passphrases.onOp = record
	passphrases.setErr = ppRollbackErr

	metadata := newFakeMetadataStore()
	metadata.onOp = record
	metadata.deleteErr = metaErr

	svc := HostService{
		managedHosts: managed,
		passwords:    passwords,
		passphrases:  passphrases,
		metadata:     metadata,
	}

	err := svc.DeleteManagedHost(ctx, "prod-1")
	for _, wantErr := range []error{metaErr, ppRollbackErr, pwRollbackErr, hostRollbackErr} {
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected error %v to wrap %v", err, wantErr)
		}
	}

	wantOps := []string{
		"host:delete:prod-1",
		"password:delete:prod-1",
		"passphrase:delete:prod-1",
		"metadata:delete:prod-1",
		"passphrase:set:prod-1",
		"password:set:prod-1",
		"host:upsert:prod-1",
	}
	if !slices.Equal(ops, wantOps) {
		t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
	}
}

func TestUpdateSystemHostOverlayRollbackOrderUntouchedSecretAndJoinedErrors(t *testing.T) {
	t.Parallel()

	t.Run("untouched password is never read or written on passphrase failure", func(t *testing.T) {
		t.Parallel()

		var ops []string
		record := func(op string) { ops = append(ops, op) }

		managed := newFakeManagedHostStore()
		managed.hosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", User: "ubuntu", Overlay: true}
		managed.systemHosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", HostName: "203.0.113.10", User: "root", Port: 22}
		managed.onOp = record

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.values["prod-1"] = "stored-password"
		passwords.onOp = record

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.values["prod-1"] = "old-pp"
		passphrases.failSetOnce = true
		passphrases.onOp = record

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     newFakeMetadataStore(),
		}

		err := svc.UpdateSystemHostOverlay(UpdateManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.10",
			User:       "deploy",
			Port:       22,
			Passphrase: "new-pp",
		})
		if err == nil {
			t.Fatal("expected passphrase write error")
		}
		if passwords.getCalls != 0 || passwords.setCalls != 0 || passwords.deleteCalls != 0 {
			t.Fatalf("expected untouched password store to have zero calls, got get=%d set=%d delete=%d", passwords.getCalls, passwords.setCalls, passwords.deleteCalls)
		}

		wantOps := []string{
			"overlay:upsert:prod-1",
			"passphrase:set:prod-1",
			"passphrase:set:prod-1",
			"overlay:upsert:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})

	t.Run("touched secrets and overlay rollback in LIFO order and join errors", func(t *testing.T) {
		t.Parallel()

		var ops []string
		record := func(op string) { ops = append(ops, op) }

		ppWriteErr := errors.New("passphrase write failed")
		ppRollbackErr := errors.New("passphrase rollback failed")
		pwRollbackErr := errors.New("password rollback failed")
		overlayRollbackErr := errors.New("overlay rollback failed")

		managed := newFakeManagedHostStore()
		managed.hosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", User: "ubuntu", Overlay: true}
		managed.systemHosts["prod-1"] = sshconfig.ImportedHost{Alias: "prod-1", HostName: "203.0.113.10", User: "root", Port: 22}
		managed.onOp = record
		managed.upsertErrAfter = 1
		managed.upsertErr = overlayRollbackErr

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.values["prod-1"] = "old-pw"
		passwords.onOp = record
		passwords.setErrAfter = 1
		passwords.setErr = pwRollbackErr

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.values["prod-1"] = "old-pp"
		passphrases.onOp = record
		passphrases.setErrs = []error{ppWriteErr, ppRollbackErr}

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     newFakeMetadataStore(),
		}

		err := svc.UpdateSystemHostOverlay(UpdateManagedHostInput{
			Alias:      "prod-1",
			HostName:   "203.0.113.10",
			User:       "deploy",
			Port:       22,
			Password:   "new-pw",
			Passphrase: "new-pp",
		})
		for _, wantErr := range []error{ppWriteErr, ppRollbackErr, pwRollbackErr, overlayRollbackErr} {
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected error %v to wrap %v", err, wantErr)
			}
		}

		wantOps := []string{
			"overlay:upsert:prod-1",
			"password:set:prod-1",
			"passphrase:set:prod-1",
			"passphrase:set:prod-1",
			"password:set:prod-1",
			"overlay:upsert:prod-1",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})
}

func TestRenameManagedHostMapsFieldsAndPreservesBestEffortRollback(t *testing.T) {
	t.Parallel()

	t.Run("maps host fields and splits forwards", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		managed := newFakeManagedHostStore()
		managed.hosts["old-alias"] = sshconfig.ImportedHost{Alias: "old-alias", HostName: "203.0.113.10"}

		svc := HostService{
			managedHosts: managed,
			passwords:    newFakeSecretStore(),
			passphrases:  newFakeSecretStore(),
			metadata:     newFakeMetadataStore(),
		}

		err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
			Alias:         "old-alias",
			NewAlias:      "new-alias",
			DisplayName:   "New Host",
			HostName:      "203.0.113.20",
			User:          "deploy",
			Port:          2222,
			ProxyJump:     "bastion",
			ProxyCommand:  "ssh -W %h:%p jump",
			ForwardAgent:  "yes",
			LocalForward:  "8080:localhost:80, 9090:localhost:90",
			RemoteForward: "3000:localhost:3000",
			IdentityFile:  "~/.ssh/id_deploy",
		})
		if err != nil {
			t.Fatalf("rename managed host: %v", err)
		}

		if _, ok, _ := managed.Get("old-alias"); ok {
			t.Fatal("expected old alias to be removed")
		}
		got, ok, _ := managed.Get("new-alias")
		if !ok {
			t.Fatal("expected new alias to exist")
		}
		if got.DisplayName != "New Host" || got.HostName != "203.0.113.20" || got.User != "deploy" || got.Port != 2222 ||
			got.ProxyJump != "bastion" || got.ProxyCommand != "ssh -W %h:%p jump" || got.ForwardAgent != "yes" ||
			got.IdentityFile != "~/.ssh/id_deploy" {
			t.Fatalf("unexpected renamed host fields: %+v", got)
		}
		if !slices.Equal(got.LocalForward, []string{"8080:localhost:80", "9090:localhost:90"}) {
			t.Fatalf("unexpected LocalForward: %v", got.LocalForward)
		}
		if !slices.Equal(got.RemoteForward, []string{"3000:localhost:3000"}) {
			t.Fatalf("unexpected RemoteForward: %v", got.RemoteForward)
		}
	})

	t.Run("restores SSH config before secrets and ignores rollback errors", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		var ops []string
		record := func(op string) { ops = append(ops, op) }

		renameErr := errors.New("rename metadata failed")
		rollbackErr := errors.New("rollback failed")

		managed := newFakeManagedHostStore()
		managed.hosts["old-alias"] = sshconfig.ImportedHost{Alias: "old-alias", HostName: "203.0.113.10"}
		managed.onOp = record
		managed.deleteErrAfter = 1
		managed.deleteErr = rollbackErr

		passwords := newFakeSecretStore()
		passwords.name = "password"
		passwords.values["old-alias"] = "pw"
		passwords.onOp = record

		passphrases := newFakeSecretStore()
		passphrases.name = "passphrase"
		passphrases.values["old-alias"] = "pp"
		passphrases.onOp = record

		metadata := newFakeMetadataStore()
		metadata.renameErr = renameErr

		svc := HostService{
			managedHosts: managed,
			passwords:    passwords,
			passphrases:  passphrases,
			metadata:     metadata,
		}

		err := svc.UpdateManagedHost(ctx, UpdateManagedHostInput{
			Alias:    "old-alias",
			NewAlias: "new-alias",
			HostName: "203.0.113.20",
		})
		if !errors.Is(err, renameErr) {
			t.Fatalf("expected rename error %v, got %v", renameErr, err)
		}
		if errors.Is(err, rollbackErr) {
			t.Fatalf("expected rename best-effort rollback to ignore rollback error, got %v", err)
		}

		wantOps := []string{
			"host:upsert:new-alias",
			"host:delete:old-alias",
			"password:set:new-alias",
			"password:delete:old-alias",
			"passphrase:set:new-alias",
			"passphrase:delete:old-alias",
			"host:delete:new-alias",
			"host:upsert:old-alias",
			"password:set:old-alias",
			"password:delete:new-alias",
			"passphrase:set:old-alias",
			"passphrase:delete:new-alias",
		}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("unexpected operation order:\ngot:  %v\nwant: %v", ops, wantOps)
		}
	})
}

func testPaths(t *testing.T) config.Paths {
	t.Helper()

	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	sshDir := filepath.Join(root, ".ssh")

	return config.Paths{
		AppDir:            appDir,
		DatabasePath:      filepath.Join(appDir, "vpsm.db"),
		SSHConfigPath:     filepath.Join(sshDir, "config"),
		ManagedConfigPath: filepath.Join(sshDir, "vpsm.conf"),
	}
}

type fakeManagedHostStore struct {
	hosts          map[string]sshconfig.ImportedHost
	systemHosts    map[string]sshconfig.ImportedHost
	conflicts      map[string]bool
	upsertErr      error
	upsertErrAfter int
	upsertCalls    int
	deleteErr      error
	deleteErrAfter int
	deleteCalls    int
	onOp           func(string)
}

func newFakeManagedHostStore() *fakeManagedHostStore {
	return &fakeManagedHostStore{
		hosts:       make(map[string]sshconfig.ImportedHost),
		systemHosts: make(map[string]sshconfig.ImportedHost),
		conflicts:   make(map[string]bool),
	}
}

func (s *fakeManagedHostStore) Get(alias string) (sshconfig.ImportedHost, bool, error) {
	host, ok := s.hosts[alias]
	return host, ok, nil
}

func (s *fakeManagedHostStore) LookupSystemBase(alias string) (sshconfig.ImportedHost, bool, error) {
	host, ok := s.systemHosts[alias]
	return host, ok, nil
}

func (s *fakeManagedHostStore) Upsert(host sshconfig.ImportedHost) error {
	if s.onOp != nil {
		s.onOp("host:upsert:" + host.Alias)
	}
	s.upsertCalls++
	if s.upsertErr != nil && s.upsertCalls > s.upsertErrAfter {
		return s.upsertErr
	}
	s.hosts[host.Alias] = host
	return nil
}

func (s *fakeManagedHostStore) UpsertOverlay(host sshconfig.ImportedHost) error {
	if s.onOp != nil {
		s.onOp("overlay:upsert:" + host.Alias)
	}
	s.upsertCalls++
	if s.upsertErr != nil && s.upsertCalls > s.upsertErrAfter {
		return s.upsertErr
	}
	host.Overlay = true
	s.hosts[host.Alias] = host
	return nil
}

func (s *fakeManagedHostStore) Delete(alias string) error {
	if s.onOp != nil {
		s.onOp("host:delete:" + alias)
	}
	s.deleteCalls++
	if s.deleteErr != nil && s.deleteCalls > s.deleteErrAfter {
		return s.deleteErr
	}
	delete(s.hosts, alias)
	return nil
}

func (s *fakeManagedHostStore) HasAliasConflict(alias string) (bool, error) {
	return s.conflicts[alias], nil
}

type fakeSecretStore struct {
	name           string
	values         map[string]string
	failSetOnce    bool
	failDeleteOnce bool
	setErr         error
	setErrAfter    int
	setErrs        []error
	deleteErr      error
	deleteErrAfter int
	getCalls       int
	setCalls       int
	deleteCalls    int
	onOp           func(string)
}

func newFakeSecretStore() *fakeSecretStore {
	return &fakeSecretStore{values: make(map[string]string)}
}

func (s *fakeSecretStore) GetIfExists(alias string) (string, bool, error) {
	s.getCalls++
	value, ok := s.values[alias]
	return value, ok, nil
}

func (s *fakeSecretStore) Set(alias, value string) error {
	if s.onOp != nil {
		s.onOp(s.name + ":set:" + alias)
	}
	s.setCalls++
	if len(s.setErrs) > 0 {
		err := s.setErrs[0]
		s.setErrs = s.setErrs[1:]
		if err != nil {
			return err
		}
	}
	if s.failSetOnce {
		s.failSetOnce = false
		return errors.New("set secret failed")
	}
	if s.setErr != nil && s.setCalls > s.setErrAfter {
		return s.setErr
	}
	s.values[alias] = value
	return nil
}

func (s *fakeSecretStore) Delete(alias string) error {
	if s.onOp != nil {
		s.onOp(s.name + ":delete:" + alias)
	}
	s.deleteCalls++
	if s.failDeleteOnce {
		s.failDeleteOnce = false
		return errors.New("delete secret failed")
	}
	if s.deleteErr != nil && s.deleteCalls > s.deleteErrAfter {
		return s.deleteErr
	}
	delete(s.values, alias)
	return nil
}

type fakeMetadataStore struct {
	hosts     map[string]model.Host
	ensureErr error
	updateErr error
	deleteErr error
	renameErr error
	onOp      func(string)
}

func newFakeMetadataStore() *fakeMetadataStore {
	return &fakeMetadataStore{hosts: make(map[string]model.Host)}
}

func (s *fakeMetadataStore) GetHost(ctx context.Context, alias string) (model.Host, error) {
	host, ok := s.hosts[alias]
	if !ok {
		return model.Host{}, sql.ErrNoRows
	}
	return host, nil
}

func (s *fakeMetadataStore) EnsureHost(ctx context.Context, alias string) error {
	if s.ensureErr != nil {
		return s.ensureErr
	}
	if _, ok := s.hosts[alias]; !ok {
		s.hosts[alias] = model.Host{Alias: alias}
	}
	return nil
}

func (s *fakeMetadataStore) SetFavorite(ctx context.Context, alias string, favorite bool) (model.Host, error) {
	if s.onOp != nil {
		s.onOp("metadata:setFavorite:" + alias)
	}
	if s.updateErr != nil {
		return model.Host{}, s.updateErr
	}
	host, ok := s.hosts[alias]
	if !ok {
		return model.Host{}, sql.ErrNoRows
	}
	host.Favorite = favorite
	s.hosts[alias] = host
	return host, nil
}

func (s *fakeMetadataStore) DeleteMetadata(ctx context.Context, alias string) error {
	if s.onOp != nil {
		s.onOp("metadata:delete:" + alias)
	}
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.hosts, alias)
	return nil
}

func (s *fakeMetadataStore) RenameHost(ctx context.Context, oldAlias, newAlias string) error {
	if s.renameErr != nil {
		return s.renameErr
	}
	host, ok := s.hosts[oldAlias]
	if !ok {
		return nil // no-op when row does not exist
	}
	host.Alias = newAlias
	s.hosts[newAlias] = host
	delete(s.hosts, oldAlias)
	return nil
}

type fakeKeySetupRunner struct {
	result    keySetupResult
	err       error
	calls     int
	lastAlias string
	lastCreds sshutil.AuthCredentials
}

func (s *fakeKeySetupRunner) Setup(ctx context.Context, host model.Host, creds sshutil.AuthCredentials, stdin io.Reader, stdout, stderr io.Writer) (keySetupResult, error) {
	s.calls++
	s.lastAlias = host.Alias
	s.lastCreds = creds
	if s.err != nil {
		return keySetupResult{}, s.err
	}
	return s.result, nil
}
