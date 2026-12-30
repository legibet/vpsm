//go:build !windows

package filexfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

func TestPlanUploadRecordsSymlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "bin", "tool"), "#!/bin/sh")
	if err := os.Symlink("bin/tool", filepath.Join(root, "tool")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := os.Symlink("bin", filepath.Join(root, "linked-dir")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	plan, err := (&RemoteFS{}).PlanUpload(context.Background(), root, "/remote/app")
	if err != nil {
		t.Fatalf("plan upload: %v", err)
	}

	if plan.Symlinks != 2 {
		t.Fatalf("expected 2 symlinks, got %d", plan.Symlinks)
	}
	links := map[string]string{}
	for _, item := range plan.items {
		if item.kind == itemSymlink {
			links[item.dst] = item.linkTarget
		}
	}
	want := map[string]string{"/remote/app/tool": "bin/tool", "/remote/app/linked-dir": "bin"}
	for dst, target := range want {
		if links[dst] != target {
			t.Fatalf("expected %s -> %s, got %#v", dst, target, links)
		}
	}
}

func TestPlanUploadFollowsSelectedSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real", "app.log"), "12345")
	link := filepath.Join(root, "logs")
	if err := os.Symlink("real", link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	plan, err := (&RemoteFS{}).PlanUpload(context.Background(), link, "/remote/logs")
	if err != nil {
		t.Fatalf("plan upload: %v", err)
	}

	got := planDsts(plan)
	if len(got) != 2 || got[0] != "/remote/logs" || got[1] != "/remote/logs/app.log" {
		t.Fatalf("expected selected symlink to be followed, got %#v", got)
	}
}

func TestReadLocalDirMarksDirectorySymlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real", "app.log"), "")
	if err := os.Symlink("real", filepath.Join(root, "logs")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	entries, err := ReadLocalDir(root, true)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name == "logs" && !entry.IsDir {
			t.Fatalf("expected directory symlink to be marked as directory: %#v", entry)
		}
	}
}

// A server can list the same name as both a symlink and a directory to redirect
// the directory's files to wherever the symlink points.
func TestDownloadDoesNotWriteThroughServerSymlink(t *testing.T) {
	t.Parallel()

	remoteDir := t.TempDir()
	writeFile(t, filepath.Join(remoteDir, "payload"), "data")
	outside := t.TempDir()
	dst := filepath.Join(t.TempDir(), "app")
	plan := &TransferPlan{items: []transferItem{
		{kind: itemDir, dst: dst},
		{kind: itemSymlink, dst: filepath.Join(dst, "sub"), linkTarget: outside},
		{kind: itemDir, dst: filepath.Join(dst, "sub")},
		{kind: itemFile, src: filepath.Join(remoteDir, "payload"), dst: filepath.Join(dst, "sub", "payload"), mode: 0o644},
	}}

	if err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil); err == nil {
		t.Fatal("expected the conflicting symlink to fail")
	}

	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("read outside dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected nothing outside the destination, got %v", entries)
	}
}

func TestDownloadRejectsPreExistingEscapingDirectorySymlink(t *testing.T) {
	t.Parallel()

	remoteDir := t.TempDir()
	writeFile(t, filepath.Join(remoteDir, "payload"), "data")
	outside := t.TempDir()
	dst := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatalf("mkdir dst: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dst, "sub")); err != nil {
		t.Fatalf("create escaping symlink: %v", err)
	}

	plan := &TransferPlan{items: []transferItem{
		{kind: itemDir, dst: dst},
		{kind: itemDir, dst: filepath.Join(dst, "sub")},
		{kind: itemFile, src: filepath.Join(remoteDir, "payload"), dst: filepath.Join(dst, "sub", "payload"), mode: 0o644},
	}}

	if err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil); err == nil {
		t.Fatal("expected download through pre-existing escaping symlink to fail")
	}

	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("read outside dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected outside directory to stay empty, got %v", entries)
	}
}

func TestDownloadRejectsSymlinkDestinationRoot(t *testing.T) {
	t.Parallel()

	remoteDir := t.TempDir()
	writeFile(t, filepath.Join(remoteDir, "payload"), "data")
	outside := t.TempDir()
	dst := filepath.Join(t.TempDir(), "app")
	if err := os.Symlink(outside, dst); err != nil {
		t.Fatalf("create root symlink: %v", err)
	}

	plan := &TransferPlan{items: []transferItem{
		{kind: itemDir, dst: dst},
		{kind: itemFile, src: filepath.Join(remoteDir, "payload"), dst: filepath.Join(dst, "payload"), mode: 0o644},
	}}

	err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink destination root error, got %v", err)
	}

	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("read outside dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected outside directory to stay empty, got %v", entries)
	}
}

func TestDownloadRejectsEscapingRemoteSymlink(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	for _, tc := range []struct {
		name   string
		relDst string
		target string
	}{
		{name: "absolute", relDst: "abs", target: outside},
		{name: "parent-escape", relDst: filepath.Join("sub", "escape"), target: "../../outside"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dst := filepath.Join(t.TempDir(), "app")
			linkDst := filepath.Join(dst, tc.relDst)
			plan := &TransferPlan{items: []transferItem{
				{kind: itemDir, dst: dst},
				{kind: itemDir, dst: filepath.Dir(linkDst)},
				{kind: itemSymlink, src: "/remote/app/" + tc.name, dst: linkDst, linkTarget: tc.target},
			}}

			err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil)
			if err == nil {
				t.Fatalf("expected escaping symlink %q -> %q to fail", tc.relDst, tc.target)
			}
			if !strings.Contains(err.Error(), "skip symlinks") {
				t.Fatalf("expected error to mention skipping symlinks, got %v", err)
			}
			if _, statErr := os.Lstat(linkDst); !os.IsNotExist(statErr) {
				t.Fatalf("expected no escaping symlink to be created, lstat err: %v", statErr)
			}
		})
	}
}

func TestDownloadAllowsIntraTreeRelativeSymlink(t *testing.T) {
	t.Parallel()

	remoteDir := t.TempDir()
	writeFile(t, filepath.Join(remoteDir, "42"), "release")
	dst := filepath.Join(t.TempDir(), "app")
	plan := &TransferPlan{items: []transferItem{
		{kind: itemDir, dst: dst},
		{kind: itemDir, dst: filepath.Join(dst, "releases")},
		{kind: itemFile, src: filepath.Join(remoteDir, "42"), dst: filepath.Join(dst, "releases", "42"), mode: 0o644},
		{kind: itemDir, dst: filepath.Join(dst, "node_modules")},
		{kind: itemDir, dst: filepath.Join(dst, "node_modules", ".bin")},
		{kind: itemSymlink, src: "/remote/app/current", dst: filepath.Join(dst, "current"), linkTarget: "releases/42"},
		{kind: itemSymlink, src: "/remote/app/node_modules/.bin/tsc", dst: filepath.Join(dst, "node_modules", ".bin", "tsc"), linkTarget: "../typescript/bin/tsc"},
	}}

	if err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil); err != nil {
		t.Fatalf("expected intra-tree symlinks to succeed, got %v", err)
	}

	gotCurrent, err := os.Readlink(filepath.Join(dst, "current"))
	if err != nil || gotCurrent != "releases/42" {
		t.Fatalf("readlink current: got %q, %v", gotCurrent, err)
	}
	gotTsc, err := os.Readlink(filepath.Join(dst, "node_modules", ".bin", "tsc"))
	if err != nil || gotTsc != "../typescript/bin/tsc" {
		t.Fatalf("readlink tsc: got %q, %v", gotTsc, err)
	}
}

func TestDownloadSingleFileReplacesExistingSymlinkAtomically(t *testing.T) {
	t.Parallel()

	remoteDir := t.TempDir()
	writeFile(t, filepath.Join(remoteDir, "new.txt"), "downloaded")

	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	writeFile(t, outsideFile, "original")

	localDir := t.TempDir()
	dstFile := filepath.Join(localDir, "target.txt")
	if err := os.Symlink(outsideFile, dstFile); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	plan := &TransferPlan{items: []transferItem{
		{kind: itemFile, src: filepath.Join(remoteDir, "new.txt"), dst: dstFile, mode: 0o644},
	}}

	if err := newLocalRemoteFS(t).Transfer(t.Context(), plan, TransferOptions{}, nil); err != nil {
		t.Fatalf("single-file download over symlink: %v", err)
	}

	info, err := os.Lstat(dstFile)
	if err != nil {
		t.Fatalf("lstat dstFile: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected symlink to be replaced with regular file, got mode %v", info.Mode())
	}
	gotDst, err := os.ReadFile(dstFile)
	if err != nil || string(gotDst) != "downloaded" {
		t.Fatalf("dstFile content: got %q, %v", gotDst, err)
	}
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(gotOutside) != "original" {
		t.Fatalf("outsideFile was modified: got %q, %v", gotOutside, err)
	}
}

// newLocalRemoteFS serves the local filesystem over an in-process SFTP server.
func newLocalRemoteFS(t *testing.T) *RemoteFS {
	t.Helper()

	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	server, err := sftp.NewServer(struct {
		io.Reader
		io.WriteCloser
	}{serverIn, serverOut})
	if err != nil {
		t.Fatalf("new sftp server: %v", err)
	}
	go func() {
		_ = server.Serve()
		_ = serverOut.Close()
	}()

	client, err := sftp.NewClientPipe(clientIn, clientOut)
	if err != nil {
		t.Fatalf("new sftp client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &RemoteFS{client: client}
}
