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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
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

func TestValidateEntryNameRejectsUnsafeNames(t *testing.T) {
	t.Parallel()

	badNames := []string{
		"",
		".",
		"..",
		"a/b",
		`a\b`,
		"../../.ssh/authorized_keys",
		"bad\x00name",
		"C:",
		"C:evil.txt",
		"z:relative",
		`C:\evil.txt`,
	}
	for _, name := range badNames {
		if err := ValidateEntryName(name); err == nil {
			t.Errorf("expected ValidateEntryName(%q) to fail", name)
		}
	}

	goodNames := []string{
		"report.txt",
		".env",
		"..hidden",
		"file:1",
		"2026-01-01T12:00:00.log",
		"node_modules",
	}
	for _, name := range goodNames {
		if err := ValidateEntryName(name); err != nil {
			t.Errorf("expected ValidateEntryName(%q) to succeed, got %v", name, err)
		}
	}
}

func TestRemoteListDirRejectsUnsafeEntryNames(t *testing.T) {
	t.Parallel()

	// pkg/sftp's ReadDirContext applies path.Base to wire names, so "/" stays
	// "/", "" and "sub/." become ".", and "sub/.." becomes "..", while
	// backslashes, NUL bytes, and Windows drive prefixes pass through verbatim.
	badNames := []string{
		"",
		"/",
		"sub/.",
		"sub/..",
		`sub\evil.txt`,
		"bad\x00name",
		"C:evil.txt",
	}

	for _, bad := range badNames {
		t.Run(bad, func(t *testing.T) {
			t.Parallel()

			remote := newTestRemoteFS(t, &memSFTPHandler{
				dirs: map[string][]os.FileInfo{
					"/remote/app": {
						memFileInfo{name: bad, mode: 0o644, size: 4},
					},
				},
			})

			if _, err := remote.listDir(context.Background(), "/remote/app"); err == nil {
				t.Fatalf("expected listDir to reject unsafe entry name %q", bad)
			}
		})
	}
}

func TestPlanDownloadAndIncludeExcludedRejectUnsafeNames(t *testing.T) {
	t.Parallel()

	badNames := []string{
		"",
		".",
		"..",
		"sub/evil.txt",
		`sub\evil.txt`,
		"../../.ssh/authorized_keys",
		"bad\x00name",
		"C:evil.txt",
	}

	for _, bad := range badNames {
		t.Run("plan/"+bad, func(t *testing.T) {
			t.Parallel()

			s, _ := fakeRemoteScanner(map[string][]Entry{
				"/remote/app": {
					{Name: bad, Mode: 0o644, Size: 4},
				},
			}, nil)

			if _, err := s.scan(context.Background(), false, "/remote/app", filepath.Join(t.TempDir(), "app")); err == nil {
				t.Fatalf("expected download scan to reject unsafe entry name %q", bad)
			}
		})

		t.Run("excluded/"+bad, func(t *testing.T) {
			t.Parallel()

			s, _ := fakeRemoteScanner(map[string][]Entry{
				"/remote/app": {
					{Name: "node_modules", IsDir: true, Mode: os.ModeDir | 0o755},
				},
				"/remote/app/node_modules": {
					{Name: bad, Mode: 0o644, Size: 4},
				},
			}, nil)

			plan, err := s.scan(context.Background(), false, "/remote/app", filepath.Join(t.TempDir(), "app"))
			if err != nil {
				t.Fatalf("initial scan should succeed before expanding excluded dir: %v", err)
			}
			if err := plan.includeExcluded(context.Background()); err == nil {
				t.Fatalf("expected includeExcluded to reject unsafe entry name %q", bad)
			}
		})
	}
}

func TestDownloadAtomicallyReplacesFileThroughRoot(t *testing.T) {
	t.Parallel()

	now := time.Unix(1700000000, 0)
	remote := newTestRemoteFS(t, &memSFTPHandler{
		files: map[string][]byte{
			"/remote/app/top.txt":     []byte("new-content"),
			"/remote/app/sub/app.log": []byte("log-line"),
		},
		dirs: map[string][]os.FileInfo{
			"/remote/app": {
				memFileInfo{name: "top.txt", mode: 0o644, size: int64(len("new-content")), modTime: now},
				memFileInfo{name: "sub", mode: os.ModeDir | 0o755, modTime: now},
			},
			"/remote/app/sub": {
				memFileInfo{name: "app.log", mode: 0o644, size: int64(len("log-line")), modTime: now},
			},
		},
	})

	destParent := t.TempDir()
	destApp := filepath.Join(destParent, "app")
	writeFile(t, filepath.Join(destApp, "top.txt"), "old-content")

	plan, err := remote.PlanDownload(context.Background(), "/remote/app", destApp)
	if err != nil {
		t.Fatalf("PlanDownload: %v", err)
	}
	if err := remote.Transfer(context.Background(), plan, TransferOptions{}, nil); err != nil {
		t.Fatalf("Transfer: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(destApp, "top.txt"))
	if err != nil {
		t.Fatalf("read replaced file: %v", err)
	}
	if string(got) != "new-content" {
		t.Fatalf("expected replaced content %q, got %q", "new-content", string(got))
	}

	gotSub, err := os.ReadFile(filepath.Join(destApp, "sub", "app.log"))
	if err != nil {
		t.Fatalf("read nested file: %v", err)
	}
	if string(gotSub) != "log-line" {
		t.Fatalf("expected nested content %q, got %q", "log-line", string(gotSub))
	}

	// Ensure no temporary .vpsm-part-* files remain.
	entries, err := os.ReadDir(destApp)
	if err != nil {
		t.Fatalf("readdir destApp: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".vpsm-part-") {
			t.Fatalf("unexpected leftover temp file %q", e.Name())
		}
	}
}

func TestDownloadRejectsEscapingSymlinkAndAllowsWhenSkipped(t *testing.T) {
	t.Parallel()

	escapingTargets := []string{
		"/etc/passwd",
		"../../../.bashrc",
		"../outside.txt",
		`..\outside.txt`,
		`C:\Windows\System32\drivers\etc\hosts`,
		"C:evil.txt",
	}

	for _, target := range escapingTargets {
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			now := time.Unix(1700000000, 0)
			remote := newTestRemoteFS(t, &memSFTPHandler{
				files: map[string][]byte{
					"/remote/app/safe.txt": []byte("hello"),
				},
				dirs: map[string][]os.FileInfo{
					"/remote/app": {
						memFileInfo{name: "evil", mode: os.ModeSymlink | 0o777, modTime: now},
						memFileInfo{name: "safe.txt", mode: 0o644, size: 5, modTime: now},
					},
				},
				links: map[string]string{
					"/remote/app/evil": target,
				},
			})

			destParent := t.TempDir()
			destApp := filepath.Join(destParent, "app")
			plan, err := remote.PlanDownload(context.Background(), "/remote/app", destApp)
			if err != nil {
				t.Fatalf("PlanDownload: %v", err)
			}

			// Creating links must reject the escaping symlink.
			if err := remote.Transfer(context.Background(), plan, TransferOptions{SkipSymlinks: false}, nil); err == nil {
				t.Fatalf("expected Transfer to reject escaping symlink target %q", target)
			}
			if _, err := os.Lstat(filepath.Join(destApp, "evil")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected escaping symlink not to be created, got err=%v", err)
			}

			// Skipping symlinks must still allow regular files to download safely.
			if err := remote.Transfer(context.Background(), plan, TransferOptions{SkipSymlinks: true}, nil); err != nil {
				t.Fatalf("expected Transfer with SkipSymlinks=true to succeed, got %v", err)
			}
			got, err := os.ReadFile(filepath.Join(destApp, "safe.txt"))
			if err != nil {
				t.Fatalf("read safe.txt: %v", err)
			}
			if string(got) != "hello" {
				t.Fatalf("expected %q, got %q", "hello", string(got))
			}
			if _, err := os.Lstat(filepath.Join(destApp, "evil")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected skipped symlink not to exist, got err=%v", err)
			}
		})
	}
}

type memFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
}

func (m memFileInfo) Name() string       { return m.name }
func (m memFileInfo) Size() int64        { return m.size }
func (m memFileInfo) Mode() os.FileMode  { return m.mode }
func (m memFileInfo) ModTime() time.Time { return m.modTime }
func (m memFileInfo) IsDir() bool        { return m.mode.IsDir() }
func (m memFileInfo) Sys() any           { return nil }

type sliceListerAt []os.FileInfo

func (s sliceListerAt) ListAt(ls []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(s)) {
		return 0, io.EOF
	}
	n := copy(ls, s[offset:])
	if n < len(ls) {
		return n, io.EOF
	}
	return n, nil
}

type memSFTPHandler struct {
	dirs  map[string][]os.FileInfo
	files map[string][]byte
	links map[string]string
}

func (h *memSFTPHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	p := path.Clean(r.Filepath)
	switch r.Method {
	case "List":
		entries, ok := h.dirs[p]
		if !ok {
			return nil, os.ErrNotExist
		}
		return sliceListerAt(slices.Clone(entries)), nil
	case "Stat":
		return h.stat(p)
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

func (h *memSFTPHandler) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	return h.stat(path.Clean(r.Filepath))
}

func (h *memSFTPHandler) stat(p string) (sftp.ListerAt, error) {
	if _, ok := h.links[p]; ok {
		return sliceListerAt{memFileInfo{name: path.Base(p), mode: os.ModeSymlink | 0o777}}, nil
	}
	if _, ok := h.dirs[p]; ok {
		return sliceListerAt{memFileInfo{name: path.Base(p), mode: os.ModeDir | 0o755}}, nil
	}
	if data, ok := h.files[p]; ok {
		return sliceListerAt{memFileInfo{name: path.Base(p), mode: 0o644, size: int64(len(data))}}, nil
	}
	return nil, os.ErrNotExist
}

func (h *memSFTPHandler) Readlink(p string) (string, error) {
	target, ok := h.links[path.Clean(p)]
	if !ok {
		return "", os.ErrNotExist
	}
	return target, nil
}

func (h *memSFTPHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	data, ok := h.files[path.Clean(r.Filepath)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(data), nil
}

type pipeReadWriteCloser struct {
	io.Reader
	io.WriteCloser
}

func newTestRemoteFS(t *testing.T, handler *memSFTPHandler) *RemoteFS {
	t.Helper()

	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	server := sftp.NewRequestServer(
		pipeReadWriteCloser{Reader: serverR, WriteCloser: serverW},
		sftp.Handlers{
			FileGet:  handler,
			FileList: handler,
		},
	)
	go func() {
		_ = server.Serve()
		_ = serverW.Close()
		_ = serverR.Close()
	}()

	client, err := sftp.NewClientPipe(clientR, clientW)
	if err != nil {
		_ = server.Close()
		_ = clientW.Close()
		_ = serverW.Close()
		t.Fatalf("new sftp client pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = clientW.Close()
		_ = serverW.Close()
		_ = server.Close()
		_ = client.Close()
		_ = clientR.Close()
		_ = serverR.Close()
	})
	return &RemoteFS{client: client}
}
