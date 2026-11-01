//go:build !windows

package filexfer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
