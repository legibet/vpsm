//go:build !windows

package filexfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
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
