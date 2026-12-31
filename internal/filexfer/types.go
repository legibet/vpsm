package filexfer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Entry struct {
	Name     string
	Path     string
	IsDir    bool
	IsHidden bool
	IsParent bool
	Mode     os.FileMode
	Size     int64
	ModTime  time.Time
}

func EntryFromFileInfo(fullPath string, info os.FileInfo) Entry {
	name := info.Name()
	return Entry{
		Name:     name,
		Path:     fullPath,
		IsDir:    info.IsDir(),
		IsHidden: strings.HasPrefix(name, "."),
		Mode:     info.Mode(),
		Size:     info.Size(),
		ModTime:  info.ModTime(),
	}
}

// ValidateBaseName reports whether name is a single path segment, so joining it
// to a directory cannot leave that directory.
func ValidateBaseName(name string) error {
	if name == "" {
		return errors.New("name is required")
	}
	if name == "." || name == ".." {
		return errors.New("name must be a normal path segment")
	}
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator) {
		return errors.New("name must not contain path separators")
	}
	return nil
}

func ParentEntry(fullPath string) Entry {
	return Entry{
		Name:     "..",
		Path:     fullPath,
		IsDir:    true,
		IsParent: true,
	}
}

func (e Entry) DisplayName() string {
	if e.IsParent {
		return ".."
	}
	if e.IsDir {
		return e.Name + "/"
	}
	return e.Name
}

func SortEntries(entries []Entry) {
	slices.SortStableFunc(entries, func(left, right Entry) int {
		if left.IsParent != right.IsParent {
			if left.IsParent {
				return -1
			}
			return 1
		}
		if left.IsDir != right.IsDir {
			if left.IsDir {
				return -1
			}
			return 1
		}

		if order := strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name)); order != 0 {
			return order
		}

		return strings.Compare(left.Name, right.Name)
	})
}

type TransferProgress struct {
	CurrentPath string
	BytesDone   int64
	BytesTotal  int64
	ItemsDone   int
	ItemsTotal  int
}
