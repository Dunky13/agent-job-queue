//go:build unix

package backend

import (
	"context"
	"errors"
	"io"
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
	if _, err := updatePrepareAttempt(d.control, 0); err == nil {
		t.Fatal("a starting row must refuse the first attempt")
	}
	if err := d.finish(starting, 125); err != nil {
		t.Fatal(err)
	}
	adoptable, err := updatePrepareAttempt(d.control, time.Minute)
	if err != nil || !adoptable {
		t.Fatalf("the retry after a give-up was refused: %v %v", adoptable, err)
	}
}

// A gate that was cancelled never drains again behind its own release.
func TestUpdateGateCancelledRunNeverDrainsAgain(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), io.Discard)
	w.drain.release(io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.drain.begin(ctx, io.Discard)
	if !w.drain.keepClosed(ctx, io.Discard) {
		t.Fatal("keepClosed reports a lifted drain after a cancel")
	}
	if w.fileExists(drainPath(w.g)) || w.fileExists(updateDrainMarker(w.g)) {
		t.Fatal("a cancelled gate drained again after the release")
	}
}

// Drain operations of the flow exclude each other across processes: while one holds the lock, another waits.
func TestUpdateGateDrainOperationsAreSerialised(t *testing.T) {
	w := newUpdateGateWorld(t)
	unlock, err := updateGateLock(w.g)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		w.drain.begin(context.Background(), io.Discard)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("begin ran while another operation held the lock")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("begin never ran after the lock was released")
	}
}

func TestUpdateGateAnUnknownStatusIsKeptPaused(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.status = "unknown"
	w.drain.begin(context.Background(), io.Discard)
	if record := w.drain.record(); record == nil || !record.wasPaused {
		t.Fatalf("an unknown queue status must be kept paused on release: %+v", record)
	}
}

func TestUpdateGateFailuresLeaveNoMarkerAndReleaseConsumesIt(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.snapshotErr = errors.New("daemon down")
	w.drain.begin(context.Background(), io.Discard)
	if w.fileExists(updateDrainMarker(w.g)) || w.fileExists(drainPath(w.g)) {
		t.Fatal("a failed drain left a marker or a drain")
	}
	w.snapshotErr = nil
	w.drain.begin(context.Background(), io.Discard)
	w.resumeErr = errors.New("daemon down")
	w.drain.release(io.Discard)
	if w.fileExists(updateDrainMarker(w.g)) {
		t.Fatal("a failed undrain must still consume the marker")
	}
}

func TestUpdateGateRejectsHostileMarkers(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), io.Discard)
	marker := updateDrainMarker(w.g)
	good, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	until := w.drain.record().until.Format(time.RFC3339)
	write := func(text string, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(marker)
		if err := os.WriteFile(marker, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(marker, mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"an unknown key":  `{"drainUntil":"` + until + `","wasPaused":false,"extra":1}`,
		"a duplicate key": `{"drainUntil":"` + until + `","wasPaused":false,"wasPaused":true}`,
		"garbage":         "not json",
	} {
		write(text, 0o600)
		if w.drain.record() != nil {
			t.Errorf("a marker with %s was accepted", name)
		}
	}
	write(string(good), 0o644)
	if w.drain.record() != nil {
		t.Error("a marker readable by others was accepted")
	}
	write(string(good), 0o600)
	if w.drain.record() == nil {
		t.Fatal("the same marker with private permissions was refused")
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
