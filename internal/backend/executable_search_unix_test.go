//go:build !windows

package backend

import (
	"slices"
	"testing"
)

// POSIX: an empty PATH entry is the working directory, and only a slash makes a command a path.
func TestSearchDirectoriesKeepsEmptyEntriesAsTheWorkingDirectory(t *testing.T) {
	if got := searchDirectories("/a::/b:"); !slices.Equal(got, []string{"/a", ".", "/b", "."}) {
		t.Errorf("directories %q", got)
	}
	if !hasPathSeparator("sub/tool") || hasPathSeparator("tool") || hasPathSeparator(`C:tool`) {
		t.Error("only a slash names a path on Unix")
	}
}
