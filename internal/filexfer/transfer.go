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
	"strings"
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

	items    []transferItem
	excluded []transferItem
	scanner  scanner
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
			return entryFromFileInfo(p, info), nil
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
			return entryFromFileInfo(p, info), nil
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
	root, err := s.stat(src)
	if err != nil {
		return nil, err
	}

	plan := &TransferPlan{Upload: upload, scanner: s}
	if !root.IsDir {
		plan.items = append(plan.items, transferItem{kind: itemFile, src: src, dst: dst, size: root.Size, mode: root.Mode, modTime: root.ModTime})
		return plan, nil
	}

	plan.items = append(plan.items, transferItem{kind: itemDir, src: src, dst: dst})
	if err := s.walk(ctx, plan, src, dst, true); err != nil {
		return nil, fmt.Errorf("scan %q: %w", src, err)
	}
	return plan, nil
}

func (s scanner) walk(ctx context.Context, plan *TransferPlan, src, dst string, exclude bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	entries, err := s.readDir(ctx, src)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		// Names come from the server on download and must not escape dst.
		if err := ValidateBaseName(entry.Name); err != nil {
			return fmt.Errorf("invalid entry %q in %q: %w", entry.Name, src, err)
		}

		item := transferItem{
			src:     s.srcJoin(src, entry.Name),
			dst:     s.dstJoin(dst, entry.Name),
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
			if err := s.walk(ctx, plan, item.src, item.dst, exclude); err != nil {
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
		p.items = append(p.items, dir)
		if err := p.scanner.walk(ctx, p, dir.src, dir.dst, false); err != nil {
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

	// Create symlinks last so that no file in this transfer is written through one.
	var items, symlinks []transferItem
	state := &transferState{emit: progress}
	for _, item := range plan.items {
		if item.kind == itemSymlink {
			if !opts.SkipSymlinks {
				symlinks = append(symlinks, item)
			}
			continue
		}
		items = append(items, item)
		if item.kind == itemFile {
			state.progress.BytesTotal += item.size
			state.progress.ItemsTotal++
		}
	}
	items = append(items, symlinks...)
	state.emitProgress()

	var dstRoot *os.Root
	var dstRootDir string
	if !plan.Upload && len(items) > 0 {
		var err error
		dstRoot, dstRootDir, err = openDownloadRoot(items[0])
		if err != nil {
			return fmt.Errorf("%s %s %q: %w", direction, items[0].kind, items[0].src, err)
		}
		defer func() {
			_ = dstRoot.Close()
		}()
	}

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}

		if item.kind == itemFile {
			state.progress.CurrentPath = item.src
			state.emitProgress()
		}

		if err := f.transferItem(ctx, plan.Upload, dstRoot, dstRootDir, item, state); err != nil {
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

func (f *RemoteFS) transferItem(ctx context.Context, upload bool, dstRoot *os.Root, dstRootDir string, item transferItem, state *transferState) error {
	if upload {
		switch item.kind {
		case itemDir:
			return f.client.MkdirAll(item.dst)
		case itemSymlink:
			if err := f.client.Remove(item.dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove existing remote path %q: %w", item.dst, err)
			}
			return f.client.Symlink(item.linkTarget, item.dst)
		default:
			return f.uploadFileAtomically(ctx, item, state)
		}
	}

	relDst, err := relativeDownloadPath(dstRootDir, item.dst)
	if err != nil {
		return err
	}

	switch item.kind {
	case itemDir:
		if relDst == "." {
			return nil
		}
		return dstRoot.MkdirAll(relDst, 0o755)
	case itemSymlink:
		if relDst == "." {
			return fmt.Errorf("cannot replace destination root %q with a symlink", item.dst)
		}
		if err := validateDownloadSymlinkTarget(relDst, item.linkTarget); err != nil {
			return fmt.Errorf("refusing to create symlink: %w (choose to skip symlinks in the transfer dialog)", err)
		}
		if err := dstRoot.Remove(relDst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove existing local path %q: %w", item.dst, err)
		}
		if err := dstRoot.Symlink(item.linkTarget, relDst); err != nil {
			return fmt.Errorf("%w (choose to skip symlinks if links cannot be created here)", err)
		}
		return nil
	default:
		if relDst == "." {
			return fmt.Errorf("cannot replace destination root %q with a file", item.dst)
		}
		return f.downloadFileAtomically(ctx, dstRoot, relDst, item, state)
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
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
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

func (f *RemoteFS) downloadFileAtomically(ctx context.Context, dstRoot *os.Root, relDst string, item transferItem, state *transferState) (err error) {
	if parent := filepath.Dir(relDst); parent != "." {
		if err := dstRoot.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create local parent directory for %q: %w", item.dst, err)
		}
	}

	source, err := f.client.Open(item.src)
	if err != nil {
		return fmt.Errorf("open remote file %q: %w", item.src, err)
	}
	defer func() {
		_ = source.Close()
	}()

	tempPath := tempLocalPath(relDst)
	_ = dstRoot.Remove(tempPath)

	target, err := dstRoot.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, item.mode.Perm())
	if err != nil {
		return fmt.Errorf("open local temp file %q for write: %w", tempPath, err)
	}

	cleanupTemp := func(baseErr error) error {
		removeErr := dstRoot.Remove(tempPath)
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
	if err := dstRoot.Chtimes(tempPath, item.modTime, item.modTime); err != nil {
		return cleanupTemp(fmt.Errorf("set local times for %q: %w", tempPath, err))
	}
	if err := dstRoot.Rename(tempPath, relDst); err != nil {
		return cleanupTemp(fmt.Errorf("replace local file %q with %q: %w", item.dst, tempPath, err))
	}

	return nil
}

func openDownloadRoot(first transferItem) (*os.Root, string, error) {
	cleanDst := filepath.Clean(first.dst)
	parentDir := filepath.Dir(cleanDst)
	baseName := filepath.Base(cleanDst)
	if err := ValidateBaseName(baseName); err != nil {
		return nil, "", fmt.Errorf("invalid destination %q: %w", first.dst, err)
	}
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, "", fmt.Errorf("create local parent directory %q: %w", parentDir, err)
	}

	parentRoot, err := os.OpenRoot(parentDir)
	if err != nil {
		return nil, "", fmt.Errorf("open local parent directory %q: %w", parentDir, err)
	}
	if first.kind != itemDir {
		return parentRoot, parentDir, nil
	}
	defer func() {
		_ = parentRoot.Close()
	}()

	info, err := parentRoot.Lstat(baseName)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, "", fmt.Errorf("destination %q is a symlink", cleanDst)
		}
		if !info.IsDir() {
			return nil, "", fmt.Errorf("destination %q exists and is not a directory", cleanDst)
		}
	case errors.Is(err, os.ErrNotExist):
		if err := parentRoot.Mkdir(baseName, 0o755); err != nil {
			return nil, "", fmt.Errorf("create local destination directory %q: %w", cleanDst, err)
		}
	default:
		return nil, "", fmt.Errorf("stat local destination %q: %w", cleanDst, err)
	}

	dstRoot, err := parentRoot.OpenRoot(baseName)
	if err != nil {
		return nil, "", fmt.Errorf("open local destination directory %q: %w", cleanDst, err)
	}
	return dstRoot, cleanDst, nil
}

func relativeDownloadPath(rootDir, dst string) (string, error) {
	rel, err := filepath.Rel(rootDir, filepath.Clean(dst))
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("destination path %q escapes root %q", dst, rootDir)
	}
	return rel, nil
}

func validateDownloadSymlinkTarget(relLink, target string) error {
	if target == "" {
		return errors.New("symlink target is empty")
	}
	if strings.HasPrefix(target, "\\\\") || strings.HasPrefix(target, "//") || hasWindowsVolume(target) || filepath.VolumeName(target) != "" {
		return fmt.Errorf("symlink target %q uses a volume or UNC path", target)
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\") || filepath.IsAbs(target) {
		return fmt.Errorf("symlink target %q is an absolute path", target)
	}

	slashLink := strings.ReplaceAll(filepath.ToSlash(relLink), "\\", "/")
	slashTarget := strings.ReplaceAll(target, "\\", "/")
	resolved := path.Clean(path.Join(path.Dir(slashLink), slashTarget))
	if resolved == ".." || strings.HasPrefix(resolved, "../") || strings.HasPrefix(resolved, "/") {
		return fmt.Errorf("symlink target %q escapes destination root", target)
	}
	return nil
}

func hasWindowsVolume(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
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
