//go:build unix

package backend

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A worker the daemon has no child for, as after a restart, is verified outside the
// lock. Until a verdict exists the row stays occupied and nothing is settled.
func TestServingTickVerifiesAdoptedRowsOutsideTheLock(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	gone := exec.Command("/bin/sh", "-c", "exit 0")
	gone.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := gone.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := gone.Process.Pid
	if err := gone.Wait(); err != nil {
		t.Fatal(err)
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	runningWithWorker(t, s, 0, Object{"pgid": pgid, "pid": pgid, "boot_uuid": boot, "members": []Object{{"pid": pgid, "birth": "gone"}}})
	d.serving = true

	corruptedTick(t, d)
	if row, err := s.job(0); err != nil || row.phase != "running" {
		t.Fatalf("a row without a verdict must stay running: %v %v", row.phase, err)
	}
	d.rowVerdicts, _ = d.verifyRows()
	corruptedTick(t, d)
	if row, err := s.job(0); err != nil || row.phase == "running" {
		t.Fatalf("a worker whose group is gone must be settled: %v %v", row.phase, err)
	}
}

// signalableWorker is a verified process group that SIGINT ends, and a channel
// closed when it has exited.
func signalableWorker(t *testing.T) (Object, <-chan struct{}) {
	t.Helper()
	process := exec.Command("/bin/sleep", "60")
	process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	pid := process.Process.Pid
	t.Cleanup(func() { _ = signalProcessGroup(pid, syscall.SIGKILL) })
	exited := make(chan struct{})
	go func() { _ = process.Wait(); close(exited) }()
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	members, err := ProcessGroupMembers(pid)
	if err != nil {
		t.Fatal(err)
	}
	return Object{"pgid": pid, "pid": pid, "boot_uuid": boot, "members": members}, exited
}

// A worker that claims its row after the request gathered must still be cancelled:
// the request gathers again against the row it now sees, as it did on main, where
// each retry verified afresh. Otherwise the job is marked cancelled but keeps running.
func TestServingCancelGathersAgainWhenTheWorkerClaimsAfterTheFirstGather(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	d.serving = true
	starting := transitionCommand(t, s, 0, "starting")
	worker, exited := signalableWorker(t)
	claims := 0
	d.afterGather = func() {
		claims++
		if claims == 1 {
			if err := s.claimWorker(starting.id, starting.token, starting.attempt, worker); err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := d.serveControl("cancel", Object{"id": 0}); err != nil {
		t.Fatalf("a cancel that raced the worker's claim must succeed: %v", err)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker was never signalled")
	}
}

// While serving, the verdict comes from the request's gather, made outside the
// lock. A row that changed since then, or an ungathered request, signals nothing.
func TestServingSignalUsesTheGatheredVerdictOnly(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid := orphanedWorker(t)
	stale := runningWithWorker(t, s, 0, worker)
	d.serving = true

	if err := d.signal(stale, syscall.SIGTERM); !errors.Is(err, errQueueChanged) {
		t.Fatalf("an ungathered signal must refuse: %v", err)
	}
	requireGroupNotSignalled(t, pgid, "an ungathered request")

	d.pre = &queuePre{verdicts: map[verdictKey]groupVerdict{verdictKeyOf(stale): d.verifyOutside(stale.worker)}}
	if err := d.signal(stale, syscall.SIGTERM); !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("the gathered verdict must give the same refusal as an inline check: %v", err)
	}
	requireGroupNotSignalled(t, pgid, "the gathered refusal")

	if err := s.recordOutcome(stale, 130); err != nil {
		t.Fatal(err)
	}
	if err := d.signal(stale, syscall.SIGTERM); err != nil {
		t.Fatalf("a settled row has nothing to signal: %v", err)
	}
	requireGroupNotSignalled(t, pgid, "a settled row")
}

// A worker publishes its outcome before it exits. A signal built from a row read
// before that finds the group alive with no recorded member; once the row has
// settled there is nothing to signal, and while it has not the refusal stands.
// Neither case signals the group.
func TestSignalFromAStaleRowAfterTheWorkerExited(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	worker, pgid := orphanedWorker(t)
	stale := runningWithWorker(t, s, 0, worker)

	err := d.signal(stale, syscall.SIGTERM)
	if !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("a running row with no recorded member left must refuse, got %v", err)
	}
	for _, want := range []string{"group " + strconv.Itoa(pgid), "recorded members [" + strconv.Itoa(pgid) + "@", "current members ["} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal must say what it compared (%q): %v", want, err)
		}
	}
	requireGroupNotSignalled(t, pgid, "the refusal")

	if err = s.recordOutcome(stale, 130); err != nil {
		t.Fatal(err)
	}
	if err = d.signal(stale, syscall.SIGTERM); err != nil {
		t.Fatalf("a settled row has nothing to signal: %v", err)
	}
	requireGroupNotSignalled(t, pgid, "a settled row")
}

// Only the attempt and worker that read the row may count as settled by it.
func TestSettledAttemptKeysOnTheSameAttempt(t *testing.T) {
	_, s, _, _ := corruptedDaemon(t)
	worker, _ := orphanedWorker(t)
	stale := runningWithWorker(t, s, 0, worker)
	if _, settled, err := s.settledAttempt(stale); err != nil || settled {
		t.Fatalf("a running row is not settled: %v %v", settled, err)
	}
	if err := s.recordOutcome(stale, 130); err != nil {
		t.Fatal(err)
	}
	if _, settled, err := s.settledAttempt(stale); err != nil || !settled {
		t.Fatalf("the same attempt published its outcome: %v %v", settled, err)
	}
	for name, change := range map[string]func(j *queueJob){
		"token":   func(j *queueJob) { j.token = "other" },
		"attempt": func(j *queueJob) { j.attempt = "other" },
		"worker":  func(j *queueJob) { j.worker = Object{"pid": -1} },
	} {
		other := stale
		change(&other)
		if _, settled, err := s.settledAttempt(other); err != nil || settled {
			t.Fatalf("a different %s must not count as settled: %v %v", name, settled, err)
		}
	}
	outcome, err := s.job(stale.id)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.retire(outcome); err != nil {
		t.Fatal(err)
	}
	if current, settled, err := s.settledAttempt(stale); err != nil || !settled || current.phase != "done" {
		t.Fatalf("a retired row stays settled for its attempt: %v %v %v", current.phase, settled, err)
	}
}

// When a daemon and its workers are killed together (`pkill -f agent-heavy`), the next
// daemon finds a running row whose recorded worker is gone while the command it started
// lives on in the group. That row keeps its slot and is not signalled, the other jobs
// settle and start, and it settles itself once the group is gone.
func TestUnverifiedRunningRowDoesNotStopTheQueue(t *testing.T) {
	d, s, _, output := corruptedDaemon(t)
	if _, err := s.db.Exec("UPDATE queue_settings SET parallel_limit=2"); err != nil {
		t.Fatal(err)
	}
	worker, pgid := orphanedWorker(t)
	runningWithWorker(t, s, 0, worker)
	transitionCommand(t, s, 1, "outcome")
	transitionCommand(t, s, 2, "queued")
	transitionCommand(t, s, 3, "queued")
	d.serving = true
	d.reportUnverified(transitionRow(t, s, 0), errors.New("a check that failed once"))
	tick := func() {
		t.Helper()
		if err := d.serveTick(false); err != nil {
			t.Fatalf("one unverified row stopped the queue: %v", err)
		}
		d.cleanup.Wait()
	}

	tick()
	if j := transitionRow(t, s, 1); j.phase != "done" {
		t.Fatalf("a finished job did not settle: %+v", j)
	}
	tick()
	if j := transitionRow(t, s, 2); j.phase == "queued" {
		t.Fatal("a waiting job was not launched into the free slot")
	}
	if j := transitionRow(t, s, 3); j.phase != "queued" {
		t.Fatalf("the unverified row lost its slot: %+v", j)
	}
	if j := transitionRow(t, s, 0); j.phase != "running" {
		t.Fatalf("a row with a live group was settled: %+v", j)
	}
	requireGroupNotSignalled(t, pgid, "the tick")
	// The command starts another process, which changes the cause's text.
	member := exec.Command("/bin/sleep", "60")
	member.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
	if err := member.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = member.Wait() }()
	tick()
	if count := strings.Count(output.String(), errGroupOwnershipUnverified.Error()); count != 1 {
		t.Fatalf("the unverified group must be logged once, got %d: %q", count, output.String())
	}

	if err := signalProcessGroup(pgid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 10*time.Second, func() bool {
		tick()
		return transitionRow(t, s, 0).phase != "running"
	})
	if j := transitionRow(t, s, 0); j.outcome.Int64 != 125 {
		t.Fatalf("settled row: %+v", j)
	}
}
