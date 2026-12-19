package backend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// updateGateWorld is a gate over private state whose daemon is a script of answers.
type updateGateWorld struct {
	t                      *testing.T
	g                      *Gate
	drain                  *updateDrain
	paused                 bool
	status                 string
	snapshotErr, resumeErr error
	calls                  []string
	now                    time.Time
}

func newUpdateGateWorld(t *testing.T) *updateGateWorld {
	t.Helper()
	g := testGate(t)
	w := &updateGateWorld{t: t, g: g, now: time.Now().UTC().Truncate(time.Second)}
	g.queueControl = func(operation string, payload Object) (Object, error) {
		w.calls = append(w.calls, operation)
		if operation == "resume" && w.resumeErr != nil {
			return nil, w.resumeErr
		}
		if operation == "snapshot" {
			status := "Running"
			if w.paused {
				status = "Paused"
			}
			if w.status != "" {
				status = w.status
			}
			if w.snapshotErr != nil {
				return nil, w.snapshotErr
			}
			return Object{"groups": Object{"default": Object{"status": status}}}, nil
		}
		return Object{}, nil
	}
	w.drain = newUpdateDrain(g)
	w.drain.now = func() time.Time { return w.now }
	return w
}

// lapse makes the gate's drain end in the past, as if its time had run out while the gate waited.
func (w *updateGateWorld) lapse() {
	w.t.Helper()
	past := w.now.Add(-time.Hour).Format(time.RFC3339)
	for path, value := range map[string]Object{drainPath(w.g): {"until": past}, updateDrainMarker(w.g): {"drainUntil": past, "wasPaused": false}} {
		if err := WritePrivate(path, value); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *updateGateWorld) called(operation string) bool {
	for _, call := range w.calls {
		if call == operation {
			return true
		}
	}
	return false
}

func (w *updateGateWorld) fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestUpdateGateDrainIsBegunRecordedAndReleased(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), io.Discard)
	until, draining, err := drainUntil(w.g)
	if err != nil || !draining {
		t.Fatalf("no drain: %v %v", draining, err)
	}
	if want := drainExpiry(w.now, updateGateDrain); !until.Equal(want) {
		t.Fatalf("the drain ends %v, want %v", until, want)
	}
	record := w.drain.record()
	if record == nil || !record.until.Equal(until) || record.wasPaused {
		t.Fatalf("marker %+v", record)
	}
	w.drain.release(io.Discard)
	if _, draining, _ := drainUntil(w.g); draining {
		t.Fatal("release left the drain")
	}
	if w.fileExists(updateDrainMarker(w.g)) || !w.called("resume") {
		t.Fatalf("release left the marker or did not resume: %v", w.calls)
	}
}

func TestUpdateGateReleaseKeepsAQueueThatWasPaused(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.paused = true
	w.drain.begin(context.Background(), io.Discard)
	if record := w.drain.record(); record == nil || !record.wasPaused {
		t.Fatalf("marker %+v", record)
	}
	w.calls = nil
	w.drain.release(io.Discard)
	if w.called("resume") {
		t.Fatal("release resumed a queue the operator had paused")
	}
	if _, draining, _ := drainUntil(w.g); draining {
		t.Fatal("release left the drain")
	}
}

func TestUpdateGateNeverReleasesAnOperatorsDrain(t *testing.T) {
	w := newUpdateGateWorld(t)
	until := drainExpiry(w.now, 90*time.Minute)
	if err := WritePrivate(drainPath(w.g), Object{"until": until.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	w.drain.begin(context.Background(), io.Discard)
	if w.fileExists(updateDrainMarker(w.g)) {
		t.Fatal("the gate claimed a drain it did not begin")
	}
	w.drain.release(io.Discard)
	if got, draining, _ := drainUntil(w.g); !draining || !got.Equal(until) {
		t.Fatal("release lifted a drain that was not its own")
	}
	// A drain the gate began that the operator replaced is theirs from then on.
	w2 := newUpdateGateWorld(t)
	w2.drain.begin(context.Background(), io.Discard)
	replacement := drainExpiry(w2.now, 8*time.Hour)
	if err := WritePrivate(drainPath(w2.g), Object{"until": replacement.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if !w2.drain.keepClosed(context.Background(), io.Discard) || w2.fileExists(updateDrainMarker(w2.g)) {
		t.Fatal("a replaced drain stayed the gate's")
	}
	w2.drain.release(io.Discard)
	if _, draining, _ := drainUntil(w2.g); !draining {
		t.Fatal("release lifted a replaced drain")
	}
}

func TestUpdateGateKeepClosedFollowsTheDrain(t *testing.T) {
	w := newUpdateGateWorld(t)
	w.drain.begin(context.Background(), io.Discard)
	// Lifted on purpose: intake stays open and the marker goes.
	if err := os.Remove(drainPath(w.g)); err != nil {
		t.Fatal(err)
	}
	if w.drain.keepClosed(context.Background(), io.Discard) {
		t.Fatal("a drain lifted on purpose was closed again")
	}
	if w.fileExists(updateDrainMarker(w.g)) || w.fileExists(drainPath(w.g)) {
		t.Fatal("keepClosed brought the drain back")
	}
	// Lapsed: closed again.
	w.drain.begin(context.Background(), io.Discard)
	w.lapse()
	if !w.drain.keepClosed(context.Background(), io.Discard) {
		t.Fatal("a lapsed drain was left open")
	}
	if record := w.drain.record(); record == nil || !record.until.After(w.now) {
		t.Fatalf("the lapsed drain was not begun again: %+v", record)
	}
}

type updateGateRun struct {
	lines  []updateGateLine
	sleeps []time.Duration
}

func (w *updateGateWorld) gate(r *updateGateRun, prepare func(context.Context) (bool, error)) *updateGate {
	return &updateGate{
		g: w.g, drain: w.drain, prepare: prepare, daemonless: func() bool { return false }, log: io.Discard,
		emit: func(line updateGateLine) { r.lines = append(r.lines, line) },
		sleep: func(_ context.Context, d time.Duration) error {
			r.sleeps = append(r.sleeps, d)
			return nil
		},
	}
}

func phases(lines []updateGateLine) string {
	names := []string{}
	for _, line := range lines {
		names = append(names, line.Phase)
	}
	return strings.Join(names, " ")
}

func TestUpdateGateRetriesARefusalEveryMinuteAndKeepsTheDrainClosed(t *testing.T) {
	w := newUpdateGateWorld(t)
	r := &updateGateRun{}
	refusals := 0
	gate := w.gate(r, func(context.Context) (bool, error) {
		if refusals++; refusals <= 2 {
			// The drain lapsed while the gate waited; the next round closes it again.
			w.lapse()
			return false, errors.New("Jobs are still starting; dispatch resumed, try again shortly")
		}
		return true, nil
	})
	if err := gate.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := phases(r.lines); got != "draining waiting waiting ready" {
		t.Fatalf("phases %q", got)
	}
	if r.lines[1].Message != updateGateWait {
		t.Fatalf("the waiting line says %q", r.lines[1].Message)
	}
	if last := r.lines[3]; last.Adoptable == nil || !*last.Adoptable {
		t.Fatalf("ready line %+v", last)
	}
	if len(r.sleeps) != 2 || r.sleeps[0] != time.Minute || r.sleeps[1] != time.Minute {
		t.Fatalf("retries every %v", r.sleeps)
	}
	if record := w.drain.record(); record == nil || !record.until.After(w.now) {
		t.Fatalf("the lapsed drain was not closed again while the gate waited: %+v", record)
	}
	// The line is JSON a shell can read.
	raw, err := json.Marshal(r.lines[3])
	if err != nil || string(raw) != `{"phase":"ready","adoptable":true}` {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestUpdateGateWithoutADaemonIsReadyAtOnceAndWritesNoMarker(t *testing.T) {
	w := newUpdateGateWorld(t)
	r := &updateGateRun{}
	prepared := false
	gate := w.gate(r, func(context.Context) (bool, error) { prepared = true; return true, nil })
	gate.daemonless = func() bool { return true }
	if err := gate.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := phases(r.lines); got != "draining ready" || prepared {
		t.Fatalf("phases %q, prepared %v", got, prepared)
	}
	if ready := r.lines[1]; ready.Adoptable == nil || *ready.Adoptable || !strings.Contains(ready.Message, "paused") {
		t.Fatalf("ready %+v", ready)
	}
	if w.fileExists(updateDrainMarker(w.g)) || w.fileExists(drainPath(w.g)) || len(w.calls) != 0 {
		t.Fatalf("a gate with no daemon changed the queue: %v", w.calls)
	}
}

func TestUpdateGateCancellationKeepsTheDrainForTheCancelCommand(t *testing.T) {
	w := newUpdateGateWorld(t)
	r := &updateGateRun{}
	ctx, cancel := context.WithCancel(context.Background())
	gate := w.gate(r, func(context.Context) (bool, error) { return false, errors.New("starting jobs") })
	gate.sleep = func(ctx context.Context, d time.Duration) error { cancel(); return ctx.Err() }
	if err := gate.run(ctx); err == nil {
		t.Fatal("a cancelled gate reported success")
	}
	if got := phases(r.lines); got != "draining waiting cancelled" {
		t.Fatalf("phases %q", got)
	}
	if w.drain.record() == nil {
		t.Fatal("cancelling the run released a drain that `cancel` releases")
	}
}
