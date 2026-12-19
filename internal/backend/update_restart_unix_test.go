//go:build unix

package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
			f.launch(testShell, "-c", `while :; do sleep .05; done`)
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
