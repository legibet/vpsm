package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"vpsm/internal/filexfer"
)

type stubFileBrowserRemote struct {
	mkdirPath string
	renameOld string
	renameNew string
	transfers chan filexfer.TransferOptions
}

func (s *stubFileBrowserRemote) ReadDir(ctx context.Context, dirPath string, showHidden bool) ([]filexfer.Entry, error) {
	return nil, nil
}

func (s *stubFileBrowserRemote) Exists(fullPath string) (bool, error) {
	return false, nil
}

func (s *stubFileBrowserRemote) Mkdir(fullPath string) error {
	s.mkdirPath = fullPath
	return nil
}

func (s *stubFileBrowserRemote) Rename(oldPath, newPath string) error {
	s.renameOld = oldPath
	s.renameNew = newPath
	return nil
}

func (s *stubFileBrowserRemote) Remove(fullPath string) error {
	return nil
}

func (s *stubFileBrowserRemote) PlanUpload(ctx context.Context, localPath, remotePath string) (*filexfer.TransferPlan, error) {
	return &filexfer.TransferPlan{Upload: true}, nil
}

func (s *stubFileBrowserRemote) PlanDownload(ctx context.Context, remotePath, localPath string) (*filexfer.TransferPlan, error) {
	return &filexfer.TransferPlan{}, nil
}

func (s *stubFileBrowserRemote) Transfer(ctx context.Context, plan *filexfer.TransferPlan, opts filexfer.TransferOptions, progress func(filexfer.TransferProgress)) error {
	s.transfers <- opts
	return nil
}

func TestPaneLoadErrorKeepsCurrentDirectoryUnchanged(t *testing.T) {
	t.Parallel()

	m := fileBrowserModel{
		styles:     newStyles(),
		statusType: statusInfo,
		localPane:  newFilePane(browserSideLocal, "/tmp/project"),
	}
	m.localPane.entries = []filexfer.Entry{
		{Name: "..", Path: "/tmp", IsDir: true, IsParent: true},
		{Name: "logs", Path: "/tmp/project/logs", IsDir: true},
	}

	updated, _ := m.Update(paneLoadedMsg{
		side: browserSideLocal,
		dir:  "/tmp",
		err:  errors.New("permission denied"),
	})
	got := updated.(fileBrowserModel)

	if got.localPane.cwd != "/tmp/project" {
		t.Fatalf("expected cwd to stay unchanged, got %q", got.localPane.cwd)
	}
	if len(got.localPane.entries) != 2 || got.localPane.entries[1].Name != "logs" {
		t.Fatalf("expected entries to stay unchanged, got %#v", got.localPane.entries)
	}
	if got.localPane.errText != "" {
		t.Fatalf("expected pane error text to stay empty when entries already exist, got %q", got.localPane.errText)
	}
	if got.statusType != statusError {
		t.Fatalf("expected status error, got %v", got.statusType)
	}
}

func TestPaneLoadErrorWithoutEntriesShowsPaneError(t *testing.T) {
	t.Parallel()

	m := fileBrowserModel{
		styles:    newStyles(),
		localPane: newFilePane(browserSideLocal, "/tmp/project"),
	}

	updated, _ := m.Update(paneLoadedMsg{
		side: browserSideLocal,
		dir:  "/tmp/project",
		err:  errors.New("permission denied"),
	})
	got := updated.(fileBrowserModel)

	if got.localPane.errText != "permission denied" {
		t.Fatalf("expected pane error text to be shown, got %q", got.localPane.errText)
	}
	if got.localPane.cwd != "/tmp/project" {
		t.Fatalf("expected cwd to stay unchanged, got %q", got.localPane.cwd)
	}
}

func TestPaneLoadSuccessClearsRefreshStatus(t *testing.T) {
	t.Parallel()

	m := fileBrowserModel{
		styles:     newStyles(),
		status:     "Refreshing directories...",
		statusType: statusInfo,
		localPane:  newFilePane(browserSideLocal, "/tmp/project"),
	}

	updated, _ := m.Update(paneLoadedMsg{
		side: browserSideLocal,
		dir:  "/tmp/project",
		entries: []filexfer.Entry{
			{Name: "logs", Path: "/tmp/project/logs", IsDir: true},
		},
	})
	got := updated.(fileBrowserModel)

	if got.status != "" {
		t.Fatalf("expected refresh status to clear, got %q", got.status)
	}
	if got.statusType != statusInfo {
		t.Fatalf("expected status type to stay info, got %v", got.statusType)
	}
}

func TestPromptRenameUsesOriginalRemotePath(t *testing.T) {
	t.Parallel()

	remote := &stubFileBrowserRemote{}
	m := fileBrowserModel{
		styles: newStyles(),
		mode:   fileBrowserModePrompt,
		remote: remote,
	}
	m.prompt = promptState{
		kind: promptKindRename,
		side: browserSideRemote,
		source: filexfer.Entry{
			Name:  "logs",
			Path:  "/srv/project/logs",
			IsDir: true,
		},
		input: newTextInput("", 36),
	}
	m.prompt.input.SetValue("logs-archived")

	updated, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	got := updated.(fileBrowserModel)

	if got.mode != fileBrowserModeBrowse {
		t.Fatalf("expected mode %v, got %v", fileBrowserModeBrowse, got.mode)
	}
	if cmd == nil {
		t.Fatal("expected rename command")
	}

	msg := cmd()
	result, ok := msg.(opResultMsg)
	if !ok {
		t.Fatalf("expected opResultMsg, got %T", msg)
	}
	if result.err != nil {
		t.Fatalf("expected rename success, got %v", result.err)
	}
	if remote.renameOld != "/srv/project/logs" {
		t.Fatalf("expected old path preserved, got %q", remote.renameOld)
	}
	if remote.renameNew != "/srv/project/logs-archived" {
		t.Fatalf("expected new path in same directory, got %q", remote.renameNew)
	}
}

func testFileBrowserModel() fileBrowserModel {
	m := fileBrowserModel{
		styles:     newStyles(),
		width:      120,
		height:     24,
		active:     browserSideLocal,
		mode:       fileBrowserModeBrowse,
		localPane:  newFilePane(browserSideLocal, "/tmp/project"),
		remotePane: newFilePane(browserSideRemote, "/srv/project"),
	}
	m.localPane.setEntries([]filexfer.Entry{
		filexfer.ParentEntry("/tmp"),
		{Name: "alpha.txt", Path: "/tmp/project/alpha.txt"},
		{Name: "beta.log", Path: "/tmp/project/beta.log"},
		{Name: "logs", Path: "/tmp/project/logs", IsDir: true},
	}, "")
	return m
}

func TestBrowseSlashEntersSearchMode(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()

	updated, _ := m.Update(tea.KeyPressMsg{Text: "/", Code: '/'})
	got := updated.(fileBrowserModel)

	if got.mode != fileBrowserModeSearch {
		t.Fatalf("expected mode %v, got %v", fileBrowserModeSearch, got.mode)
	}
	if got.search.side != browserSideLocal {
		t.Fatalf("expected search side %v, got %v", browserSideLocal, got.search.side)
	}
}

func TestSearchFiltersCurrentPaneEntries(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()

	updated, _ := m.Update(tea.KeyPressMsg{Text: "/", Code: '/'})
	result := updated.(fileBrowserModel)
	updated, _ = result.Update(tea.KeyPressMsg{Text: "o", Code: 'o'})
	result = updated.(fileBrowserModel)
	updated, _ = result.Update(tea.KeyPressMsg{Text: "g", Code: 'g'})
	result = updated.(fileBrowserModel)
	updated, _ = result.Update(tea.KeyPressMsg{Text: "s", Code: 's'})
	result = updated.(fileBrowserModel)

	if result.localPane.query != "ogs" {
		t.Fatalf("expected query %q, got %q", "ogs", result.localPane.query)
	}
	if len(result.localPane.entries) != 1 {
		t.Fatalf("expected one filtered match, got %d entries", len(result.localPane.entries))
	}
	if result.localPane.entries[0].Name != "logs" {
		t.Fatalf("expected logs to match current directory filter, got %#v", result.localPane.entries)
	}
	if len(result.remotePane.entries) != 0 {
		t.Fatalf("expected remote pane to stay unchanged, got %d entries", len(result.remotePane.entries))
	}
}

func TestSearchPasteFiltersCurrentPaneEntries(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()

	updated, _ := m.Update(tea.KeyPressMsg{Text: "/", Code: '/'})
	result := updated.(fileBrowserModel)
	updated, _ = result.Update(tea.PasteMsg{Content: "ogs"})
	result = updated.(fileBrowserModel)

	if result.localPane.query != "ogs" {
		t.Fatalf("expected pasted query %q, got %q", "ogs", result.localPane.query)
	}
	if len(result.localPane.entries) != 1 {
		t.Fatalf("expected one filtered match after paste, got %d entries", len(result.localPane.entries))
	}
	if result.localPane.entries[0].Name != "logs" {
		t.Fatalf("expected logs after pasted filter, got %#v", result.localPane.entries)
	}
}

func TestSearchEnterClearsFilterAndSelectsMatchedEntry(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	m.localPane.cursor = 1
	m.mode = fileBrowserModeSearch
	m.search = searchState{
		side:        browserSideLocal,
		initialName: "alpha.txt",
		input:       newTextInput("filter current directory", 36),
	}
	m.search.input.SetValue("beta")
	m.localPane.setQuery("beta")

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	got := updated.(fileBrowserModel)

	if got.mode != fileBrowserModeBrowse {
		t.Fatalf("expected mode %v, got %v", fileBrowserModeBrowse, got.mode)
	}
	if got.localPane.query != "" {
		t.Fatalf("expected query cleared after enter, got %q", got.localPane.query)
	}
	if len(got.localPane.entries) != len(got.localPane.allEntries) {
		t.Fatalf("expected full directory restored after enter, got %d of %d entries", len(got.localPane.entries), len(got.localPane.allEntries))
	}
	entry, ok := got.localPane.currentEntry()
	if !ok {
		t.Fatal("expected selected entry after enter")
	}
	if entry.Name != "beta.log" {
		t.Fatalf("expected beta.log selected after enter, got %q", entry.Name)
	}
}

func TestSearchEnterWithoutMatchRestoresInitialSelection(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	m.localPane.cursor = 2
	m.mode = fileBrowserModeSearch
	m.search = searchState{
		side:        browserSideLocal,
		initialName: "beta.log",
		input:       newTextInput("filter current directory", 36),
	}
	m.search.input.SetValue("missing")
	m.localPane.setQuery("missing")

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	got := updated.(fileBrowserModel)

	entry, ok := got.localPane.currentEntry()
	if !ok {
		t.Fatal("expected selected entry after enter without match")
	}
	if entry.Name != "beta.log" {
		t.Fatalf("expected beta.log restored after enter without match, got %q", entry.Name)
	}
}

func TestSearchEscClearsFilterAndRestoresInitialSelection(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	m.localPane.cursor = 1
	m.mode = fileBrowserModeSearch
	m.search = searchState{
		side:        browserSideLocal,
		initialName: "alpha.txt",
		input:       newTextInput("filter current directory", 36),
	}
	m.search.input.SetValue("beta")
	m.localPane.setQuery("beta")

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	got := updated.(fileBrowserModel)

	if got.mode != fileBrowserModeBrowse {
		t.Fatalf("expected mode %v, got %v", fileBrowserModeBrowse, got.mode)
	}
	if got.localPane.query != "" {
		t.Fatalf("expected query cleared after esc, got %q", got.localPane.query)
	}
	if len(got.localPane.entries) != len(got.localPane.allEntries) {
		t.Fatalf("expected full directory restored after esc, got %d of %d entries", len(got.localPane.entries), len(got.localPane.allEntries))
	}
	entry, ok := got.localPane.currentEntry()
	if !ok {
		t.Fatal("expected selected entry after esc")
	}
	if entry.Name != "alpha.txt" {
		t.Fatalf("expected alpha.txt restored after esc, got %q", entry.Name)
	}
}

func TestSearchEmptyStateMentionsFilter(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	m.localPane.setQuery("missing")

	rendered := m.renderFilePane(m.localPane, 56, 16)
	if !strings.Contains(rendered, "No files match the current filter.") {
		t.Fatalf("expected filter empty state, got %q", rendered)
	}
}

func scannedModel(remote *stubFileBrowserRemote, exists bool, plan *filexfer.TransferPlan) fileBrowserModel {
	m := testFileBrowserModel()
	m.ctx = context.Background()
	m.remote = remote
	m.mode = fileBrowserModeScan
	m.scanCancel = func() {}

	updated, _ := m.Update(transferScannedMsg{
		ctx:        context.Background(),
		side:       browserSideRemote,
		source:     filexfer.Entry{Name: "app", Path: "/tmp/project/app", IsDir: true},
		targetPath: "/srv/project/app",
		exists:     exists,
		plan:       plan,
	})
	return updated.(fileBrowserModel)
}

func TestTransferScanWithoutChoicesStartsImmediately(t *testing.T) {
	t.Parallel()

	remote := &stubFileBrowserRemote{transfers: make(chan filexfer.TransferOptions, 1)}
	got := scannedModel(remote, false, &filexfer.TransferPlan{Upload: true})

	if got.mode != fileBrowserModeTransfer {
		t.Fatalf("expected transfer to start, got mode %v", got.mode)
	}
	if opts := <-remote.transfers; opts != (filexfer.TransferOptions{}) {
		t.Fatalf("expected default options, got %#v", opts)
	}
}

func TestTransferDialogShowsForExistingTarget(t *testing.T) {
	t.Parallel()

	got := scannedModel(&stubFileBrowserRemote{}, true, &filexfer.TransferPlan{Upload: true})

	if got.mode != fileBrowserModeTransferDialog {
		t.Fatalf("expected transfer dialog, got mode %v", got.mode)
	}
	if !strings.Contains(got.renderTransferDialog(80), "already exists") {
		t.Fatal("expected overwrite notice in dialog")
	}
}

func TestTransferDialogChoicesSetOptions(t *testing.T) {
	t.Parallel()

	remote := &stubFileBrowserRemote{transfers: make(chan filexfer.TransferOptions, 1)}
	m := scannedModel(remote, false, &filexfer.TransferPlan{Upload: true, ExcludedDirs: []string{"node_modules"}})

	if got := len(m.dialog.choices()); got != 1 {
		t.Fatalf("expected only the excluded dirs choice, got %d", got)
	}

	// Including excluded dirs reveals the symlink choice, since they were not scanned.
	keys := []tea.KeyPressMsg{
		{Code: tea.KeySpace},
		{Code: tea.KeyDown},
		{Code: tea.KeySpace},
		{Code: tea.KeyEnter},
	}
	for _, key := range keys {
		updated, _ := m.Update(key)
		m = updated.(fileBrowserModel)
	}

	if m.mode != fileBrowserModeTransfer {
		t.Fatalf("expected transfer to start, got mode %v", m.mode)
	}
	want := filexfer.TransferOptions{IncludeExcludedDirs: true, SkipSymlinks: true}
	if opts := <-remote.transfers; opts != want {
		t.Fatalf("expected %#v, got %#v", want, opts)
	}
}

func TestCanceledScanResultIsDropped(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	m.ctx = context.Background()
	m.remote = &stubFileBrowserRemote{}
	m.localPane.cursor = 1
	updated, cmd := m.prepareTransfer()
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModeScan {
		t.Fatalf("expected scan mode, got %v", m.mode)
	}

	updated, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModeBrowse {
		t.Fatalf("expected browse mode after cancel, got %v", m.mode)
	}

	// The scan finishes after the cancel; its result must not start a transfer.
	updated, _ = m.Update(cmd())
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModeBrowse || m.transfer != nil {
		t.Fatalf("expected stale scan result to be dropped, got mode %v", m.mode)
	}
}

func TestPromptMkdirPasteAndSubmit(t *testing.T) {
	t.Parallel()

	remote := &stubFileBrowserRemote{}
	m := testFileBrowserModel()
	m.active = browserSideRemote
	m.remote = remote

	updated, _ := m.Update(tea.KeyPressMsg{Text: "a", Code: 'a'})
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModePrompt || m.prompt.kind != promptKindMkdir {
		t.Fatalf("expected mkdir prompt mode, got mode %v kind %v", m.mode, m.prompt.kind)
	}

	updated, _ = m.Update(tea.PasteMsg{Content: "release-2026"})
	m = updated.(fileBrowserModel)
	if got := m.prompt.input.Value(); got != "release-2026" {
		t.Fatalf("expected pasted mkdir name %q, got %q", "release-2026", got)
	}

	updated, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModeBrowse {
		t.Fatalf("expected browse mode after submit, got %v", m.mode)
	}
	if cmd == nil {
		t.Fatal("expected mkdir command")
	}

	result, ok := cmd().(opResultMsg)
	if !ok {
		t.Fatalf("expected opResultMsg, got %T", result)
	}
	if result.err != nil {
		t.Fatalf("expected mkdir success, got %v", result.err)
	}
	if remote.mkdirPath != "/srv/project/release-2026" {
		t.Fatalf("expected mkdir path %q, got %q", "/srv/project/release-2026", remote.mkdirPath)
	}
}

func TestPromptRenamePasteAndSubmit(t *testing.T) {
	t.Parallel()

	remote := &stubFileBrowserRemote{}
	m := testFileBrowserModel()
	m.active = browserSideRemote
	m.remote = remote
	m.remotePane.setEntries([]filexfer.Entry{
		filexfer.ParentEntry("/srv"),
		{Name: "logs", Path: "/srv/project/logs", IsDir: true},
	}, "logs")

	updated, _ := m.Update(tea.KeyPressMsg{Text: "r", Code: 'r'})
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModePrompt || m.prompt.kind != promptKindRename {
		t.Fatalf("expected rename prompt mode, got mode %v kind %v", m.mode, m.prompt.kind)
	}

	updated, _ = m.Update(tea.PasteMsg{Content: "-backup"})
	m = updated.(fileBrowserModel)
	if got := m.prompt.input.Value(); got != "logs-backup" {
		t.Fatalf("expected pasted rename value %q, got %q", "logs-backup", got)
	}

	updated, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(fileBrowserModel)
	if m.mode != fileBrowserModeBrowse {
		t.Fatalf("expected browse mode after submit, got %v", m.mode)
	}
	if cmd == nil {
		t.Fatal("expected rename command")
	}

	result, ok := cmd().(opResultMsg)
	if !ok {
		t.Fatalf("expected opResultMsg, got %T", result)
	}
	if result.err != nil {
		t.Fatalf("expected rename success, got %v", result.err)
	}
	if remote.renameOld != "/srv/project/logs" {
		t.Fatalf("expected old path %q, got %q", "/srv/project/logs", remote.renameOld)
	}
	if remote.renameNew != "/srv/project/logs-backup" {
		t.Fatalf("expected new path %q, got %q", "/srv/project/logs-backup", remote.renameNew)
	}
}

func TestTruncatePath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		width int
		want  string
	}{
		{name: "zero width", value: "alpha.txt", width: 0, want: ""},
		{name: "negative width", value: "alpha.txt", width: -2, want: ""},
		{name: "width one truncates ascii", value: "alpha.txt", width: 1, want: "…"},
		{name: "width one fits single ascii", value: "a", width: 1, want: "a"},
		{name: "width one truncates wide cjk", value: "日", width: 1, want: "…"},
		{name: "ascii fits exactly", value: "alpha", width: 5, want: "alpha"},
		{name: "ascii truncates", value: "alpha.txt", width: 6, want: "alpha…"},
		{name: "cjk fits exactly", value: "日本語", width: 6, want: "日本語"},
		{name: "cjk odd width", value: "日本語テスト", width: 5, want: "日本…"},
		{name: "cjk even width stops before wide rune", value: "日本語テスト", width: 4, want: "日…"},
		{name: "cjk width two", value: "日本語", width: 2, want: "…"},
		{name: "emoji odd width", value: "📁🚀🔥📦", width: 5, want: "📁🚀…"},
		{name: "emoji even width stops before wide rune", value: "📁🚀🔥📦", width: 4, want: "📁…"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := truncatePath(tc.value, tc.width)
			if got != tc.want {
				t.Fatalf("truncatePath(%q, %d) = %q, want %q", tc.value, tc.width, got, tc.want)
			}
			if tc.width > 0 && lipgloss.Width(got) > tc.width {
				t.Fatalf("truncatePath(%q, %d) width %d exceeds %d", tc.value, tc.width, lipgloss.Width(got), tc.width)
			}
		})
	}
}

func TestRenderFileEntryRespectsDisplayWidthForWideNames(t *testing.T) {
	t.Parallel()

	m := testFileBrowserModel()
	const width = 24

	entries := []filexfer.Entry{
		{Name: "日本語の長いファイル名.txt", Path: "/tmp/project/日本語の長いファイル名.txt", Size: 2048},
		{Name: "📁🚀🔥📦🎉✨.log", Path: "/tmp/project/📁🚀🔥📦🎉✨.log", Size: 512},
	}

	for _, entry := range entries {
		rendered := m.renderFileEntry(m.localPane, entry, width)
		if got := lipgloss.Width(rendered); got > width {
			t.Fatalf("renderFileEntry(%q, %d) rendered width %d exceeds %d: %q", entry.Name, width, got, width, rendered)
		}
	}
}
