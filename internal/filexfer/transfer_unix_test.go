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

func TestDownloadAllowsValidInTreeRelativeSymlinks(t *testing.T) {
	t.Parallel()

	remote := newTestRemoteFS(t, &memSFTPHandler{
		files: map[string][]byte{
			"/remote/app/top.txt": []byte("abc"),
		},
		dirs: map[string][]os.FileInfo{
			"/remote/app": {
				memFileInfo{name: "current", mode: os.ModeSymlink | 0o777},
				memFileInfo{name: "node_modules", mode: os.ModeDir | 0o755},
				memFileInfo{name: "top.txt", mode: 0o644, size: 3},
			},
			"/remote/app/node_modules": {
				memFileInfo{name: ".bin", mode: os.ModeDir | 0o755},
			},
			"/remote/app/node_modules/.bin": {
				memFileInfo{name: "tsc", mode: os.ModeSymlink | 0o777},
			},
		},
		links: map[string]string{
			"/remote/app/current":               "releases/42",
			"/remote/app/node_modules/.bin/tsc": "../typescript/bin/tsc",
		},
	})

	destParent := t.TempDir()
	destApp := filepath.Join(destParent, "app")
	plan, err := remote.PlanDownload(context.Background(), "/remote/app", destApp)
	if err != nil {
		t.Fatalf("PlanDownload: %v", err)
	}
	if err := remote.Transfer(context.Background(), plan, TransferOptions{IncludeExcludedDirs: true, SkipSymlinks: false}, nil); err != nil {
		t.Fatalf("Transfer: %v", err)
	}

	gotCurrent, err := os.Readlink(filepath.Join(destApp, "current"))
	if err != nil {
		t.Fatalf("readlink current: %v", err)
	}
	if gotCurrent != "releases/42" {
		t.Fatalf("expected current -> releases/42, got %q", gotCurrent)
	}

	gotTsc, err := os.Readlink(filepath.Join(destApp, "node_modules", ".bin", "tsc"))
	if err != nil {
		t.Fatalf("readlink tsc: %v", err)
	}
	if gotTsc != "../typescript/bin/tsc" {
		t.Fatalf("expected tsc -> ../typescript/bin/tsc, got %q", gotTsc)
	}
}

func TestDownloadBlocksWritesThroughPreExistingLocalSymlinks(t *testing.T) {
	t.Parallel()

	t.Run("target dir is escaping symlink", func(t *testing.T) {
		t.Parallel()

		outside := t.TempDir()
		destParent := t.TempDir()
		destApp := filepath.Join(destParent, "app")
		if err := os.Symlink(outside, destApp); err != nil {
			t.Fatalf("create symlink: %v", err)
		}

		remote := newTestRemoteFS(t, &memSFTPHandler{
			files: map[string][]byte{
				"/remote/app/pwn.txt": []byte("evil"),
			},
			dirs: map[string][]os.FileInfo{
				"/remote/app": {
					memFileInfo{name: "pwn.txt", mode: 0o644, size: 4},
				},
			},
		})

		plan, err := remote.PlanDownload(context.Background(), "/remote/app", destApp)
		if err != nil {
			t.Fatalf("PlanDownload: %v", err)
		}
		if err := remote.Transfer(context.Background(), plan, TransferOptions{}, nil); err == nil {
			t.Fatal("expected os.Root to block download through pre-existing escaping symlink")
		}
		if _, err := os.Stat(filepath.Join(outside, "pwn.txt")); !os.IsNotExist(err) {
			t.Fatalf("expected no file written outside root, got err=%v", err)
		}
	})

	t.Run("nested subdir is escaping symlink", func(t *testing.T) {
		t.Parallel()

		outside := t.TempDir()
		destParent := t.TempDir()
		destApp := filepath.Join(destParent, "app")
		if err := os.MkdirAll(destApp, 0o755); err != nil {
			t.Fatalf("mkdir destApp: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(destApp, "sub")); err != nil {
			t.Fatalf("create symlink: %v", err)
		}

		remote := newTestRemoteFS(t, &memSFTPHandler{
			files: map[string][]byte{
				"/remote/app/sub/pwn.txt": []byte("evil"),
			},
			dirs: map[string][]os.FileInfo{
				"/remote/app": {
					memFileInfo{name: "sub", mode: os.ModeDir | 0o755},
				},
				"/remote/app/sub": {
					memFileInfo{name: "pwn.txt", mode: 0o644, size: 4},
				},
			},
		})

		plan, err := remote.PlanDownload(context.Background(), "/remote/app", destApp)
		if err != nil {
			t.Fatalf("PlanDownload: %v", err)
		}
		if err := remote.Transfer(context.Background(), plan, TransferOptions{}, nil); err == nil {
			t.Fatal("expected os.Root to block download through nested escaping symlink")
		}
		if _, err := os.Stat(filepath.Join(outside, "pwn.txt")); !os.IsNotExist(err) {
			t.Fatalf("expected no file written outside root, got err=%v", err)
		}
	})
}
