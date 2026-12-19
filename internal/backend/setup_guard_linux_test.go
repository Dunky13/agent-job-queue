//go:build linux

package backend

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A lock held by a process outside the package chain, here this test binary, refuses setup; a free lock does not.
func TestSetupGuardRefusesAnUnownedHolder(t *testing.T) {
	state := t.TempDir()
	if err := setupGuard(state); err != nil {
		t.Fatalf("no lock is held, yet setup was refused: %v", err)
	}
	lock := filepath.Join(state, "queue-daemon.lock")
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	err = setupGuard(state)
	if err == nil || !strings.Contains(err.Error(), "queue-daemon.lock") {
		t.Fatalf("an unowned holder must refuse setup naming the lock, got %v", err)
	}
}
