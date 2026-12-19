//go:build linux

package backend

import (
	"context"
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

// A refusal is not for one try: setup next keeps asking while the holder is there, and says none once it is gone.
func TestSetupNextKeepsRefusingWhileAnUnownedHolderExists(t *testing.T) {
	state := t.TempDir()
	file, err := os.OpenFile(filepath.Join(state, "queue-daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	facts := setupFacts{account: "Linux", guard: func() error { return setupGuard(state) }}
	for try := 1; try <= 2; try++ {
		result, err := decideSetupNext(context.Background(), facts)
		if err != nil || result.Action != setupAsk || len(result.Issues) != 1 || result.Issues[0].ID != "queue-holder" {
			t.Fatalf("try %d: want a standing question, got %+v, %v", try, result, err)
		}
	}
	file.Close()
	if result, err := decideSetupNext(context.Background(), facts); err != nil || result.Action != setupNone {
		t.Fatalf("with the holder gone, want none, got %+v, %v", result, err)
	}
}
