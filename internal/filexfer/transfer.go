package filexfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"
)

// excludedDirNames are skipped by default: they are large, rebuilt per machine
// (npm install, uv sync), and rarely work when copied to another host.
var excludedDirNames = []string{"node_modules", ".venv", "venv", "__pycache__"}

type itemKind int

const (
	itemFile itemKind = iota
	itemDir
	itemSymlink
)

func (k itemKind) String() string {
	switch k {
	case itemDir:
		return "directory"
	case itemSymlink:
		return "symlink"
	default:
		return "file"
	}
}

type transferItem struct {
	kind       itemKind
	src        string
	dst        string
	dstRel     string
	size       int64
	mode       os.FileMode
	modTime    time.Time
	linkTarget string
}

// TransferPlan is a scanned source tree that has not been transferred yet.
type TransferPlan struct {
	Upload bool
	// Symlinks counts symlinks found outside excluded directories.
	Symlinks int
	// ExcludedDirs lists the distinct names of directories that were not scanned.
	ExcludedDirs []string

	downloadRootDir   string
	downloadTargetRel string
	items             []transferItem
	excluded          []transferItem
	scanner           scanner
}

type TransferOptions struct {
	IncludeExcludedDirs bool
	SkipSymlinks        bool
}

// scanner walks the source side of a transfer. The selected root is followed
// if it is a symlink; symlinks inside the tree are recorded as links.
type scanner struct {
	stat     func(path string) (Entry, error)
	readDir  func(ctx context.Context, dir string) ([]Entry, error)
	readLink func(path string) (string, error)
	srcJoin  func(elem ...string) string
	dstJoin  func(elem ...string) string
}

func (f *RemoteFS) PlanUpload(ctx context.Context, localPath, remotePath string) (*TransferPlan, error) {
	s := scanner{
		stat: func(p string) (Entry, error) {
			info, err := os.Stat(p)
			if err != nil {
				return Entry{}, fmt.Errorf("stat local path %q: %w", p, err)
			}
			return EntryFromFileInfo(p, info), nil
		},
		readDir: func(_ context.Context, dir string) ([]Entry, error) {
			return listLocalDir(dir)
		},
		readLink: func(p string) (string, error) {
			target, err := os.Readlink(p)
			return filepath.ToSlash(target), err
		},
		srcJoin: filepath.Join,
		dstJoin: path.Join,
	}
	return s.scan(ctx, true, localPath, remotePath)
}

func (f *RemoteFS) PlanDownload(ctx context.Context, remotePath, localPath string) (*TransferPlan, error) {
	s := scanner{
		stat: func(p string) (Entry, error) {
			info, err := f.client.Stat(p)
			if err != nil {
				return Entry{}, fmt.Errorf("stat remote path %q: %w", p, err)
			}
			return EntryFromFileInfo(p, info), nil
		},
		readDir: f.listDir,
		readLink: func(p string) (string, error) {
			target, err := f.client.ReadLink(p)
			return filepath.FromSlash(target), err
		},
		srcJoin: path.Join,
		dstJoin: filepath.Join,
	}
	return s.scan(ctx, false, remotePath, localPath)
}

func (s scanner) scan(ctx context.Context, upload bool, src, dst string) (*TransferPlan, error) {
	var downloadRootDir, downloadTargetRel string
	if !upload {
		var err error
		downloadRootDir, downloadTargetRel, err = downloadDestinationRoot(dst)
		if err != nil {
			return nil, err
		}
	}

	root, err := s.stat(src)
	if err != nil {
		return nil, err
	}

	plan := &TransferPlan{
		Upload:            upload,
		downloadRootDir:   downloadRootDir,
		downloadTargetRel: downloadTargetRel,
		scanner:           s,
	}
	if !root.IsDir {
		plan.items = append(plan.items, transferItem{
			kind:    itemFile,
			src:     src,
			dst:     dst,
			dstRel:  downloadTargetRel,
			size:    root.Size,
			mode:    root.Mode,
			modTime: root.ModTime,
		})
		return plan, nil
	}

	plan.items = append(plan.items, transferItem{
		kind:   itemDir,
		src:    src,
		dst:    dst,
		dstRel: downloadTargetRel,
	})
	if err := s.walk(ctx, plan, src, dst, downloadTargetRel, true); err != nil {
		return nil, fmt.Errorf("scan %q: %w", src, err)
	}
	return plan, nil
}

func (s scanner) walk(ctx context.Context, plan *TransferPlan, src, dst, dstRel string, exclude bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	entries, err := s.readDir(ctx, src)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		var itemDstRel string
		if !plan.Upload {
			itemDstRel, err = joinDownloadRel(plan.downloadTargetRel, dstRel, entry.Name)
			if err != nil {
				return fmt.Errorf("invalid remote entry %q: %w", entry.Name, err)
			}
		}

		item := transferItem{
			src:     s.srcJoin(src, entry.Name),
			dst:     s.dstJoin(dst, entry.Name),
			dstRel:  itemDstRel,
			size:    entry.Size,
			mode:    entry.Mode,
			modTime: entry.ModTime,
		}

		switch {
		case entry.Mode&os.ModeSymlink != 0:
			target, err := s.readLink(item.src)
			if err != nil {
				return fmt.Errorf("read symlink %q: %w", item.src, err)
			}
			item.kind = itemSymlink
			item.linkTarget = target
			plan.items = append(plan.items, item)
			plan.Symlinks++
		case entry.IsDir && exclude && slices.Contains(excludedDirNames, entry.Name):
			item.kind = itemDir
			plan.excluded = append(plan.excluded, item)
			if !slices.Contains(plan.ExcludedDirs, entry.Name) {
				plan.ExcludedDirs = append(plan.ExcludedDirs, entry.Name)
			}
		case entry.IsDir:
			item.kind = itemDir
			plan.items = append(plan.items, item)
			if err := s.walk(ctx, plan, item.src, item.dst, item.dstRel, exclude); err != nil {
				return err
			}
		default:
			item.kind = itemFile
			plan.items = append(plan.items, item)
		}
	}
	return nil
}

// includeExcluded scans the excluded directories in full and adds them to the plan.
func (p *TransferPlan) includeExcluded(ctx context.Context) error {
	excluded := p.excluded
	p.excluded = nil
	for _, dir := range excluded {
		if !p.Upload && !isWithinDownloadRoot(p.downloadTargetRel, dir.dstRel) {
			return fmt.Errorf("scan %q: download path %q escapes destination root %q", dir.src, dir.dstRel, p.downloadTargetRel)
		}
		p.items = append(p.items, dir)
		if err := p.scanner.walk(ctx, p, dir.src, dir.dst, dir.dstRel, false); err != nil {
			return fmt.Errorf("scan %q: %w", dir.src, err)
		}
	}
	return nil
}

func (f *RemoteFS) Transfer(ctx context.Context, plan *TransferPlan, opts TransferOptions, progress func(TransferProgress)) error {
	if opts.IncludeExcludedDirs {
		if err := plan.includeExcluded(ctx); err != nil {
			return err
		}
	}

	direction := "download"
	if plan.Upload {
		direction = "upload"
	}

	items := make([]transferItem, 0, len(plan.items))
	state := &transferState{emit: progress}
	for _, item := range plan.items {
		if item.kind == itemSymlink && opts.SkipSymlinks {
			continue
		}
		if !plan.Upload {
			if !isWithinDownloadRoot(plan.downloadTargetRel, item.dstRel) {
				return fmt.Errorf("%s %s %q: download path %q escapes destination root %q", direction, item.kind, item.src, item.dstRel, plan.downloadTargetRel)
			}
			if item.kind == itemSymlink {
				if err := validateDownloadSymlinkTarget(plan.downloadTargetRel, item.dstRel, item.linkTarget); err != nil {
					return fmt.Errorf("%s %s %q: %w", direction, item.kind, item.src, err)
				}
			}
		}
		items = append(items, item)
		if item.kind == itemFile {
			state.progress.BytesTotal += item.size
			state.progress.ItemsTotal++
		}
	}

	var localRoot *os.Root
	if !plan.Upload {
		if plan.downloadRootDir == "" || plan.downloadTargetRel == "" {
			return errors.New("download plan is missing a local destination root")
		}
		var err error
		localRoot, err = os.OpenRoot(plan.downloadRootDir)
		if err != nil {
			return fmt.Errorf("open local destination root %q: %w", plan.downloadRootDir, err)
		}
		defer func() {
			_ = localRoot.Close()
		}()
	}

	state.emitProgress()

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}

		if item.kind == itemFile {
			state.progress.CurrentPath = item.src
			state.emitProgress()
		}

		if err := f.transferItem(ctx, plan.Upload, localRoot, plan.downloadTargetRel, item, state); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			return fmt.Errorf("%s %s %q: %w", direction, item.kind, item.src, err)
		}

		if item.kind == itemFile {
			state.progress.ItemsDone++
			state.emitProgress()
		}
	}

	state.progress.CurrentPath = ""
	state.emitProgress()
	return nil
}

func (f *RemoteFS) transferItem(ctx context.Context, upload bool, localRoot *os.Root, targetRootRel string, item transferItem, state *transferState) error {
	switch {
	case item.kind == itemDir && upload:
		return f.client.MkdirAll(item.dst)
	case item.kind == itemDir:
		return localRoot.MkdirAll(item.dstRel, 0o755)
	case item.kind == itemSymlink && upload:
		if err := f.client.Remove(item.dst); err != nil && !isRemoteNotExist(err) {
			return fmt.Errorf("remove existing remote path %q: %w", item.dst, err)
		}
		return f.client.Symlink(item.linkTarget, item.dst)
	case item.kind == itemSymlink:
		if err := validateDownloadSymlinkTarget(targetRootRel, item.dstRel, item.linkTarget); err != nil {
			return err
		}
		if err := localRoot.Remove(item.dstRel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove existing local path %q: %w", item.dst, err)
		}
		if err := localRoot.Symlink(item.linkTarget, item.dstRel); err != nil {
			return fmt.Errorf("%w (choose to skip symlinks if links cannot be created here)", err)
		}
		return nil
	case upload:
		return f.uploadFileAtomically(ctx, item, state)
	default:
		return f.downloadFileAtomically(ctx, localRoot, item, state)
	}
}

func (f *RemoteFS) uploadFileAtomically(ctx context.Context, item transferItem, state *transferState) (err error) {
	if err := f.client.MkdirAll(path.Dir(item.dst)); err != nil {
		return fmt.Errorf("create remote parent directory for %q: %w", item.dst, err)
	}

	source, err := os.Open(item.src)
	if err != nil {
		return fmt.Errorf("open local file %q: %w", item.src, err)
	}
	defer func() {
		_ = source.Close()
	}()

	tempPath := tempRemotePath(item.dst)
	_ = f.client.Remove(tempPath)

	target, err := f.clientWriter(tempPath, item.mode)
	if err != nil {
		return err
	}

	cleanupTemp := func(baseErr error) error {
		removeErr := f.client.Remove(tempPath)
		if removeErr != nil && !isRemoteNotExist(removeErr) {
			return errors.Join(baseErr, fmt.Errorf("cleanup remote temp file %q: %w", tempPath, removeErr))
		}
		return baseErr
	}

	if err := copyWithProgress(ctx, source, target, item.src, state); err != nil {
		_ = target.Close()
		return cleanupTemp(err)
	}
	if err := target.Close(); err != nil {
		return cleanupTemp(fmt.Errorf("close remote file %q: %w", tempPath, err))
	}
	if err := f.client.Chtimes(tempPath, item.modTime, item.modTime); err != nil {
		return cleanupTemp(fmt.Errorf("set remote times for %q: %w", tempPath, err))
	}
	if err := f.replaceFile(tempPath, item.dst); err != nil {
		return cleanupTemp(err)
	}

	return nil
}

func (f *RemoteFS) downloadFileAtomically(ctx context.Context, root *os.Root, item transferItem, state *transferState) (err error) {
	if parent := filepath.Dir(item.dstRel); parent != "." {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create local parent directory for %q: %w", item.dst, err)
		}
	}

	source, _, err := f.clientReader(item.src)
	if err != nil {
		return err
	}
	defer func() {
		_ = source.Close()
	}()

	tempPath := tempLocalPath(item.dstRel)
	_ = root.Remove(tempPath)

	target, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, item.mode.Perm())
	if err != nil {
		return fmt.Errorf("open local temp file %q for write: %w", tempPath, err)
	}

	cleanupTemp := func(baseErr error) error {
		removeErr := root.Remove(tempPath)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return errors.Join(baseErr, fmt.Errorf("cleanup local temp file %q: %w", tempPath, removeErr))
		}
		return baseErr
	}

	if err := copyWithProgress(ctx, source, target, item.src, state); err != nil {
		_ = target.Close()
		return cleanupTemp(err)
	}
	if err := target.Close(); err != nil {
		return cleanupTemp(fmt.Errorf("close local file %q: %w", tempPath, err))
	}
	if err := root.Chtimes(tempPath, item.modTime, item.modTime); err != nil {
		return cleanupTemp(fmt.Errorf("set local times for %q: %w", tempPath, err))
	}
	if err := root.Rename(tempPath, item.dstRel); err != nil {
		return cleanupTemp(fmt.Errorf("replace local file %q with %q: %w", item.dst, tempPath, err))
	}

	return nil
}

type transferState struct {
	progress TransferProgress
	emit     func(TransferProgress)
}

func copyWithProgress(ctx context.Context, source io.Reader, target io.Writer, currentPath string, state *transferState) error {
	buffer := make([]byte, 128*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		n, readErr := source.Read(buffer)
		if n > 0 {
			written, writeErr := target.Write(buffer[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}

			state.progress.CurrentPath = currentPath
			state.progress.BytesDone += int64(written)
			state.emitProgress()
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func (s *transferState) emitProgress() {
	if s.emit == nil {
		return
	}
	s.emit(s.progress)
}

func tempRemotePath(targetPath string) string {
	base := path.Base(targetPath)
	return path.Join(path.Dir(targetPath), fmt.Sprintf(".%s.vpsm-part-%d", base, time.Now().UnixNano()))
}

func tempLocalPath(targetPath string) string {
	base := filepath.Base(targetPath)
	return filepath.Join(filepath.Dir(targetPath), fmt.Sprintf(".%s.vpsm-part-%d", base, time.Now().UnixNano()))
}
