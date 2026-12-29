package filexfer

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// ValidateEntryName verifies that name is a single safe path component across
// Unix and Windows filesystems.
func ValidateEntryName(name string) error {
	if name == "" {
		return errors.New("entry name is required")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("entry name %q must be a single path segment", name)
	}
	if strings.ContainsRune(name, '\x00') {
		return fmt.Errorf("entry name %q must not contain NUL bytes", name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("entry name %q must not contain path separators", name)
	}
	if filepath.VolumeName(name) != "" || hasWindowsDrivePrefix(name) {
		return fmt.Errorf("entry name %q must not contain a volume prefix", name)
	}
	return nil
}

func hasWindowsDrivePrefix(name string) bool {
	if len(name) < 2 || name[1] != ':' {
		return false
	}
	c := name[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func downloadDestinationRoot(localPath string) (rootDir, targetRel string, err error) {
	if localPath == "" {
		return "", "", errors.New("local destination path is required")
	}
	if strings.ContainsRune(localPath, '\x00') {
		return "", "", fmt.Errorf("local destination path %q must not contain NUL bytes", localPath)
	}
	if err := ValidateEntryName(filepath.Base(localPath)); err != nil {
		return "", "", fmt.Errorf("invalid local destination %q: %w", localPath, err)
	}

	cleanPath := filepath.Clean(localPath)
	targetRel = filepath.Base(cleanPath)
	if err := ValidateEntryName(targetRel); err != nil {
		return "", "", fmt.Errorf("invalid local destination %q: %w", localPath, err)
	}
	return filepath.Dir(cleanPath), targetRel, nil
}

func joinDownloadRel(targetRootRel, parentRel, name string) (string, error) {
	if err := ValidateEntryName(name); err != nil {
		return "", err
	}
	nextRel := filepath.Join(parentRel, name)
	if !isWithinDownloadRoot(targetRootRel, nextRel) {
		return "", fmt.Errorf("download path %q escapes destination root %q", nextRel, targetRootRel)
	}
	return nextRel, nil
}

func isWithinDownloadRoot(targetRootRel, rel string) bool {
	if targetRootRel == "" || rel == "" || !filepath.IsLocal(rel) {
		return false
	}
	relFromTarget, err := filepath.Rel(targetRootRel, rel)
	if err != nil {
		return false
	}
	if relFromTarget == ".." || strings.HasPrefix(relFromTarget, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func validateDownloadSymlinkTarget(targetRootRel, linkDstRel, linkTarget string) error {
	if !isWithinDownloadRoot(targetRootRel, linkDstRel) {
		return fmt.Errorf("symlink path %q escapes download root %q", linkDstRel, targetRootRel)
	}
	relFromTarget, err := filepath.Rel(targetRootRel, linkDstRel)
	if err != nil {
		return fmt.Errorf("resolve symlink path %q: %w", linkDstRel, err)
	}
	relSlash := filepath.ToSlash(relFromTarget)
	if relSlash == "." || relSlash == ".." || strings.HasPrefix(relSlash, "../") {
		return fmt.Errorf("symlink path %q escapes download root %q", linkDstRel, targetRootRel)
	}

	if linkTarget == "" {
		return errors.New("symlink target is empty")
	}
	if strings.ContainsRune(linkTarget, '\x00') {
		return fmt.Errorf("symlink target %q must not contain NUL bytes", linkTarget)
	}
	if filepath.IsAbs(linkTarget) ||
		filepath.VolumeName(linkTarget) != "" ||
		hasWindowsDrivePrefix(linkTarget) ||
		strings.HasPrefix(linkTarget, "/") ||
		strings.HasPrefix(linkTarget, `\`) {
		return fmt.Errorf("symlink target %q must be relative to the download root", linkTarget)
	}

	slashTarget := strings.ReplaceAll(linkTarget, `\`, "/")
	resolved := path.Clean(path.Join(path.Dir(relSlash), slashTarget))
	if resolved == ".." || strings.HasPrefix(resolved, "../") || path.IsAbs(resolved) {
		return fmt.Errorf("symlink target %q escapes download root", linkTarget)
	}
	return nil
}
