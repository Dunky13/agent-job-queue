package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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

// Drain operations of the flow exclude each other: no two are ever inside at once.
func TestUpdateGateDrainLockExcludes(t *testing.T) {
	w := newUpdateGateWorld(t)
	var inside, overlaps atomic.Int32
	var group sync.WaitGroup
	for range 6 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 20 {
				unlock, err := updateGateLock(w.g)
				if err != nil {
					t.Error(err)
					return
				}
				if inside.Add(1) != 1 {
					overlaps.Add(1)
				}
				runtime.Gosched() // gives another goroutine the chance to overlap
				inside.Add(-1)
				unlock()
			}
		}()
	}
	group.Wait()
	if overlaps.Load() != 0 {
		t.Fatalf("%d drain operations overlapped", overlaps.Load())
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

// writeMarker replaces the marker with exactly text, owner-only like the real one.
func (w *updateGateWorld) writeMarker(text string) {
	w.t.Helper()
	marker := updateDrainMarker(w.g)
	temporary := marker + ".raw"
	file, err := createTemporary(temporary)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err = file.WriteString(text); err == nil {
		err = file.Close()
	}
	if err != nil {
		w.t.Fatal(err)
	}
	_ = os.Remove(marker)
	if err := os.Rename(temporary, marker); err != nil {
		w.t.Fatal(err)
	}
}

func TestUpdateGateRejectsHostileMarkers(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), io.Discard)
	good := w.drain.record()
	if good == nil {
		t.Fatal("no marker to start from")
	}
	until := good.until.Format(time.RFC3339)
	for name, text := range map[string]string{
		"an unknown key":                    `{"drainUntil":"` + until + `","wasPaused":false,"session":"","extra":1}`,
		"a duplicate key":                   `{"drainUntil":"` + until + `","wasPaused":false,"wasPaused":true,"session":""}`,
		"a missing key":                     `{"drainUntil":"` + until + `","session":""}`,
		"a legacy marker with an extra key": `{"drainUntil":"` + until + `","wasPaused":false,"extra":1}`,
		"garbage":                           "not json",
	} {
		w.writeMarker(text)
		if w.drain.record() != nil {
			t.Errorf("a marker with %s was accepted", name)
		}
	}
	w.writeMarker(`{"drainUntil":"` + until + `","wasPaused":false,"session":"s"}`)
	if record := w.drain.record(); record == nil || record.session != "s" {
		t.Fatalf("a well-formed marker was refused: %+v", record)
	}
}

// An operator's undrain during the wait ends the gate's drain for the session: later retries never close it again.
func TestUpdateGateDoesNotDrainAgainAfterAnOperatorLiftedIt(t *testing.T) {
	w := newUpdateGateWorld(t)
	r := &updateGateRun{}
	attempts := 0
	gate := w.gate(r, func(context.Context) (bool, error) {
		attempts++
		if attempts == 2 {
			// The operator undrains between the second and third attempt.
			if err := os.Remove(drainPath(w.g)); err != nil {
				t.Error(err)
			}
		}
		if attempts <= 3 {
			return false, errors.New("starting jobs")
		}
		return true, nil
	})
	if err := gate.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.fileExists(drainPath(w.g)) || w.fileExists(updateDrainMarker(w.g)) {
		t.Fatalf("the gate closed intake again after an operator lifted it (attempts %d)", attempts)
	}
}

// A cancel for an earlier session leaves a newer session's drain alone.
func TestUpdateGateCancelOfAnEarlierSessionLeavesTheNewerDrain(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.session = "newer"
	w.drain.begin(context.Background(), io.Discard)
	code, err := UpdateGateMain(w.g, []string{"cancel", "--session", "earlier"})
	if code != 0 || err != nil {
		t.Fatalf("%d %v", code, err)
	}
	if record := w.drain.record(); record == nil || record.session != "newer" || !w.fileExists(drainPath(w.g)) {
		t.Fatal("a cancel for an earlier session released the newer session's drain")
	}
	if code, err = UpdateGateMain(w.g, []string{"cancel", "--session", "newer"}); code != 0 || err != nil {
		t.Fatalf("%d %v", code, err)
	}
	if w.fileExists(drainPath(w.g)) || w.fileExists(updateDrainMarker(w.g)) {
		t.Fatal("a cancel for its own session left the drain")
	}
}

// A run that is cancelled stops polling at once, without waiting out the prepare.
func TestUpdateGatePrepareStopsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	control := func(op string) (Object, error) {
		calls++
		if calls == 2 {
			cancel()
		}
		return Object{"ready": false}, nil
	}
	code, err := prepareUntilReadyContext(ctx, control, time.Hour, io.Discard)
	if code != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("%d %v", code, err)
	}
	if calls != 2 {
		t.Fatalf("the poll went on after the context ended: %d calls", calls)
	}
}

// The marker the Swift gate wrote before this build, byte for byte as JSONEncoder encodes QueueUpdateDrainRecord
// (two keys, no session): the first update onto this build must still release the drain it began.
func TestUpdateGateReleasesTheMarkerTheSwiftGateWrote(t *testing.T) {
	for name, test := range map[string]struct {
		wasPaused  bool
		wantResume bool
	}{"running": {false, true}, "paused": {true, false}} {
		t.Run(name, func(t *testing.T) {
			w := newUpdateGateWorld(t)
			until := drainExpiry(w.now, updateGateDrain)
			if err := WritePrivate(drainPath(w.g), Object{"until": until.Format(time.RFC3339)}); err != nil {
				t.Fatal(err)
			}
			w.writeMarker(fmt.Sprintf(`{"drainUntil":%q,"wasPaused":%t}`, until.Format(time.RFC3339), test.wasPaused))
			if record := w.drain.record(); record == nil || record.session != "" || record.wasPaused != test.wasPaused {
				t.Fatalf("the legacy marker was not accepted: %+v", record)
			}
			// A cancel that names a session leaves a drain no session began alone.
			if code, err := UpdateGateMain(w.g, []string{"cancel", "--session", "new"}); code != 0 || err != nil || !w.fileExists(drainPath(w.g)) {
				t.Fatalf("a cancel for a session released a legacy drain: %d %v", code, err)
			}
			w.calls = nil
			if code, err := UpdateGateMain(w.g, []string{"release"}); code != 0 || err != nil {
				t.Fatalf("%d %v", code, err)
			}
			if w.fileExists(drainPath(w.g)) || w.fileExists(updateDrainMarker(w.g)) {
				t.Fatal("the legacy drain was not released")
			}
			if w.called("resume") != test.wantResume {
				t.Fatalf("resume called %v, want %v (keep-paused must be honoured): %v", w.called("resume"), test.wantResume, w.calls)
			}
		})
	}
}
