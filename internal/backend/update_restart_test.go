package backend

import (
	"errors"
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

func TestUpdateRestartPrepareWaitsForStartingRowsAndTimesOut(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 390)
	d, s, clock, _ := corruptedDaemon(t)
	d.now = func() time.Time { return clock.now }
	starting := transitionCommand(t, s, 0, "starting")
	result, err := d.control("prepare-restart", nil)
	if err != nil || result["ready"] != false || d.restartUntil.IsZero() {
		t.Fatalf("a starting row must delay the marker while dispatch stays stopped: %v %v", result, err)
	}
	if _, err = os.Lstat(updateRestartPath(d.g)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no marker while a row is starting: %v", err)
	}
	if err = d.finish(starting, 125); err != nil {
		t.Fatal(err)
	}
	result, err = d.control("prepare-restart", nil)
	if err != nil || result["ready"] != true || result["adoptable"] != true {
		t.Fatalf("prepare must succeed once nothing is starting: %v %v", result, err)
	}
	if err = updateRestartAdoptable(d.g, clock.now, 390); err == nil || errors.Is(err, os.ErrNotExist) {
		// The marker names this live test process as the daemon that prepared it.
		t.Fatalf("a live preparing daemon must not be adoptable: %v", err)
	}
	clock.advance(updatePrepareTimeout)
	corruptedTick(t, d)
	if !d.restartUntil.IsZero() {
		t.Fatal("ten minutes without a quit must resume dispatch")
	}
	if _, err = os.Lstat(updateRestartPath(d.g)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the timeout must remove the marker: %v", err)
	}
}

func TestUpdateRestartMarkerRules(t *testing.T) {
	g := testGate(t)
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	dead := 99000
	for signalProcess(dead, 0) == nil {
		dead++
	}
	self, err := queueDaemonIdentity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	valid := func() Object {
		return Object{"version": 1, "boot": boot, "daemonPid": dead, "daemonBirth": "Mon Jan  1 00:00:00 2024", "build": 390,
			"preparedAt": now.Format(time.RFC3339Nano), "expiresAt": now.Add(time.Hour).Format(time.RFC3339Nano)}
	}
	cases := []struct {
		name   string
		own    int
		change func(Object)
		ok     bool
	}{
		{"valid", 391, func(Object) {}, true},
		{"same build", 390, func(Object) {}, true},
		{"another boot", 391, func(m Object) { m["boot"] = "00000000-0000-4000-8000-000000000000" }, false},
		{"expired", 391, func(m Object) { m["expiresAt"] = now.Add(-time.Second).Format(time.RFC3339Nano) }, false},
		{"live old daemon", 391, func(m Object) { m["daemonPid"], m["daemonBirth"] = self.PID, self.Birth }, false},
		{"unknown version", 391, func(m Object) { m["version"] = 2 }, false},
		{"extra field", 391, func(m Object) { m["extra"] = true }, false},
		{"unknown daemon build", 0, func(Object) {}, false},
		{"marker build too old", 391, func(m Object) { m["build"] = minimumAdoptableBuild - 1 }, false},
		{"marker build newer than the daemon", 390, func(m Object) { m["build"] = 391 }, false},
		{"no marker build", 391, func(m Object) { delete(m, "build") }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			marker := valid()
			c.change(marker)
			if err := WritePrivate(updateRestartPath(g), marker); err != nil {
				t.Fatal(err)
			}
			if err := updateRestartAdoptable(g, now, c.own); (err == nil) != c.ok {
				t.Fatalf("adoptable = %v, want %v", err, c.ok)
			}
		})
	}
	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "marker.json")
		if err := WritePrivate(target, valid()); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(updateRestartPath(g))
		if err := os.Symlink(target, updateRestartPath(g)); err != nil {
			t.Fatal(err)
		}
		if err := updateRestartAdoptable(g, now, 391); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a symlink must be refused: %v", err)
		}
	})
	t.Run("not private", func(t *testing.T) {
		_ = os.Remove(updateRestartPath(g))
		if err := WritePrivate(updateRestartPath(g), valid()); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(updateRestartPath(g), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := updateRestartAdoptable(g, now, 391); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a marker the account does not keep private must be refused: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		_ = os.Remove(updateRestartPath(g))
		if err := updateRestartAdoptable(g, now, 391); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no marker is not an error to report: %v", err)
		}
	})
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

func TestUpdateRestartPrepareRefusalCancelsAndReportsCancelFailure(t *testing.T) {
	notReady := func(ops *[]string, cancel error) func(string) (Object, error) {
		return func(op string) (Object, error) {
			*ops = append(*ops, op)
			if op == "cancel-restart" {
				return Object{}, cancel
			}
			return Object{"ready": false}, nil
		}
	}
	var ops []string
	if code, err := prepareUntilReady(notReady(&ops, nil), 0, io.Discard); code != 1 || err == nil || !strings.Contains(err.Error(), "dispatch resumed") {
		t.Fatalf("a refused prepare must exit 1 and say dispatch resumed: %d %v", code, err)
	}
	if !slices.Equal(ops, []string{"prepare-restart", "cancel-restart"}) {
		t.Fatalf("the refusal must cancel the restart: %v", ops)
	}
	ops = nil
	code, err := prepareUntilReady(notReady(&ops, errors.New("socket gone")), 0, io.Discard)
	if code != 1 || err == nil || strings.Contains(err.Error(), "dispatch resumed") || !strings.Contains(err.Error(), "socket gone") {
		t.Fatalf("a failed cancel must be reported, not claimed as resumed: %d %v", code, err)
	}
	ops = nil
	failing := func(op string) (Object, error) {
		ops = append(ops, op)
		return nil, errors.New("daemon refused " + op)
	}
	code, err = prepareUntilReady(failing, time.Minute, io.Discard)
	if code != 125 || !slices.Equal(ops, []string{"prepare-restart", "cancel-restart"}) || !strings.Contains(err.Error(), "daemon refused cancel-restart") {
		t.Fatalf("a prepare error must still cancel and report both failures: %d %v %v", code, ops, err)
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
