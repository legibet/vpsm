package filexfer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExistsLocal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write sample file: %v", err)
	}

	exists, err := ExistsLocal(filePath)
	if err != nil {
		t.Fatalf("exists local file: %v", err)
	}
	if !exists {
		t.Fatalf("expected %q to exist", filePath)
	}

	exists, err = ExistsLocal(dir)
	if err != nil {
		t.Fatalf("exists local dir: %v", err)
	}
	if !exists {
		t.Fatalf("expected %q to exist", dir)
	}

	missingPath := filepath.Join(dir, "missing.txt")
	exists, err = ExistsLocal(missingPath)
	if err != nil {
		t.Fatalf("exists local missing path: %v", err)
	}
	if exists {
		t.Fatalf("expected %q to not exist", missingPath)
	}

	invalidPath := filepath.Join(dir, "bad\x00name")
	exists, err = ExistsLocal(invalidPath)
	if err == nil {
		t.Fatalf("expected error for invalid path %q, got exists=%v", invalidPath, exists)
	}
	if exists {
		t.Fatalf("expected exists=false on stat error for %q", invalidPath)
	}
}
