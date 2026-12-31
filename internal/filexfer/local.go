package filexfer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ReadLocalDir lists a directory for browsing. Symlinks to directories are
// marked as directories so they can be opened.
func ReadLocalDir(path string, showHidden bool) ([]Entry, error) {
	all, err := listLocalDir(path)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(all))
	for _, entry := range all {
		if !showHidden && entry.IsHidden {
			continue
		}
		if entry.Mode&os.ModeSymlink != 0 {
			if info, err := os.Stat(entry.Path); err == nil {
				entry.IsDir = info.IsDir()
			}
		}
		entries = append(entries, entry)
	}

	SortEntries(entries)
	return entries, nil
}

// listLocalDir lists a directory without following symlinks.
func listLocalDir(path string) ([]Entry, error) {
	items, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read local directory %q: %w", path, err)
	}

	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		fullPath := filepath.Join(path, item.Name())
		info, err := item.Info()
		if err != nil {
			return nil, fmt.Errorf("stat local entry %q: %w", fullPath, err)
		}
		entries = append(entries, EntryFromFileInfo(fullPath, info))
	}
	return entries, nil
}

func ExistsLocal(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("stat local path %q: %w", path, err)
}

func RemoveLocal(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove local path %q: %w", path, err)
	}
	return nil
}

func RenameLocal(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("rename local path %q to %q: %w", oldPath, newPath, err)
	}
	return nil
}

func MkdirLocal(path string) error {
	if err := os.Mkdir(path, 0o755); err != nil {
		return fmt.Errorf("create local directory %q: %w", path, err)
	}
	return nil
}
