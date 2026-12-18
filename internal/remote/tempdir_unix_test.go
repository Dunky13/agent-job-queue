//go:build unix

package remote

import (
	"os"
	"testing"
)

// shortTemporaryRoot keeps socket paths under the platform limit.
const shortTemporaryRoot = "/tmp"

// setMode is chmod for fixtures that make a file or directory unsafe or read-only.
func setMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// accessDeniedText is how the platform words a refused write.
const accessDeniedText = "permission denied"

// symlinkOrSkip makes a symbolic link and reports whether it exists.
func symlinkOrSkip(t *testing.T, target, link string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return true
}
