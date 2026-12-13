package backend

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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

// updateFixture is a private daemon whose own build number comes from a private HOME.
func restartFixture(t *testing.T, build int) *daemonFixture {
	t.Helper()
	f := daemonAcceptance(t)
	f.stopDaemon()
	home := filepath.Join(f.root, "home")
	f.environment = append(slices.DeleteFunc(slices.Clone(f.environment), func(s string) bool { return strings.HasPrefix(s, "HOME=") }), "HOME="+home)
	restartBuildInfo(t, home, build)
	queueRestartFixture(t, f)
	return f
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

// prepared drains and prepares like the app's gate, then stops the daemon like the app's quit.
func (f *daemonFixture) prepared() {
	f.t.Helper()
	f.cli("drain").wait(f.t, 0)
	prepare := f.cli("update-restart", "prepare", "--json")
	if out := prepare.wait(f.t, 0); !strings.Contains(out, `"ready":true`) || !strings.Contains(out, `"adoptable":true`) {
		f.t.Fatalf("prepare did not report an adoptable restart: %q", out)
	}
	if !fileExistsPath(f.markerPath()) {
		f.t.Fatal("prepare wrote no marker")
	}
	f.stopDaemon()
}

func TestRealDaemonUpdateRestartReadoptsRunningJobs(t *testing.T) {
	f := restartFixture(t, 390)
	release := filepath.Join(f.root, "release")
	gap, gapped := filepath.Join(f.root, "gap"), filepath.Join(f.root, "gapped")
	script := `echo before; while [ ! -f "$2" ]; do sleep .05; done; echo during; : > "$3"; while [ ! -f "$1" ]; do sleep .05; done; echo after; exit 23`
	running := f.launch("/bin/sh", "-c", script, "fixture", release, gap, gapped)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(running.out.String(), "before") })
	// The queued job records whether it ran before the re-adopted job was released.
	queued := f.launch("/bin/sh", "-c", `[ -f "$1" ] || printf early > queued-early; printf y >> queued-runs; exit 7`, "fixture", release)
	f.waitJobs(2)
	f.prepared()
	running.stderrHas(t, "(drain active); still waiting for job")
	// Spec 10.2: output written while no daemon runs still reaches the waiting caller.
	if err := os.WriteFile(gap, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("gapped") })

	f.setBuild(391)
	queueRestartFixture(t, f)
	fixtureUntil(t, 8*time.Second, func() bool { return !fileExistsPath(f.markerPath()) })
	if status := f.queueStatus(); status == "Paused" {
		t.Fatal("a valid marker must not pause the restarted queue")
	}
	if !strings.Contains(readText(t, filepath.Join(f.root, "daemon.log")), "Resumed after update: 1 running jobs re-adopted") {
		t.Fatalf("the daemon must say what it re-adopted: %q", readText(t, filepath.Join(f.root, "daemon.log")))
	}
	running.stillRunning(t)
	f.cli("undrain").wait(t, 0)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := running.wait(t, 23); out != "before\nduring\nafter\n" {
		t.Fatalf("the caller must receive all output once: %q", out)
	}
	queued.wait(t, 7)
	if f.fileExists("queued-early") {
		t.Fatal("the re-adopted job must count against the limit, so the queued job waits for its release")
	}
	if got := readText(t, filepath.Join(f.root, "queued-runs")); got != "y" {
		t.Fatalf("the queued job must run exactly once: %q", got)
	}
}

func TestRealDaemonUpdateRestartWorkerLostDuringTheGap(t *testing.T) {
	f := restartFixture(t, 390)
	client := f.launch("/bin/sh", "-c", `echo started; sleep 60`)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(client.out.String(), "started") })
	id := f.taskIDs()[0]
	worker := f.jobRow(id).worker
	pgid, ok := integer(worker["pgid"])
	if !ok || pgid <= 1 {
		t.Fatalf("running row has no worker group: %v", worker)
	}
	f.prepared()
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	f.setBuild(391)
	queueRestartFixture(t, f)
	out := client.wait(t, 125)
	if !strings.Contains(out, "worker lost during update") {
		t.Fatalf("the caller must be told why: %q", out)
	}
}

// A marker the new daemon cannot trust leaves today's behaviour: the queue comes up paused.
func TestRealDaemonUpdateRestartUnusableMarkerPauses(t *testing.T) {
	for name, spoil := range map[string]func(f *daemonFixture){
		"another boot": func(f *daemonFixture) {
			value, err := ReadPrivate(f.markerPath())
			if err != nil {
				f.t.Fatal(err)
			}
			value["boot"] = "00000000-0000-4000-8000-000000000000"
			if err = WritePrivate(f.markerPath(), value); err != nil {
				f.t.Fatal(err)
			}
		},
		"build newer than the daemon": func(f *daemonFixture) { f.setBuild(389) },
		"unknown daemon build": func(f *daemonFixture) {
			_ = os.Remove(filepath.Join(f.root, "home/.local/share/agent-heavy/build-info.json"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := restartFixture(t, 390)
			f.launch("/bin/sh", "-c", `while :; do sleep .05; done`)
			f.waitJobs(1)
			fixtureUntil(t, 8*time.Second, func() bool { return f.jobRow(f.taskIDs()[0]).phase == "running" })
			f.prepared()
			spoil(f)
			queueRestartFixture(t, f)
			if status := f.queueStatus(); status != "Paused" {
				t.Fatalf("an unusable marker must pause the restarted queue, got %v", status)
			}
			if fileExistsPath(f.markerPath()) {
				t.Fatal("an unusable marker must be removed")
			}
		})
	}
}

// Prepare stops dispatch until cancelled, and a cancel resumes it.
func TestRealDaemonUpdateRestartCancelResumesDispatch(t *testing.T) {
	f := restartFixture(t, 390)
	release := filepath.Join(f.root, "release")
	first := f.launch("/bin/sh", "-c", `while [ ! -f "$1" ]; do sleep .05; done`, "fixture", release)
	f.waitJobs(1)
	fixtureUntil(t, 8*time.Second, func() bool { return f.jobRow(f.taskIDs()[0]).phase == "running" })
	second := f.launch("/bin/sh", "-c", `[ ! -e "$1" ] || printf early > second-early`, "fixture", f.markerPath())
	f.waitJobs(2)
	f.cli("update-restart", "prepare", "--json").wait(t, 0)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first.wait(t, 0)
	if !fileExistsPath(f.markerPath()) {
		t.Fatal("a prepared daemon must keep its marker")
	}
	f.cli("update-restart", "cancel").wait(t, 0)
	second.wait(t, 0)
	if f.fileExists("second-early") {
		t.Fatal("a prepared daemon must not start queued jobs")
	}
	if fileExistsPath(f.markerPath()) {
		t.Fatal("cancel must remove the marker")
	}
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
	for syscall.Kill(dead, 0) == nil {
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

// Sparkle swaps the app bundle while workers run. A worker started from the old
// bundle must finish and publish its outcome after that bundle is gone.
func TestRealDaemonWorkerSurvivesBundleReplacement(t *testing.T) {
	f := restartFixture(t, 390)
	f.stopDaemon()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(f.root, "Bundle")
	if err = os.Mkdir(bundle, 0o700); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(bundle, "agent-heavy")
	if err = os.WriteFile(copied, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	daemon := exec.Command(copied, "daemon")
	daemon.Env, daemon.Stdout, daemon.Stderr = f.environment, f.log, f.log
	daemon.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = daemon.Start(); err != nil {
		t.Fatal(err)
	}
	f.daemon = daemon
	fixtureUntil(t, 8*time.Second, func() bool { _, e := f.gate.Snapshot(); return e == nil })
	release := filepath.Join(f.root, "release")
	client := f.launch("/bin/sh", "-c", `echo started; while [ ! -f "$1" ]; do sleep .05; done; exit 17`, "fixture", release)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(client.out.String(), "started") })
	id := f.taskIDs()[0]
	f.prepared()

	// The replaced bundle: the old files are gone and a different tree stands at the same path.
	if err = os.RemoveAll(bundle); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(bundle, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(copied, []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		j := f.jobRow(id)
		return j.phase == "outcome" && j.outcome.Valid && j.outcome.Int64 == 17
	})
	f.setBuild(391)
	queueRestartFixture(t, f)
	client.wait(t, 17)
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
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil {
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
