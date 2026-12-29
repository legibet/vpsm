package filexfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPlanUploadRecursiveDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "top.txt"), "abc")
	writeFile(t, filepath.Join(root, "logs", "app.log"), "12345")

	plan, err := (&RemoteFS{}).PlanUpload(context.Background(), root, "/remote/app")
	if err != nil {
		t.Fatalf("plan upload: %v", err)
	}

	want := []string{
		"/remote/app",
		"/remote/app/logs",
		"/remote/app/logs/app.log",
		"/remote/app/top.txt",
	}
	if got := planDsts(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected upload plan paths: got %#v want %#v", got, want)
	}
}

func TestPlanUploadSkipsExcludedDirs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "main.py"), "print()")
	writeFile(t, filepath.Join(root, ".venv", "pyvenv.cfg"), "home = /usr/bin")
	writeFile(t, filepath.Join(root, "web", "node_modules", "pkg", "index.js"), "")
	writeFile(t, filepath.Join(root, "web", "app.js"), "")

	plan, err := (&RemoteFS{}).PlanUpload(context.Background(), root, "/remote/app")
	if err != nil {
		t.Fatalf("plan upload: %v", err)
	}

	want := []string{
		"/remote/app",
		"/remote/app/main.py",
		"/remote/app/web",
		"/remote/app/web/app.js",
	}
	if got := planDsts(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected upload plan paths: got %#v want %#v", got, want)
	}
	if want := []string{".venv", "node_modules"}; !reflect.DeepEqual(plan.ExcludedDirs, want) {
		t.Fatalf("unexpected excluded dirs: got %#v want %#v", plan.ExcludedDirs, want)
	}
}

func TestPlanUploadKeepsSelectedExcludedDir(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "node_modules")
	writeFile(t, filepath.Join(root, "pkg", "index.js"), "")

	plan, err := (&RemoteFS{}).PlanUpload(context.Background(), root, "/remote/node_modules")
	if err != nil {
		t.Fatalf("plan upload: %v", err)
	}
	if len(plan.ExcludedDirs) != 0 {
		t.Fatalf("expected selected directory to be scanned, got excluded %#v", plan.ExcludedDirs)
	}
	if got := len(plan.items); got != 3 {
		t.Fatalf("expected 3 items, got %d", got)
	}
}

func TestScanDownloadRecordsSymlinksAndPrunesExcludedDirs(t *testing.T) {
	t.Parallel()

	now := time.Unix(1700000000, 0)
	tree := map[string][]Entry{
		"/remote/app": {
			{Name: "current", Mode: os.ModeSymlink},
			{Name: "node_modules", IsDir: true, Mode: os.ModeDir | 0o755},
			{Name: "top.txt", Mode: 0o644, Size: 3, ModTime: now},
		},
		"/remote/app/node_modules": {
			{Name: ".bin", IsDir: true, Mode: os.ModeDir | 0o755},
		},
		"/remote/app/node_modules/.bin": {
			{Name: "tsc", Mode: os.ModeSymlink},
		},
	}
	s, reads := fakeRemoteScanner(tree, map[string]string{
		"/remote/app/current":               "releases/42",
		"/remote/app/node_modules/.bin/tsc": "../typescript/bin/tsc",
	})

	plan, err := s.scan(context.Background(), false, "/remote/app", "/local/app")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	if plan.Symlinks != 1 {
		t.Fatalf("expected 1 symlink outside excluded dirs, got %d", plan.Symlinks)
	}
	if !reflect.DeepEqual(plan.ExcludedDirs, []string{"node_modules"}) {
		t.Fatalf("unexpected excluded dirs: %#v", plan.ExcludedDirs)
	}
	if *reads != 1 {
		t.Fatalf("expected excluded dir to stay unread, got %d reads", *reads)
	}
	link := plan.items[1]
	if link.kind != itemSymlink || link.linkTarget != filepath.FromSlash("releases/42") || link.dst != filepath.Join("/local/app", "current") {
		t.Fatalf("unexpected symlink item: %#v", link)
	}

	if err := plan.includeExcluded(context.Background()); err != nil {
		t.Fatalf("include excluded: %v", err)
	}
	want := []string{
		"/local/app",
		filepath.Join("/local/app", "current"),
		filepath.Join("/local/app", "top.txt"),
		filepath.Join("/local/app", "node_modules"),
		filepath.Join("/local/app", "node_modules", ".bin"),
		filepath.Join("/local/app", "node_modules", ".bin", "tsc"),
	}
	if got := planDsts(plan); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected expanded plan paths: got %#v want %#v", got, want)
	}
}

func TestScanHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s, reads := fakeRemoteScanner(map[string][]Entry{}, nil)
	_, err := s.scan(ctx, false, "/remote/app", "/local/app")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}
	if *reads != 0 {
		t.Fatalf("expected no remote reads after cancellation, got %d", *reads)
	}
}

// fakeRemoteScanner serves a remote tree from memory. Every listed path is a
// directory; the root is always a directory.
func fakeRemoteScanner(tree map[string][]Entry, links map[string]string) (scanner, *int) {
	reads := 0
	return scanner{
		stat: func(p string) (Entry, error) {
			return Entry{Name: path.Base(p), Path: p, IsDir: true, Mode: os.ModeDir | 0o755}, nil
		},
		readDir: func(_ context.Context, dir string) ([]Entry, error) {
			reads++
			return tree[dir], nil
		},
		readLink: func(p string) (string, error) {
			return filepath.FromSlash(links[p]), nil
		},
		srcJoin: path.Join,
		dstJoin: filepath.Join,
	}, &reads
}

func planDsts(plan *TransferPlan) []string {
	dsts := make([]string, 0, len(plan.items))
	for _, item := range plan.items {
		dsts = append(dsts, item.dst)
	}
	return dsts
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(name), err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestCopyFileAtomicallySuccess(t *testing.T) {
	t.Parallel()

	modTime := time.Unix(1700000123, 0)
	item := transferItem{
		kind:    itemFile,
		src:     "/src/app.bin",
		dst:     "/dst/sub/app.bin",
		size:    5,
		mode:    0o755,
		modTime: modTime,
	}

	var calls []string
	var gotMode os.FileMode
	var gotAtime, gotMtime time.Time
	var replacedSrc, replacedDst string
	var progress []TransferProgress

	source := &fakeReadCloser{
		Reader:  bytes.NewReader([]byte("hello")),
		onClose: func() { calls = append(calls, "closeSource") },
	}
	target := &fakeWriteCloser{
		onClose: func() { calls = append(calls, "closeTarget") },
	}

	ops := atomicCopyOps{
		dstLabel: "remote",
		mkdirParent: func(dst string) error {
			calls = append(calls, "mkdir:"+dst)
			return nil
		},
		openSource: func(src string) (io.ReadCloser, error) {
			calls = append(calls, "openSource:"+src)
			return source, nil
		},
		tempPath: func(dst string) string {
			calls = append(calls, "tempPath:"+dst)
			return "/dst/sub/.app.bin.vpsm-part-1"
		},
		openTarget: func(tempPath string, mode os.FileMode) (io.WriteCloser, error) {
			calls = append(calls, "openTarget:"+tempPath)
			gotMode = mode
			return target, nil
		},
		remove: func(p string) error {
			calls = append(calls, "remove:"+p)
			return nil
		},
		isNotExist: func(err error) bool { return errors.Is(err, os.ErrNotExist) },
		chtimes: func(p string, atime, mtime time.Time) error {
			calls = append(calls, "chtimes:"+p)
			gotAtime, gotMtime = atime, mtime
			return nil
		},
		replace: func(tempPath, dst string) error {
			calls = append(calls, "replace:"+tempPath+"->"+dst)
			replacedSrc, replacedDst = tempPath, dst
			return nil
		},
	}

	state := &transferState{emit: func(p TransferProgress) { progress = append(progress, p) }}
	if err := copyFileAtomically(context.Background(), item, state, ops); err != nil {
		t.Fatalf("copyFileAtomically: %v", err)
	}

	wantCalls := []string{
		"mkdir:/dst/sub/app.bin",
		"openSource:/src/app.bin",
		"tempPath:/dst/sub/app.bin",
		"remove:/dst/sub/.app.bin.vpsm-part-1",
		"openTarget:/dst/sub/.app.bin.vpsm-part-1",
		"closeTarget",
		"chtimes:/dst/sub/.app.bin.vpsm-part-1",
		"replace:/dst/sub/.app.bin.vpsm-part-1->/dst/sub/app.bin",
		"closeSource",
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("unexpected call order:\ngot  %#v\nwant %#v", calls, wantCalls)
	}
	if target.String() != "hello" {
		t.Fatalf("unexpected written bytes: got %q want %q", target.String(), "hello")
	}
	if gotMode != item.mode {
		t.Fatalf("unexpected mode: got %v want %v", gotMode, item.mode)
	}
	if !gotAtime.Equal(modTime) || !gotMtime.Equal(modTime) {
		t.Fatalf("unexpected times: got (%v, %v) want %v", gotAtime, gotMtime, modTime)
	}
	if replacedSrc != "/dst/sub/.app.bin.vpsm-part-1" || replacedDst != item.dst {
		t.Fatalf("unexpected replace args: %q -> %q", replacedSrc, replacedDst)
	}
	if len(progress) != 1 || progress[0].BytesDone != 5 || progress[0].CurrentPath != item.src {
		t.Fatalf("unexpected progress events: %#v", progress)
	}
}

func TestCopyFileAtomicallyRollbackAndErrorJoin(t *testing.T) {
	t.Parallel()

	baseErr := errors.New("boom")
	cleanupErr := errors.New("disk full")

	tests := []struct {
		name           string
		writeErr       error
		closeErr       error
		chtimesErr     error
		replaceErr     error
		cleanupErr     error
		wantMsgSubstr  string
		wantCleanupErr bool
	}{
		{
			name:           "copy error joins cleanup error",
			writeErr:       baseErr,
			cleanupErr:     cleanupErr,
			wantMsgSubstr:  "cleanup local temp file",
			wantCleanupErr: true,
		},
		{
			name:           "copy error ignores not-exist cleanup error",
			writeErr:       baseErr,
			cleanupErr:     os.ErrNotExist,
			wantMsgSubstr:  "boom",
			wantCleanupErr: false,
		},
		{
			name:           "close error joins cleanup error",
			closeErr:       baseErr,
			cleanupErr:     cleanupErr,
			wantMsgSubstr:  "close local file",
			wantCleanupErr: true,
		},
		{
			name:           "chtimes error joins cleanup error",
			chtimesErr:     baseErr,
			cleanupErr:     cleanupErr,
			wantMsgSubstr:  "set local times",
			wantCleanupErr: true,
		},
		{
			name:           "replace error joins cleanup error",
			replaceErr:     baseErr,
			cleanupErr:     cleanupErr,
			wantMsgSubstr:  "cleanup local temp file",
			wantCleanupErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			source := &fakeReadCloser{Reader: bytes.NewReader([]byte("payload"))}
			target := &fakeWriteCloser{writeErr: tc.writeErr, closeErr: tc.closeErr}
			removeCalls := 0

			ops := atomicCopyOps{
				dstLabel:    "local",
				mkdirParent: func(string) error { return nil },
				openSource:  func(string) (io.ReadCloser, error) { return source, nil },
				tempPath:    func(string) string { return "/dst/.file.vpsm-part-1" },
				openTarget:  func(string, os.FileMode) (io.WriteCloser, error) { return target, nil },
				remove: func(string) error {
					removeCalls++
					if removeCalls == 1 {
						return nil
					}
					return tc.cleanupErr
				},
				isNotExist: func(err error) bool { return errors.Is(err, os.ErrNotExist) },
				chtimes:    func(string, time.Time, time.Time) error { return tc.chtimesErr },
				replace:    func(string, string) error { return tc.replaceErr },
			}

			err := copyFileAtomically(context.Background(), transferItem{src: "/src/file", dst: "/dst/file"}, &transferState{}, ops)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, baseErr) {
				t.Fatalf("expected error to wrap baseErr, got %v", err)
			}
			if tc.wantCleanupErr && !errors.Is(err, cleanupErr) {
				t.Fatalf("expected error to join cleanupErr, got %v", err)
			}
			if !tc.wantCleanupErr && errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected not-exist cleanup error to be ignored, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsgSubstr) {
				t.Fatalf("expected %q in error %q", tc.wantMsgSubstr, err.Error())
			}
			if !source.closed || !target.closed {
				t.Fatalf("expected source and target to be closed: source=%v target=%v", source.closed, target.closed)
			}
			if removeCalls != 2 {
				t.Fatalf("expected pre-remove and rollback remove (2 calls), got %d", removeCalls)
			}
		})
	}
}

func TestCopyFileAtomicallyHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	source := &fakeReadCloser{Reader: bytes.NewReader([]byte("payload"))}
	target := &fakeWriteCloser{}
	removeCalls := 0
	chtimesCalled := false
	replaceCalled := false

	ops := atomicCopyOps{
		dstLabel:    "remote",
		mkdirParent: func(string) error { return nil },
		openSource:  func(string) (io.ReadCloser, error) { return source, nil },
		tempPath:    func(string) string { return "/dst/.file.vpsm-part-1" },
		openTarget:  func(string, os.FileMode) (io.WriteCloser, error) { return target, nil },
		remove: func(string) error {
			removeCalls++
			return nil
		},
		isNotExist: isRemoteNotExist,
		chtimes: func(string, time.Time, time.Time) error {
			chtimesCalled = true
			return nil
		},
		replace: func(string, string) error {
			replaceCalled = true
			return nil
		},
	}

	err := copyFileAtomically(ctx, transferItem{src: "/src/file", dst: "/dst/file"}, &transferState{}, ops)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !source.closed || !target.closed {
		t.Fatalf("expected source and target closed on cancel: source=%v target=%v", source.closed, target.closed)
	}
	if removeCalls != 2 {
		t.Fatalf("expected temp file cleanup on cancel, got %d remove calls", removeCalls)
	}
	if chtimesCalled || replaceCalled {
		t.Fatalf("expected chtimes and replace to be skipped on cancel: chtimes=%v replace=%v", chtimesCalled, replaceCalled)
	}
}

func TestTempPartPath(t *testing.T) {
	t.Parallel()

	remote := tempRemotePath("/srv/app/config.yaml")
	if path.Dir(remote) != "/srv/app" {
		t.Fatalf("unexpected remote temp dir: %q", remote)
	}
	if !strings.HasPrefix(path.Base(remote), ".config.yaml.vpsm-part-") {
		t.Fatalf("unexpected remote temp base: %q", remote)
	}

	localTarget := filepath.Join("dir", "sub", "config.yaml")
	local := tempLocalPath(localTarget)
	if filepath.Dir(local) != filepath.Dir(localTarget) {
		t.Fatalf("unexpected local temp dir: %q", local)
	}
	if !strings.HasPrefix(filepath.Base(local), ".config.yaml.vpsm-part-") {
		t.Fatalf("unexpected local temp base: %q", local)
	}

	custom := tempPartPath(
		"a|b",
		func(string) string { return "b" },
		func(string) string { return "a" },
		func(elem ...string) string { return strings.Join(elem, "|") },
	)
	if !strings.HasPrefix(custom, "a|.b.vpsm-part-") {
		t.Fatalf("unexpected custom tempPartPath: %q", custom)
	}
}

func TestFilterAndSortDirEntries(t *testing.T) {
	t.Parallel()

	all := []Entry{
		{Name: "zeta.txt", Path: "/dir/zeta.txt", Mode: 0o644},
		{Name: ".env", Path: "/dir/.env", IsHidden: true, Mode: 0o644},
		{Name: "dir-link", Path: "/dir/dir-link", Mode: os.ModeSymlink},
		{Name: "file-link", Path: "/dir/file-link", Mode: os.ModeSymlink},
		{Name: "broken-link", Path: "/dir/broken-link", Mode: os.ModeSymlink},
		{Name: "Alpha", Path: "/dir/Alpha", IsDir: true, Mode: os.ModeDir | 0o755},
	}

	stat := func(p string) (os.FileInfo, error) {
		switch p {
		case "/dir/dir-link":
			return fakeFileInfo{name: "dir-link", isDir: true}, nil
		case "/dir/file-link":
			return fakeFileInfo{name: "file-link", isDir: false}, nil
		default:
			return nil, os.ErrNotExist
		}
	}

	visible := filterAndSortDirEntries(all, false, stat)
	wantVisible := []string{"Alpha/", "dir-link/", "broken-link", "file-link", "zeta.txt"}
	if got := entryDisplayNames(visible); !reflect.DeepEqual(got, wantVisible) {
		t.Fatalf("unexpected visible entries: got %#v want %#v", got, wantVisible)
	}

	withHidden := filterAndSortDirEntries(all, true, stat)
	wantWithHidden := []string{"Alpha/", "dir-link/", ".env", "broken-link", "file-link", "zeta.txt"}
	if got := entryDisplayNames(withHidden); !reflect.DeepEqual(got, wantWithHidden) {
		t.Fatalf("unexpected entries with hidden: got %#v want %#v", got, wantWithHidden)
	}
}

func entryDisplayNames(entries []Entry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.DisplayName())
	}
	return names
}

type fakeReadCloser struct {
	*bytes.Reader
	closed  bool
	onClose func()
}

func (r *fakeReadCloser) Close() error {
	r.closed = true
	if r.onClose != nil {
		r.onClose()
	}
	return nil
}

type fakeWriteCloser struct {
	bytes.Buffer
	writeErr error
	closeErr error
	closed   bool
	onClose  func()
}

func (w *fakeWriteCloser) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return w.Buffer.Write(p)
}

func (w *fakeWriteCloser) Close() error {
	w.closed = true
	if w.onClose != nil {
		w.onClose()
	}
	return w.closeErr
}

type fakeFileInfo struct {
	name  string
	isDir bool
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return 0 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.isDir }
func (f fakeFileInfo) Sys() any           { return nil }
