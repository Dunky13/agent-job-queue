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

// ProfileStore.connection is the other history opener (the session above is the scheduler's); it opens the same file.
func TestWindowsProfileStoreConnectionOpensItsHistoryByFileURI(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := privateDirectory(state); err != nil {
		t.Fatal(err)
	}
	store, err := NewProfileStore(state, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.connection(false, func(profileSQL) error { return nil }); err != nil {
		t.Fatalf("the resource history does not open for reading: %v", err)
	}
	if err := store.connection(true, func(profileSQL) error { return nil }); err != nil {
		t.Fatalf("the resource history does not open for writing: %v", err)
	}
}

// queueReadOnlyStore answers "what became of my job" when the daemon cannot. Before it used sqlitePath it failed on
// Windows, so every caller was told its job "may still be running".
func TestWindowsQueueStoreOpensReadOnlyByFileURI(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := privateDirectory(state); err != nil {
		t.Fatal(err)
	}
	created, err := openQueueStore(state, true)
	if err != nil {
		t.Fatal(err)
	}
	created.close()
	store, err := queueReadOnlyStore(&Gate{State: state})
	if err != nil {
		t.Fatalf("the queue store does not open read-only: %v", err)
	}
	store.close()
	if _, _, ok := queueStoredOutcome(&Gate{State: state}, 1, "0123456789abcdef0123456789abcdef"); ok {
		t.Error("a job that was never stored has an outcome")
	}
}
