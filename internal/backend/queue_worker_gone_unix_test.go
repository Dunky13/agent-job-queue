//go:build unix

package backend

import (
	"os/exec"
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
	d.rowVerdicts = d.verifyRows()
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
