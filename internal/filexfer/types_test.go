package filexfer

import (
	"slices"
	"testing"
)

func TestSortEntries(t *testing.T) {
	t.Parallel()

	entries := []Entry{
		{Name: "zebra.txt", Path: "/a/zebra.txt"},
		{Name: "same.txt", Path: "/first/same.txt"},
		{Name: "Beta", Path: "/a/Beta", IsDir: true},
		{Name: "alpha", Path: "/a/alpha"},
		{Name: "Alpha", Path: "/a/Alpha"},
		{Name: "..", Path: "/a", IsDir: true, IsParent: true},
		{Name: "same.txt", Path: "/second/same.txt"},
		{Name: "alpha", Path: "/a/alpha-dir", IsDir: true},
	}

	SortEntries(entries)

	got := make([]string, len(entries))
	for i, entry := range entries {
		got[i] = entry.Path
	}

	want := []string{
		"/a",
		"/a/alpha-dir",
		"/a/Beta",
		"/a/Alpha",
		"/a/alpha",
		"/first/same.txt",
		"/second/same.txt",
		"/a/zebra.txt",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected sorted order:\n got: %v\nwant: %v", got, want)
	}
}
