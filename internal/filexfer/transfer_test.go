package filexfer

import (
	"context"
	"errors"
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

func TestScanDownloadRejectsNamesOutsideDestination(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"", ".", "..", "../evil"} {
		s, _ := fakeRemoteScanner(map[string][]Entry{
			"/remote/app": {{Name: name, Mode: 0o644}},
		}, nil)
		if _, err := s.scan(t.Context(), false, "/remote/app", "/local/app"); err == nil || !strings.Contains(err.Error(), "invalid entry") {
			t.Errorf("name %q: expected invalid entry error, got %v", name, err)
		}
	}
}

func TestValidateDownloadSymlinkTarget(t *testing.T) {
	t.Parallel()

	valid := []struct {
		relLink string
		target  string
	}{
		{relLink: "current", target: "releases/42"},
		{relLink: "current", target: "."},
		{relLink: "sub/link", target: ".."},
		{relLink: "node_modules/.bin/tsc", target: "../typescript/bin/tsc"},
		{relLink: `node_modules\.bin\tsc`, target: `..\typescript\bin\tsc`},
	}
	for _, tc := range valid {
		if err := validateDownloadSymlinkTarget(tc.relLink, tc.target); err != nil {
			t.Errorf("validateDownloadSymlinkTarget(%q, %q) unexpected error: %v", tc.relLink, tc.target, err)
		}
	}

	invalid := []struct {
		relLink string
		target  string
		want    string
	}{
		{relLink: "link", target: "", want: "empty"},
		{relLink: "link", target: "/etc/passwd", want: "absolute"},
		{relLink: "link", target: `\Windows\System32`, want: "absolute"},
		{relLink: "link", target: `\\server\share\file`, want: "volume or UNC"},
		{relLink: "link", target: "//server/share/file", want: "volume or UNC"},
		{relLink: "link", target: `C:\Windows\System32`, want: "volume or UNC"},
		{relLink: "link", target: "c:relative", want: "volume or UNC"},
		{relLink: "link", target: "../outside", want: "escapes destination root"},
		{relLink: "sub/link", target: "../../outside", want: "escapes destination root"},
		{relLink: "sub/link", target: `..\..\outside`, want: "escapes destination root"},
		{relLink: "a/link", target: "b/../../../outside", want: "escapes destination root"},
	}
	for _, tc := range invalid {
		err := validateDownloadSymlinkTarget(tc.relLink, tc.target)
		if err == nil {
			t.Errorf("validateDownloadSymlinkTarget(%q, %q): expected error containing %q, got nil", tc.relLink, tc.target, tc.want)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("validateDownloadSymlinkTarget(%q, %q): expected error containing %q, got %v", tc.relLink, tc.target, tc.want, err)
		}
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
