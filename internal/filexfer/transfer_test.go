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
	"sync/atomic"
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

func TestDownloadFileAtomicallyOpensDirectlyWithoutLstat(t *testing.T) {
	t.Parallel()

	modTime := time.Unix(1700000000, 0)
	handler := &downloadTestSFTPHandler{
		files: map[string][]byte{
			"/remote/report.txt": []byte("hello from remote"),
		},
	}
	remote := newTestRemoteFS(t, handler)

	dst := filepath.Join(t.TempDir(), "nested", "report.txt")
	item := transferItem{
		kind:    itemFile,
		src:     "/remote/report.txt",
		dst:     dst,
		size:    int64(len("hello from remote")),
		mode:    0o640,
		modTime: modTime,
	}

	if err := remote.downloadFileAtomically(t.Context(), item, &transferState{}); err != nil {
		t.Fatalf("downloadFileAtomically: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(got) != "hello from remote" {
		t.Fatalf("unexpected downloaded content: got %q want %q", string(got), "hello from remote")
	}
	if gotCalls := handler.lstatCalls.Load(); gotCalls != 0 {
		t.Fatalf("expected 0 Lstat calls during download, got %d", gotCalls)
	}
	if gotCalls := handler.listCalls.Load(); gotCalls != 0 {
		t.Fatalf("expected 0 Stat/List calls during download, got %d", gotCalls)
	}
}

func TestDownloadFileAtomicallyMissingRemoteFile(t *testing.T) {
	t.Parallel()

	handler := &downloadTestSFTPHandler{files: map[string][]byte{}}
	remote := newTestRemoteFS(t, handler)

	item := transferItem{
		kind: itemFile,
		src:  "/remote/missing.txt",
		dst:  filepath.Join(t.TempDir(), "missing.txt"),
		mode: 0o644,
	}

	err := remote.downloadFileAtomically(t.Context(), item, &transferState{})
	if err == nil {
		t.Fatal("expected error for missing remote file, got nil")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected error wrapping os.ErrNotExist, got %v", err)
	}
	if !strings.Contains(err.Error(), `open remote file "/remote/missing.txt"`) {
		t.Fatalf("expected open remote file context in error, got %q", err.Error())
	}
	if gotCalls := handler.lstatCalls.Load(); gotCalls != 0 {
		t.Fatalf("expected 0 Lstat calls for missing file, got %d", gotCalls)
	}
}

type downloadTestSFTPHandler struct {
	files      map[string][]byte
	lstatCalls atomic.Int32
	listCalls  atomic.Int32
}

func (h *downloadTestSFTPHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	data, ok := h.files[r.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(data), nil
}

func (h *downloadTestSFTPHandler) Filelist(_ *sftp.Request) (sftp.ListerAt, error) {
	h.listCalls.Add(1)
	return nil, os.ErrNotExist
}

func (h *downloadTestSFTPHandler) Lstat(_ *sftp.Request) (sftp.ListerAt, error) {
	h.lstatCalls.Add(1)
	return nil, os.ErrNotExist
}

type pipeReadWriteCloser struct {
	*io.PipeReader
	*io.PipeWriter
}

func (p pipeReadWriteCloser) Close() error {
	return errors.Join(p.PipeReader.Close(), p.PipeWriter.Close())
}

func newTestRemoteFS(t *testing.T, handler *downloadTestSFTPHandler) *RemoteFS {
	t.Helper()

	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	server := sftp.NewRequestServer(
		pipeReadWriteCloser{PipeReader: serverR, PipeWriter: serverW},
		sftp.Handlers{
			FileGet:  handler,
			FileList: handler,
		},
	)

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve()
	}()

	client, err := sftp.NewClientPipe(clientR, clientW,
		sftp.UseConcurrentReads(true),
		sftp.MaxConcurrentRequestsPerFile(64),
	)
	if err != nil {
		_ = server.Close()
		_ = clientR.Close()
		_ = clientW.Close()
		<-serveDone
		t.Fatalf("new sftp client pipe: %v", err)
	}

	t.Cleanup(func() {
		_ = clientW.Close()
		_ = server.Close()
		<-serveDone
		_ = clientR.Close()
		_ = client.Close()
	})

	return &RemoteFS{client: client}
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
