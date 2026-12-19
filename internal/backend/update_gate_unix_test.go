//go:build unix

package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A give-up cancels its prepare session for good on the daemon, so the retry after it needs a session of
// its own: against a real daemon, a starting row, a give-up, the row finishing, then the retry is ready.
func TestUpdateGateRetryAfterAGiveUpReachesReady(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, s, clock, _ := corruptedDaemon(t)
	d.now = func() time.Time { return clock.now }
	starting := transitionCommand(t, s, 0, "starting")
	if _, err := updatePrepareAttempt(context.Background(), d.control, 0); err == nil {
		t.Fatal("a starting row must refuse the first attempt")
	}
	if err := d.finish(starting, 125); err != nil {
		t.Fatal(err)
	}
	adoptable, err := updatePrepareAttempt(context.Background(), d.control, time.Minute)
	if err != nil || !adoptable {
		t.Fatalf("the retry after a give-up was refused: %v %v", adoptable, err)
	}
}

// Permissions and links only mean something where the file system has them.
func TestUpdateGateRejectsMarkersOthersCanReachOrLink(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), os.Stderr)
	marker := updateDrainMarker(w.g)
	good, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(marker, 0o644); err != nil {
		t.Fatal(err)
	}
	if w.drain.record() != nil {
		t.Error("a marker readable by others was accepted")
	}
	if err := os.Chmod(marker, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if w.drain.record() != nil {
		t.Error("a marker in a directory others can read was accepted")
	}
	if err := os.Chmod(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, good, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(marker)
	if err := os.Symlink(target, marker); err != nil {
		t.Fatal(err)
	}
	if w.drain.record() != nil {
		t.Error("a marker that is a symbolic link was followed")
	}
}
