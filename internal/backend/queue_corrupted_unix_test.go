//go:build unix

package backend

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Tick and the client's Cancel both leave a verified live process alone until it
// has really gone, and neither reports cancelled before then.
func TestCorruptedRowWithLiveProcessIsNotSettledAway(t *testing.T) {
	t.Run("tick", func(t *testing.T) {
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, _ := liveWorker(t)
		runningWithWorker(t, s, 0, worker)
		before := corruptStatus(t, s, 0, Object{"Queued": Object{}})
		for range 3 {
			corruptedTick(t, d)
		}
		requireRowUnchanged(t, s, before)
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("tick touched a live process: %v", err)
		}
	})
	t.Run("Cancel escalates and settles after exit", func(t *testing.T) {
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, exited := liveWorker(t)
		j := runningWithWorker(t, s, 0, worker)
		corruptStatus(t, s, 0, Object{"Queued": Object{}})
		mustWrite(t, d.g.ReceiptPath(0), Object{"task_id": 0, "token": j.token})
		stop := tickingForClient(t, d)
		defer stop()
		result := make(chan error, 1)
		go func() { result <- Cancel(d.g, 0) }()
		// SIGINT is ignored, so the row must still be running before the escalation.
		time.Sleep(time.Second)
		if current := transitionRow(t, s, 0); current.phase != "running" || !boolean(current.task["cancelled"]) {
			t.Fatalf("settled while its process lived, or lost the request: %+v", current)
		}
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("process should ignore SIGINT: %v", err)
		}
		if err := <-result; err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		<-exited
		// Waiting for the process does not order against the daemon retiring the row after its cleanup; stopping the
		// ticks and waiting for that goroutine does.
		stop()
		current := transitionRow(t, s, 0)
		if current.phase != "done" || current.outcome.Int64 != 130 || cancelledExit(t, d, 0) != 130 {
			t.Fatalf("settled row: %+v", current)
		}
	})
	t.Run("Cancel on a Done reading row reports no false cancel", func(t *testing.T) {
		// The refusal arrives when the cleanup window ends, so end it early. The
		// daemon's lane clock is frozen and the Done branch never signals, so a
		// shorter window observes the same unsignalled worker and unchanged row.
		oldWindow := queueCleanupWindow
		queueCleanupWindow = 3 * time.Second
		t.Cleanup(func() { queueCleanupWindow = oldWindow })
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, _ := liveWorker(t)
		j := runningWithWorker(t, s, 0, worker)
		before := corruptStatus(t, s, 0, Object{"Done": Object{"result": "Success"}})
		mustWrite(t, d.g.ReceiptPath(0), Object{"task_id": 0, "token": j.token})
		stop := tickingForClient(t, d)
		defer stop()
		if err := Cancel(d.g, 0); err == nil || !strings.Contains(err.Error(), "cleanup is not confirmed") {
			t.Fatalf("a live process was reported cancelled: %v", err)
		}
		requireRowUnchanged(t, s, before)
		if err := signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("process was signalled: %v", err)
		}
	})
}

// A kill never signals a group its record does not name, as when the recorded
// group is gone and its id now belongs to someone else.
func TestKillSignalsNothingWhenOwnershipDoesNotVerify(t *testing.T) {
	d, _, _, _ := corruptedDaemon(t)
	stranger, pgid, _ := liveWorker(t)
	recorded := Object{"pgid": pgid, "pid": pgid, "boot_uuid": stranger["boot_uuid"], "members": []Object{{"pid": pgid + 1000000, "birth": "Mon Jan 2 15:04:05 2006"}}}
	if err := d.signal(queueJob{worker: recorded}, syscall.SIGKILL); !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("an unrelated group was not refused: %v", err)
	}
	if err := syscall.Kill(-pgid, 0); err != nil || groupStopped(t, pgid) {
		t.Fatalf("the unrelated group was killed or stopped: %v", err)
	}
}
func TestPauseRefusalSendsNoSignal(t *testing.T) {
	for _, phase := range []string{"queued", "outcome", "done"} {
		t.Run(phase+" reading Running", func(t *testing.T) {
			d, s, _, _ := corruptedDaemon(t)
			worker, pgid, _ := liveWorker(t)
			runningWithWorker(t, s, 0, worker)
			if _, err := s.db.Exec("UPDATE queue_jobs SET phase=? WHERE id=0", phase); err != nil {
				t.Fatal(err)
			}
			before := transitionRow(t, s, 0)
			if _, err := d.control("pause-job", Object{"id": 0}); !errors.Is(err, errQueueIllegalTransition) {
				t.Fatalf("pause: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			if processStopped(t, pgid) {
				t.Fatal("a refused pause stopped the process")
			}
			if err := signalProcessGroup(pgid, sigStop); err != nil {
				t.Fatal(err)
			}
			fixtureUntil(t, 4*time.Second, func() bool { return processStopped(t, pgid) })
			if _, err := d.control("resume-job", Object{"id": 0}); !errors.Is(err, errQueueIllegalTransition) {
				t.Fatalf("resume: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			if !processStopped(t, pgid) {
				t.Fatal("a refused resume continued the process")
			}
			requireRowUnchanged(t, s, before)
		})
	}
	t.Run("a healthy row still pauses and resumes", func(t *testing.T) {
		d, s, _, _ := corruptedDaemon(t)
		worker, pgid, _ := liveWorker(t)
		runningWithWorker(t, s, 0, worker)
		if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
			t.Fatal(err)
		}
		fixtureUntil(t, 4*time.Second, func() bool { return processStopped(t, pgid) })
		if got := transitionStatus(t, transitionRow(t, s, 0)); got != "Paused" {
			t.Fatalf("status %s", got)
		}
		if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
			t.Fatal(err)
		}
		fixtureUntil(t, 4*time.Second, func() bool { return !processStopped(t, pgid) })
		if got := transitionStatus(t, transitionRow(t, s, 0)); got != "Running" {
			t.Fatalf("status %s", got)
		}
	})
}

// A real daemon at limit 1 starts through recover() with one unreadable row, and a
// job submitted afterwards must still run: on main, LeaseCapacity failed it with 125.
func TestRealDaemonJobRunsPastUnreadableRowAtLimitOne(t *testing.T) {
	stoppedAtLimitOne := func(t *testing.T) (*daemonFixture, *queueStore) {
		t.Helper()
		f := daemonAcceptance(t)
		if _, err := f.gate.QueueControl("limit", Object{"limit": 1}); err != nil {
			t.Fatal(err)
		}
		if err := f.daemon.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if err := f.daemon.Wait(); err != nil {
			t.Fatal(err)
		}
		s, err := openQueueStore(f.gate.State, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.close)
		return f, s
	}
	insert := func(t *testing.T, s *queueStore, phase, task string, worker, outcome any) {
		t.Helper()
		if _, err := s.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase,worker,outcome) VALUES(40,?,?,?,?,?,?)", strings.Repeat("c", 32), task, strings.Repeat("d", 32), phase, worker, outcome); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("UPDATE queue_settings SET next_id=41 WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	}
	const command, lease = `{"priority":0}`, `{"kind":"lease","lane":"gone","priority":0,"lease":{"state":"held"}}`
	for _, test := range []struct {
		name, phase, task string
		exited            bool
		outcome           any
	}{
		{"queued", "queued", command, false, nil},
		{"starting", "starting", command, false, nil},
		{"running with an exited worker", "running", command, true, nil},
		{"outcome", "outcome", command, false, 7},
		{"done", "done", command, false, 7},
		{"queued lease", "queued", lease, false, nil},
		{"granted lease", "running", lease, false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, s := stoppedAtLimitOne(t)
			var worker any
			if test.exited {
				data, err := queueJSON(exitedWorker(t))
				if err != nil {
					t.Fatal(err)
				}
				worker = data
			}
			insert(t, s, test.phase, test.task, worker, test.outcome)
			queueRestartFixture(t, f)
			if output := f.launch(testShell, "-c", "printf ran").wait(t, 0); output != "ran" {
				t.Fatalf("a job after the row did not run: %q", output)
			}
			fixtureUntil(t, 8*time.Second, func() bool { return transitionRow(t, s, 40).phase == "done" })
		})
	}
	t.Run("running with a verified live worker keeps its slot", func(t *testing.T) {
		f, s := stoppedAtLimitOne(t)
		worker, pgid, exited := liveWorker(t)
		data, err := queueJSON(worker)
		if err != nil {
			t.Fatal(err)
		}
		insert(t, s, "running", command, data, nil)
		before := transitionRow(t, s, 40)
		queueRestartFixture(t, f)
		started := filepath.Join(f.root, "started")
		client := f.launch(testShell, "-c", `touch "$1"; printf ran`, "fixture", started)
		time.Sleep(time.Second)
		requireRowUnchanged(t, s, before)
		if _, err = os.Stat(started); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a job took the slot of a live worker: %v", err)
		}
		if err = signalProcessGroup(pgid, 0); err != nil {
			t.Fatalf("the live worker was signalled: %v", err)
		}
		if err = signalProcessGroup(pgid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		<-exited
		if output := client.wait(t, 0); output != "ran" {
			t.Fatalf("the waiting job did not run: %q", output)
		}
	})
}

// A real daemon starts with corrupted rows, runs another job and keeps serving.
func TestRealDaemonStartsWithCorruptedStartingRows(t *testing.T) {
	f := daemonAcceptance(t)
	if err := f.daemon.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := f.daemon.Wait(); err != nil {
		t.Fatal(err)
	}
	s, err := openQueueStore(f.gate.State, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for id, task := range map[int]string{
		40: `{"priority":0,"status":{"Queued":{}}}`,
		41: `{"priority":0,"status":{"Done":{"result":"Success"}}}`,
		42: `{"kind":"lease","lane":"gone","status":{"Running":{}},"lease":{"state":"held"}}`,
		43: `{"priority":0}`,
	} {
		if _, err = s.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase) VALUES(?,?,?,?,'starting')", id, strings.Repeat("c", 30)+fmt.Sprint(id), task, strings.Repeat("d", 32)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.db.Exec("UPDATE queue_settings SET next_id=44 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	queueRestartFixture(t, f)
	if output := f.launch(testShell, "-c", "printf ran").wait(t, 0); output != "ran" {
		t.Fatalf("another job did not run: %q", output)
	}
	for _, id := range []int{40, 41, 43} {
		id := id
		fixtureUntil(t, 8*time.Second, func() bool { return transitionRow(t, s, id).phase == "done" })
		if j := transitionRow(t, s, id); j.outcome.Int64 != 125 {
			t.Fatalf("row %d: %+v", id, j)
		}
	}
	if j := transitionRow(t, s, 42); j.phase != "outcome" || j.outcome.Int64 != 125 {
		t.Fatalf("lease row: %+v", j)
	}
}

// A SIGKILL can miss a child forked while the kernel walks the group. The leader
// and every recorded member are then gone, so verification would refuse a second
// signal; the kill must leave nothing behind.
func TestKillLeavesNoForkRaceStraggler(t *testing.T) {
	d, _, _, _ := corruptedDaemon(t)
	for i := range 30 {
		worker, pgid, _ := liveWorkerRunning(t, `while :; do sleep 60 & done`)
		if err := d.signal(queueJob{worker: worker}, syscall.SIGKILL); err != nil {
			t.Fatalf("kill %d: %v", i, err)
		}
		fixtureUntil(t, 5*time.Second, func() bool { exists, err := GroupExists(pgid); return err == nil && !exists })
	}
}

// groupStopped says some live member of the group is stopped.
func groupStopped(t *testing.T, pgid int) bool {
	t.Helper()
	states, err := processGroupStates(pgid)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range states {
		if strings.HasPrefix(member.State, "T") {
			return true
		}
	}
	return false
}

func requireFreezeApplies(t *testing.T) {
	t.Helper()
	if !freezeApplies() {
		t.Skip("this platform kills a group atomically, so it never freezes one first")
	}
}

// A verification that fails after a pass has stopped the group is returned as it
// is: the caller sends no SIGKILL on it.
func TestFreezeReturnsAVerificationFailureAfterStopping(t *testing.T) {
	requireFreezeApplies(t)
	_, pgid, _ := liveWorker(t)
	calls := 0
	refused := errors.New("the group is not ours any more")
	verdict := freezeGroup(pgid, func() groupVerdict {
		calls++
		if calls > 1 {
			return groupVerdict{false, refused}
		}
		return groupVerdict{true, nil}
	})
	if verdict.owned || !errors.Is(verdict.err, refused) || calls != 2 {
		t.Fatalf("a failed verification must be returned as it is: %+v after %d calls", verdict, calls)
	}
}

// A first verification that refuses stops nothing and signals nothing, whether it
// says the group is gone or not ours.
func TestFreezeSignalsNothingWhenTheFirstVerificationRefuses(t *testing.T) {
	for name, verdict := range map[string]groupVerdict{
		"error":     {false, errGroupOwnershipUnverified},
		"not owned": {false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, pgid, _ := liveWorker(t)
			calls := 0
			got := freezeGroup(pgid, func() groupVerdict { calls++; return verdict })
			if got != verdict || calls != 1 {
				t.Fatalf("the verdict must be returned as it is after one verification: %+v after %d calls", got, calls)
			}
			if groupStopped(t, pgid) {
				t.Fatal("a group that did not verify was stopped")
			}
		})
	}
}

// A thaw continues only on a verdict that verified the group.
func TestThawContinuesOnlyAVerifiedGroup(t *testing.T) {
	_, pgid, _ := liveWorker(t)
	if err := signalProcessGroup(pgid, sigStop); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return groupStopped(t, pgid) })
	for _, verdict := range []groupVerdict{{false, errGroupOwnershipUnverified}, {false, nil}} {
		thawGroup(pgid, verdict)
		if err := syscall.Kill(-pgid, 0); err != nil || !groupStopped(t, pgid) {
			t.Fatalf("a group that did not verify was continued (%+v): %v", verdict, err)
		}
	}
	thawGroup(pgid, groupVerdict{true, nil})
	fixtureUntil(t, 5*time.Second, func() bool { return !groupStopped(t, pgid) })
}

// A group that cannot be held stopped is killed as last verified, after a fixed
// number of passes, not refused.
func TestFreezeFallsBackToTheLastVerifiedGroup(t *testing.T) {
	requireFreezeApplies(t)
	_, pgid, _ := liveWorker(t)
	calls := 0
	verdict := freezeGroup(pgid, func() groupVerdict {
		calls++
		// A new member joins between passes, so the member set is never the same twice.
		extra := exec.Command("/bin/sleep", "60")
		extra.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
		if err := extra.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = extra.Wait() }()
		return groupVerdict{true, nil}
	})
	if !verdict.owned || verdict.err != nil || calls != 1+freezePasses {
		t.Fatalf("want the last verified verdict after %d passes: %+v after %d calls", freezePasses, verdict, calls)
	}
}

// A kill request that froze a group and then did not kill it continues the group.
func TestKillThatDoesNotKillContinuesTheGroup(t *testing.T) {
	requireFreezeApplies(t)
	for name, change := range map[string]func(*testing.T, *queueStore){
		"row settled between gather and lock": func(t *testing.T, s *queueStore) { corruptStatus(t, s, 0, Object{"Done": Object{"result": "Success"}}) },
	} {
		t.Run(name, func(t *testing.T) {
			d, s, _, _ := corruptedDaemon(t)
			worker, pgid, _ := liveWorker(t)
			runningWithWorker(t, s, 0, worker)
			d.serving = true
			d.afterGather = func() { change(t, s) }
			if _, err := d.serveControl("kill", Object{"id": 0}); err != nil {
				t.Fatalf("kill: %v", err)
			}
			fixtureUntil(t, 5*time.Second, func() bool { return !groupStopped(t, pgid) })
			if err := syscall.Kill(-pgid, 0); err != nil {
				t.Fatalf("the group must still run: %v", err)
			}
		})
	}
}

// stillStopped says the group stays stopped for a short while: a SIGCONT sent to it
// would show as it running again.
func stillStopped(t *testing.T, pgid int) bool {
	t.Helper()
	for range 30 {
		if !groupStopped(t, pgid) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

// pausedGroup is a running row the user paused, with its group stopped.
func pausedGroup(t *testing.T) (*queueDaemon, *queueStore, int) {
	t.Helper()
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid, _ := liveWorker(t)
	j := runningWithWorker(t, s, 0, worker)
	if err := s.setPaused(j, true); err != nil {
		t.Fatal(err)
	}
	if err := signalProcessGroup(pgid, sigStop); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return groupStopped(t, pgid) })
	d.serving = true
	return d, s, pgid
}

// A paused job is frozen like any other for a kill, since its stop alone does not
// hold off the fork race, and the kill ends it. A request that kills nothing leaves
// it paused: see TestThawRowChecksTheRowItStillHas.
func TestKillRequestOnAPausedJob(t *testing.T) {
	requireFreezeApplies(t)
	t.Run("killed", func(t *testing.T) {
		d, _, pgid := pausedGroup(t)
		if pre := d.gather("kill", Object{"id": 0}); pre.frozen == nil {
			t.Fatal("a paused row was not frozen")
		}
		d.endFreeze(0)
		if _, err := d.serveControl("kill", Object{"id": 0}); err != nil {
			t.Fatal(err)
		}
		fixtureUntil(t, 5*time.Second, func() bool { exists, err := GroupExists(pgid); return err == nil && !exists })
	})
}

// A pause served between a thaw's verification and its lock is not undone.
func TestThawDoesNotUndoAPauseServedMeanwhile(t *testing.T) {
	requireFreezeApplies(t)
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid, _ := liveWorker(t)
	runningWithWorker(t, s, 0, worker)
	d.serving = true
	d.afterGather = func() { corruptStatus(t, s, 0, Object{"Done": Object{"result": "Success"}}) }
	d.afterThawVerify = func() {
		// The row is Done here, so put it back to running and paused, as pause-job would.
		corruptStatus(t, s, 0, Object{"Running": Object{}})
		if err := s.setPaused(transitionRow(t, s, 0), true); err != nil {
			t.Fatal(err)
		}
		if err := signalProcessGroup(pgid, sigStop); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.serveControl("kill", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	// The thaw ran before serveControl returned; a SIGCONT would have undone the stop.
	fixtureUntil(t, 5*time.Second, func() bool { return groupStopped(t, pgid) })
	if !stillStopped(t, pgid) {
		t.Fatal("the thaw continued a job that was paused meanwhile")
	}
}

// A settled row has nothing to kill, so a kill request does not stop it either.
func TestKillDoesNotFreezeASettledRow(t *testing.T) {
	requireFreezeApplies(t)
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid, _ := liveWorker(t)
	runningWithWorker(t, s, 0, worker)
	corruptStatus(t, s, 0, Object{"Done": Object{"result": "Success"}})
	d.serving = true
	if pre := d.gather("kill", Object{"id": 0}); pre.frozen != nil || groupStopped(t, pgid) {
		t.Fatalf("a settled row was frozen: %+v", pre)
	}
}

// startedWith is a daemon whose only row is running with a live group, stopped or not.
func startedWith(t *testing.T, stopped bool) (*queueDaemon, *queueStore, queueJob, int) {
	t.Helper()
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid, _ := liveWorker(t)
	j := runningWithWorker(t, s, 0, worker)
	if stopped {
		if err := signalProcessGroup(pgid, sigStop); err != nil {
			t.Fatal(err)
		}
		fixtureUntil(t, 5*time.Second, func() bool { return groupStopped(t, pgid) })
	}
	d.serving = true
	return d, s, j, pgid
}

// A group left stopped by a daemon that died is continued by the daemon loop's first
// pass after any startup, unless the user paused it, and not by a later pass.
func TestStartupContinuesAFrozenGroup(t *testing.T) {
	requireFreezeApplies(t)
	d, _, _, pgid := startedWith(t, true)
	if err := d.serveTick(false); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return !groupStopped(t, pgid) })
	if err := signalProcessGroup(pgid, sigStop); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return groupStopped(t, pgid) })
	if err := d.serveTick(false); err != nil {
		t.Fatal(err)
	}
	if !stillStopped(t, pgid) {
		t.Fatal("a later pass continued a group")
	}
}

func TestStartupLeavesAPausedGroupAndARunningOne(t *testing.T) {
	requireFreezeApplies(t)
	t.Run("paused", func(t *testing.T) {
		d, _, pgid := pausedGroup(t)
		if err := d.serveTick(false); err != nil {
			t.Fatal(err)
		}
		if !stillStopped(t, pgid) {
			t.Fatal("a paused job was continued")
		}
	})
	t.Run("never stopped", func(t *testing.T) {
		d, _, _, _ := startedWith(t, false)
		if _, thaws := d.verifyRows(); len(thaws) != 0 {
			t.Fatalf("a group that was never stopped was queued for continuing: %+v", thaws)
		}
	})
}

// A verification that fails on the first pass delays the continue; it is not lost.
func TestStartupContinueSurvivesATransientFailure(t *testing.T) {
	requireFreezeApplies(t)
	d, _, _, pgid := startedWith(t, true)
	calls := 0
	d.bootMu.Lock()
	d.boot = "" // not resolved yet, as at startup
	d.bootMu.Unlock()
	d.bootFn = func() (string, error) {
		if calls++; calls == 1 {
			return "", errors.New("boot identity unavailable")
		}
		return BootIdentity()
	}
	if err := d.serveTick(false); err != nil { // the row it could not verify is logged, not returned
		t.Fatal(err)
	}
	if !stillStopped(t, pgid) {
		t.Fatal("a group whose verification failed was continued")
	}
	if err := d.serveTick(false); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return !groupStopped(t, pgid) })
}

// A continue is for the attempt and group it was verified for, and not for a job
// paused since.
func TestThawRowChecksTheRowItStillHas(t *testing.T) {
	requireFreezeApplies(t)
	d, s, j, pgid := startedWith(t, true)
	verdict := d.verifyOutside(j.worker)
	stale := j
	stale.attempt = "an earlier attempt"
	d.thawRow(stale, verdict)
	if !stillStopped(t, pgid) {
		t.Fatal("a continue for another attempt reached the group")
	}
	other := j
	other.worker = Object{"pgid": pgid + 1}
	d.thawRow(other, verdict)
	if !stillStopped(t, pgid) {
		t.Fatal("a continue for another group reached the group")
	}
	if err := s.setPaused(transitionRow(t, s, 0), true); err != nil {
		t.Fatal(err)
	}
	d.thawRow(j, verdict)
	if !stillStopped(t, pgid) {
		t.Fatal("a job paused since was continued")
	}
	if err := s.setPaused(transitionRow(t, s, 0), false); err != nil {
		t.Fatal(err)
	}
	d.thawRow(j, verdict)
	fixtureUntil(t, 5*time.Second, func() bool { return !groupStopped(t, pgid) })
}

// A thaw for one request never lands on a group another request froze for its kill.
func TestThawWaitsForAnotherRequestsFreeze(t *testing.T) {
	requireFreezeApplies(t)
	d, _, j, pgid := startedWith(t, false)
	d.afterGather = func() {
		// The kill has frozen the group and holds it for its SIGKILL; another thaw runs now.
		if !groupStopped(t, pgid) {
			t.Error("the kill request did not freeze the group")
		}
		d.mu.Lock()
		d.thawRow(j, groupVerdict{true, nil})
		d.mu.Unlock()
		if !stillStopped(t, pgid) {
			t.Error("a thaw continued a group another request had frozen")
		}
	}
	if _, err := d.serveControl("kill", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool { exists, err := GroupExists(pgid); return err == nil && !exists })
}

// Cleanup's SIGKILL step leaves nothing behind either, however the group forks.
func TestCleanupLeavesNoForkRaceStraggler(t *testing.T) {
	oldWait := cleanupTermWait
	cleanupTermWait = 0 // the group ignores SIGTERM; go straight to the kill
	t.Cleanup(func() { cleanupTermWait = oldWait })
	g := testGate(t)
	for id := 1; id <= 20; id++ {
		worker, pgid, _ := liveWorkerRunning(t, `trap '' TERM; while :; do sleep 60 & done`)
		m := marker(id)
		for _, key := range []string{"pgid", "pid", "boot_uuid", "members"} {
			m[key] = worker[key]
		}
		m["initial_members"] = worker["members"]
		if ok, err := AcquireLease(g, m, 1); err != nil || !ok {
			t.Fatalf("acquire %v %v", ok, err)
		}
		if err := Cleanup(g, id); err != nil {
			t.Fatalf("cleanup %d: %v", id, err)
		}
		if exists, err := GroupExists(pgid); err != nil || exists {
			t.Fatalf("cleanup %d left its group: %v %v", id, exists, err)
		}
	}
}
