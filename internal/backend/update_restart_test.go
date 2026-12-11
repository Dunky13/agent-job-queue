package backend

import (
	"errors"
	"fmt"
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
	if !f.fileExistsAt(f.markerPath()) {
		f.t.Fatal("prepare wrote no marker")
	}
	f.stopDaemon()
}

func (f *daemonFixture) fileExistsAt(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestRealDaemonUpdateRestartReadoptsRunningJobs(t *testing.T) {
	f := restartFixture(t, 95)
	release := filepath.Join(f.root, "release")
	script := `echo before; while [ ! -f "$1" ]; do sleep .05; done; echo after; exit 23`
	running := f.launch("/bin/sh", "-c", script, "fixture", release)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(running.out.String(), "before") })
	queued := f.launch("/bin/sh", "-c", "printf y >> queued-runs; exit 7")
	f.waitJobs(2)
	f.prepared()
	running.stderrHas(t, "(drain active); still waiting for job")

	f.setBuild(96)
	queueRestartFixture(t, f)
	fixtureUntil(t, 8*time.Second, func() bool { return !f.fileExistsAt(f.markerPath()) })
	if status := f.queueStatus(); status == "Paused" {
		t.Fatal("a valid marker must not pause the restarted queue")
	}
	if !strings.Contains(readText(t, filepath.Join(f.root, "daemon.log")), "Resumed after update: 1 running jobs re-adopted") {
		t.Fatalf("the daemon must say what it re-adopted: %q", readText(t, filepath.Join(f.root, "daemon.log")))
	}
	running.stillRunning(t)
	f.cli("undrain").wait(t, 0)
	time.Sleep(300 * time.Millisecond)
	if f.fileExists("queued-runs") {
		t.Fatal("the re-adopted job must count against the limit, so the queued job waits")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := running.wait(t, 23); out != "before\nafter\n" {
		t.Fatalf("the caller must receive all output once: %q", out)
	}
	queued.wait(t, 7)
	if got := readText(t, filepath.Join(f.root, "queued-runs")); got != "y" {
		t.Fatalf("the queued job must run exactly once: %q", got)
	}
}

func TestRealDaemonUpdateRestartWorkerLostDuringTheGap(t *testing.T) {
	f := restartFixture(t, 95)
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
	f.setBuild(96)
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
		"build newer than the daemon": func(f *daemonFixture) { f.setBuild(94) },
		"unknown daemon build": func(f *daemonFixture) {
			_ = os.Remove(filepath.Join(f.root, "home/.local/share/agent-heavy/build-info.json"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := restartFixture(t, 95)
			f.launch("/bin/sh", "-c", `while :; do sleep .05; done`)
			f.waitJobs(1)
			fixtureUntil(t, 8*time.Second, func() bool { return f.jobRow(f.taskIDs()[0]).phase == "running" })
			f.prepared()
			spoil(f)
			queueRestartFixture(t, f)
			if status := f.queueStatus(); status != "Paused" {
				t.Fatalf("an unusable marker must pause the restarted queue, got %v", status)
			}
			if f.fileExistsAt(f.markerPath()) {
				t.Fatal("an unusable marker must be removed")
			}
		})
	}
}

// Prepare stops dispatch until cancelled, and a cancel resumes it.
func TestRealDaemonUpdateRestartCancelResumesDispatch(t *testing.T) {
	f := restartFixture(t, 95)
	release := filepath.Join(f.root, "release")
	first := f.launch("/bin/sh", "-c", `while [ ! -f "$1" ]; do sleep .05; done`, "fixture", release)
	f.waitJobs(1)
	fixtureUntil(t, 8*time.Second, func() bool { return f.jobRow(f.taskIDs()[0]).phase == "running" })
	second := f.launch("/bin/sh", "-c", "printf y >> second-runs")
	f.waitJobs(2)
	f.cli("update-restart", "prepare", "--json").wait(t, 0)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first.wait(t, 0)
	time.Sleep(500 * time.Millisecond)
	if f.fileExists("second-runs") || !f.fileExistsAt(f.markerPath()) {
		t.Fatal("a prepared daemon must not start queued jobs and must keep its marker")
	}
	f.cli("update-restart", "cancel").wait(t, 0)
	second.wait(t, 0)
	if f.fileExistsAt(f.markerPath()) {
		t.Fatal("cancel must remove the marker")
	}
}

func TestUpdateRestartPrepareWaitsForStartingRowsAndTimesOut(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restartBuildInfo(t, home, 95)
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
	if err != nil || result["ready"] != true || !validToken(text(result["token"])) {
		t.Fatalf("prepare must succeed once nothing is starting: %v %v", result, err)
	}
	if err = updateRestartAdoptable(d.g, clock.now, 95); err == nil || errors.Is(err, os.ErrNotExist) {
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
	self, err := queueHandoverIdentity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	valid := func() Object {
		return Object{"version": 1, "token": token(), "boot": boot, "daemonPid": dead, "daemonBirth": "Mon Jan  1 00:00:00 2024", "build": 95,
			"preparedAt": now.Format(time.RFC3339Nano), "expiresAt": now.Add(time.Hour).Format(time.RFC3339Nano)}
	}
	cases := []struct {
		name   string
		own    int
		change func(Object)
		ok     bool
	}{
		{"valid", 96, func(Object) {}, true},
		{"same build", 95, func(Object) {}, true},
		{"another boot", 96, func(m Object) { m["boot"] = "00000000-0000-4000-8000-000000000000" }, false},
		{"expired", 96, func(m Object) { m["expiresAt"] = now.Add(-time.Second).Format(time.RFC3339Nano) }, false},
		{"live old daemon", 96, func(m Object) { m["daemonPid"], m["daemonBirth"] = self.PID, self.Birth }, false},
		{"unknown version", 96, func(m Object) { m["version"] = 2 }, false},
		{"extra field", 96, func(m Object) { m["extra"] = true }, false},
		{"bad token", 96, func(m Object) { m["token"] = "x" }, false},
		{"unknown daemon build", 0, func(Object) {}, false},
		{"marker build too old", 96, func(m Object) { m["build"] = minimumAdoptableBuild - 1 }, false},
		{"marker build newer than the daemon", 95, func(m Object) { m["build"] = 96 }, false},
		{"no marker build", 96, func(m Object) { delete(m, "build") }, false},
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
		if err := updateRestartAdoptable(g, now, 96); err == nil || errors.Is(err, os.ErrNotExist) {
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
		if err := updateRestartAdoptable(g, now, 96); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a marker the account does not keep private must be refused: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		_ = os.Remove(updateRestartPath(g))
		if err := updateRestartAdoptable(g, now, 96); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no marker is not an error to report: %v", err)
		}
	})
}

// Sparkle swaps the app bundle while workers run. A worker started from the old
// bundle must finish and publish its outcome after that bundle is gone.
func TestRealDaemonWorkerSurvivesBundleReplacement(t *testing.T) {
	f := restartFixture(t, 95)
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
	f.setBuild(96)
	queueRestartFixture(t, f)
	client.wait(t, 17)
}
