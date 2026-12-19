package backend

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func restartBuildInfo(t *testing.T, home string, build int) {
	t.Helper()
	dir := filepath.Join(home, ".local/share/agent-heavy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"schemaVersion":1,"repository":"Dunky13/agent-job-queue","version":"0.1.0","commit":"%s","build":%d}`, strings.Repeat("a", 40), build)
	if err := os.WriteFile(filepath.Join(dir, "build-info.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *daemonFixture) setBuild(build int) {
	restartBuildInfo(f.t, filepath.Join(f.root, "home"), build)
}

func (f *daemonFixture) markerPath() string { return updateRestartPath(f.gate) }

func (f *daemonFixture) jobRow(id int) queueJob {
	f.t.Helper()
	s, err := openQueueStore(f.gate.State, false)
	if err != nil {
		f.t.Fatal(err)
	}
	defer s.close()
	j, err := s.job(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

// Dispatch stays stopped for as many ticks as are observed, not for a sleep.
func TestUpdateRestartPreparedDaemonStartsNothingUntilCancelled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, s, _, _ := corruptedDaemon(t)
	queued := transitionCommand(t, s, 0, "queued")
	if _, err := d.control("prepare-restart", nil); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		corruptedTick(t, d)
	}
	if got := transitionRow(t, s, queued.id); got.phase != "queued" {
		t.Fatalf("a prepared daemon must not start queued jobs, row is %s", got.phase)
	}
	if _, err := d.control("cancel-restart", nil); err != nil || !d.restartUntil.IsZero() {
		t.Fatalf("cancel must resume dispatch: %v", err)
	}
}

// A re-adopted worker that dies hours later is an ordinary loss, not a loss during the update.
func TestUpdateRestartAdoptedSetIsClearedAfterTheFirstTick(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid, _ := liveWorker(t)
	running := runningWithWorker(t, s, 0, worker)
	if err := d.noteAdopted(); err != nil || !d.adopted[running.id] {
		t.Fatalf("the running row must be recorded as adopted: %v %v", d.adopted, err)
	}
	corruptedTick(t, d)
	d.finishAdoption()
	if len(d.adopted) != 0 {
		t.Fatalf("finishing the adoption must forget the adopted rows: %v", d.adopted)
	}
	if err := signalProcessGroup(pgid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		corruptedTick(t, d)
		return transitionRow(t, s, running.id).phase != "running"
	})
	if log, err := os.ReadFile(d.g.LogPathFromTask(running.id, running.task)); err == nil && strings.Contains(string(log), "lost during update") {
		t.Fatalf("a worker lost after the adoption must not be blamed on the update: %q", log)
	}
}

// A prepare that arrives before the new daemon's first tick would be cancelled by finishAdoption.
func TestUpdateRestartPrepareRefusedUntilAdoptionFinishes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, _, _, _ := corruptedDaemon(t)
	if err := d.noteAdopted(); err != nil {
		t.Fatal(err)
	}
	result, err := d.control("prepare-restart", nil)
	if err != nil || result["ready"] != false || result["adopting"] != true || !d.restartUntil.IsZero() {
		t.Fatalf("prepare must be refused without stopping dispatch while adopting: %v %v", result, err)
	}
	// A cancel must neither remove the adoption marker nor end the adoption.
	if err = WritePrivate(updateRestartPath(d.g), Object{"version": updateRestartVersion}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.control("cancel-restart", nil); err != nil || d.adopted == nil || !fileExistsPath(updateRestartPath(d.g)) {
		t.Fatalf("cancel must leave an adoption alone: %v", err)
	}
	corruptedTick(t, d)
	d.finishAdoption()
	if fileExistsPath(updateRestartPath(d.g)) {
		t.Fatal("finishing the adoption must remove the marker")
	}
	if result, err = d.control("prepare-restart", nil); err != nil || result["ready"] != true {
		t.Fatalf("prepare must succeed once adoption has finished: %v %v", result, err)
	}
}

func fileExistsPath(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestUpdateRestartPrepareRefusalNamesAdoption(t *testing.T) {
	adopting := func(string) (Object, error) { return Object{"ready": false, "adopting": true}, nil }
	if _, err := prepareUntilReady(adopting, 0, io.Discard); err == nil || !strings.Contains(err.Error(), "resuming after an update") {
		t.Fatalf("an adoption in progress needs its own message: %v", err)
	}
}

// A prepare poll that reaches the daemon after its session was cancelled must not arm the restart again, which
// would hold dispatch for ten minutes. A new prepare call is a new session and still arms it.
func TestUpdateRestartLatePrepareAfterCancelDoesNotRearm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, _, _, _ := corruptedDaemon(t)
	if result, err := d.control("prepare-restart", Object{"session": "first"}); err != nil || result["ready"] != true || d.restartUntil.IsZero() {
		t.Fatalf("prepare must arm the restart: %v %v", result, err)
	}
	if _, err := d.control("cancel-restart", Object{"session": "first"}); err != nil {
		t.Fatal(err)
	}
	result, err := d.control("prepare-restart", Object{"session": "first"})
	if err != nil || result["ready"] != false || result["cancelled"] != true || !d.restartUntil.IsZero() || fileExistsPath(updateRestartPath(d.g)) {
		t.Fatalf("a late poll of a cancelled session must not arm the restart: %v %v", result, err)
	}
	if result, err = d.control("prepare-restart", Object{"session": "second"}); err != nil || result["ready"] != true || d.restartUntil.IsZero() {
		t.Fatalf("a new prepare call must still arm the restart: %v %v", result, err)
	}
	var ops []string
	cancelled := func(op string) (Object, error) {
		ops = append(ops, op)
		return Object{"ready": false, "cancelled": true}, nil
	}
	if code, err := prepareUntilReady(cancelled, time.Minute, io.Discard); code != 1 || err == nil || !strings.Contains(err.Error(), "cancelled") || !slices.Equal(ops, []string{"prepare-restart"}) {
		t.Fatalf("a cancelled session must end the prepare call without another cancel: %d %v %v", code, err, ops)
	}
}
