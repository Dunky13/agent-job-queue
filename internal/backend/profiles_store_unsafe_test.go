package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A history file that fails the check says which file and which property, since the
// sidecar files appear and go as other processes write, and a bare refusal says neither.
func TestUnsafeHistoryFileNamesTheFileAndTheProperty(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs a privilege a runner may not have")
	}
	directory := t.TempDir()
	path := filepath.Join(directory, "history.sqlite3")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+"-journal"); err != nil {
		t.Fatal(err)
	}
	err := (&ProfileStore{path: path}).checkFiles()
	if err == nil || !strings.Contains(err.Error(), "history.sqlite3-journal is not a regular file") {
		t.Fatalf("the refusal does not name the file and the property: %v", err)
	}
}
