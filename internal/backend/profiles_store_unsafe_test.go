package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A history file that fails the check says which file and which property, since the
// sidecar files appear and go as other processes write, and a bare refusal says neither.
func TestUnsafeHistoryFileNamesTheFileAndTheProperty(t *testing.T) {
	for name, tc := range map[string]struct {
		make func(path string) error
		want string
	}{
		"symlinked journal": {func(path string) error { return os.Symlink(path, path+"-journal") }, "history.sqlite3-journal is not a regular file"},
		"hard-linked journal": {func(path string) error {
			if err := createExclusive(path+"-journal", false); err != nil {
				return err
			}
			return os.Link(path+"-journal", path+"-journal-other")
		}, "history.sqlite3-journal has 2 links"},
		"hard-linked database": {func(path string) error { return os.Link(path, path+"-other") }, "history.sqlite3 has 2 links"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.sqlite3")
			// Created the way the store creates it, so on Windows it is private and the property under test is the one that fails.
			if err := createExclusive(path, false); err != nil {
				t.Fatal(err)
			}
			if err := tc.make(path); err != nil {
				t.Fatal(err)
			}
			err := (&ProfileStore{path: path}).checkFiles()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the refusal does not name the file and the property: %v", err)
			}
		})
	}
}

// SQLite retires its journal after each commit, and a pathname lookup can race that
// unlink and report a retired inode with no links. The check must not refuse that, as
// the queue store's does not.
func TestProfileFilesDuringJournalRetirement(t *testing.T) {
	g := testGate(t)
	store, err := NewProfileStore(g.State, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	done := make(chan error, 1)
	go func() {
		for range 1000 {
			if err := store.connection(true, func(c profileSQL) error {
				_, e := c.ExecContext(profileContext, "PRAGMA user_version=1")
				return e
			}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	var observed error
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if observed != nil {
				t.Fatal(observed)
			}
			return
		default:
			if err := store.checkFiles(); err != nil && observed == nil {
				observed = err
			}
		}
	}
}
