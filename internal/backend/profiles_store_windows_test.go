//go:build windows

package backend

import (
	"path/filepath"
	"testing"
)

// The resource scheduler exited with code 125 under supervise on Windows, "Cannot safely access resource history":
// the history database was opened through a file URI built from a bare drive path. It opens through the same
// sqlitePath as the queue database now.
func TestWindowsProfileStoreOpensItsHistoryByFileURI(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := privateDirectory(state); err != nil {
		t.Fatal(err)
	}
	store, err := NewProfileStore(state, false)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.openSession(true)
	if err != nil {
		t.Fatalf("the resource history does not open: %v", err)
	}
	session.Close()
}
