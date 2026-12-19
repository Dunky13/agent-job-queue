//go:build unix

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
	ownTestProcess(daemon)
	if err = daemon.Start(); err != nil {
		t.Fatal(err)
	}
	f.daemon = daemon
	fixtureUntil(t, 8*time.Second, func() bool { _, e := f.gate.Snapshot(); return e == nil })
	release := filepath.Join(f.root, "release")
	client := f.launch(testShell, "-c", `echo started; while [ ! -f "$1" ]; do sleep .05; done; exit 17`, "fixture", release)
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
func TestRealDaemonUpdateRestartReadoptsRunningJobs(t *testing.T) {
	f := restartFixture(t, 390)
	release := filepath.Join(f.root, "release")
	gap, gapped := filepath.Join(f.root, "gap"), filepath.Join(f.root, "gapped")
	script := `echo before; while [ ! -f "$2" ]; do sleep .05; done; echo during; : > "$3"; while [ ! -f "$1" ]; do sleep .05; done; echo after; exit 23`
	running := f.launch(testShell, "-c", script, "fixture", release, gap, gapped)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(running.out.String(), "before") })
	// The queued job records whether it ran before the re-adopted job was released.
	queued := f.launch(testShell, "-c", `[ -f "$1" ] || printf early > queued-early; printf y >> queued-runs; exit 7`, "fixture", release)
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
	client := f.launch(testShell, "-c", `echo started; sleep 60`)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(client.out.String(), "started") })
	id := f.taskIDs()[0]
	worker := f.jobRow(id).worker
	pgid, ok := integer(worker["pgid"])
	if !ok || pgid <= 1 {
		t.Fatalf("running row has no worker group: %v", worker)
	}
	f.prepared()
	if err := signalProcessGroup(pgid, syscall.SIGKILL); err != nil {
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

// Prepare stops dispatch until cancelled, and a cancel resumes it.
func TestRealDaemonUpdateRestartCancelResumesDispatch(t *testing.T) {
	f := restartFixture(t, 390)
	release := filepath.Join(f.root, "release")
	first := f.launch(testShell, "-c", `while [ ! -f "$1" ]; do sleep .05; done`, "fixture", release)
	f.waitJobs(1)
	fixtureUntil(t, 8*time.Second, func() bool { return f.jobRow(f.taskIDs()[0]).phase == "running" })
	second := f.launch(testShell, "-c", `[ ! -e "$1" ] || printf early > second-early`, "fixture", f.markerPath())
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
