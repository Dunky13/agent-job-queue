//go:build windows

package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These are the Windows forms of pausing a running job: every process of the worker's Job Object stops, the row says
// Paused only once they have, and anything that goes wrong leaves the job running and the row as it was.

// tickerJob is a running job whose worker has a grandchild that counts, as a worker's command would.
type tickerJob struct {
	worker       Object
	pid, counter int
	escaped      int // the PID of a child that left the Job Object, or 0
	file         string
}

func (j tickerJob) count(t *testing.T) int {
	t.Helper()
	info, err := os.Stat(j.file)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return int(info.Size())
}

// startTicker starts the worker, waits for its counter to count and has the record the worker's row would carry. The job is
// terminated before the worker is waited for, so a test that leaves it paused cannot hang.
func startTicker(t *testing.T, escape bool) tickerJob {
	t.Helper()
	clearHeldGroups(t)
	job := tickerJob{file: filepath.Join(t.TempDir(), "count")}
	args := []string{"fixture-ticker", job.file}
	if escape {
		args = append(args, "escape")
	}
	var rest []string
	job.pid, rest, _ = startFixtureProcess(t, args...)
	if len(rest) == 0 {
		t.Fatalf("the ticker reported no counter")
	}
	job.counter, _ = strconv.Atoi(rest[0])
	if escape {
		job.escaped, _ = strconv.Atoi(rest[1])
	}
	t.Cleanup(func() { _ = signalProcessGroup(job.pid, syscall.SIGKILL) })
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	members, err := ProcessGroupMembers(job.pid)
	if err != nil || len(members) < 2 {
		t.Fatalf("the worker's group: %v %v", members, err)
	}
	job.worker = Object{"pgid": job.pid, "pid": job.pid, "boot_uuid": boot, "members": members}
	job.counts(t, "the counter to count", func(count int) bool { return count > 0 })
	return job
}

// counts waits for a condition on the counter's progress.
func (j tickerJob) counts(t *testing.T, what string, condition func(int) bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !condition(j.count(t)) {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// requireThreads reads every thread of the processes by its suspend count, which it does by suspending the thread once more
// and resuming it, and requires them all suspended or all running.
func requireThreads(t *testing.T, suspended bool, when string, pids ...int) {
	t.Helper()
	wanted := map[uint32]bool{}
	for _, pid := range pids {
		wanted[uint32(pid)] = true
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)
	suspend := windows.NewLazySystemDLL("kernel32.dll").NewProc("SuspendThread")
	seen := 0
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if !wanted[entry.OwnerProcessID] {
			continue
		}
		handle, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if openErr != nil {
			continue
		}
		previous, _, _ := suspend.Call(uintptr(handle))
		if uint32(previous) != ^uint32(0) {
			_, _ = windows.ResumeThread(handle)
			seen++
			if (previous > 0) != suspended {
				t.Fatalf("%s: thread %d of process %d has suspend count %d, want suspended=%v", when, entry.ThreadID, entry.OwnerProcessID, previous, suspended)
			}
		}
		_ = windows.CloseHandle(handle)
	}
	if seen == 0 {
		t.Fatalf("%s: found no threads of %v", when, pids)
	}
}

func rowStatus(t *testing.T, s *queueStore, id int) string {
	t.Helper()
	return transitionStatus(t, transitionRow(t, s, id))
}

// Pause stops the worker and its grandchild, the row says Paused, and Resume starts them again. The proof that they stopped is
// the suspend count of every thread; the proof that they started is the counter growing again.
func TestWindowsPauseSuspendsTheWholeJobAndResumeRestartsIt(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)

	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if status := rowStatus(t, s, 0); status != "Paused" {
		t.Fatalf("the row says %s after a pause", status)
	}
	requireThreads(t, true, "after pause", job.pid, job.counter)
	stopped := job.count(t)

	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if status := rowStatus(t, s, 0); status != "Running" {
		t.Fatalf("the row says %s after a resume", status)
	}
	requireThreads(t, false, "after resume", job.pid, job.counter)
	job.counts(t, "the counter to count again", func(count int) bool { return count > stopped })
}

// A pause of a paused job and a resume of a running one are refused and change nothing: the daemon holds the threads it
// paused, so there is nothing for them to match.
func TestWindowsPauseAndResumeAreRefusedOutOfOrder(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)

	before := transitionRow(t, s, 0)
	if _, err := d.control("resume-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "Only a paused job can be resumed") {
		t.Fatalf("a resume of a running job: %v", err)
	}
	requireRowUnchanged(t, s, before)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	paused := transitionRow(t, s, 0)
	if _, err := d.control("pause-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "Only a running job can be paused") {
		t.Fatalf("a pause of a paused job: %v", err)
	}
	requireRowUnchanged(t, s, paused)
	requireThreads(t, true, "after the refused second pause", job.pid, job.counter)
	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	requireThreads(t, false, "after the resume", job.pid, job.counter)
}

// A daemon that restarted while a job was paused holds no threads; its resume brings every suspend count to zero.
func TestWindowsResumeAfterADaemonRestartStartsTheJob(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	stopped := job.count(t)
	heldGroups.Lock()
	group := heldGroups.byPID[job.pid]
	if group == nil || group.suspension == nil {
		heldGroups.Unlock()
		t.Fatal("the daemon holds no suspension after a pause")
	}
	group.suspension.Release() // what a restart loses: the handles, not the paused threads
	group.suspension = nil
	heldGroups.Unlock()
	requireThreads(t, true, "after the daemon forgot its handles", job.pid, job.counter)

	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	requireThreads(t, false, "after the resume", job.pid, job.counter)
	job.counts(t, "the counter to count again", func(count int) bool { return count > stopped })
}

// A child that left the Job Object would keep running while the row said Paused, so the pause is refused in words that name
// it, what had been stopped is running again, and the row is as it was.
func TestWindowsPauseIsRefusedWhileAProcessIsOutsideTheJobObject(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, true)
	runningWithWorker(t, s, 0, job.worker)
	before := transitionRow(t, s, 0)

	_, err := d.control("pause-job", Object{"id": 0})
	if err == nil || !strings.Contains(err.Error(), "outside its Job Object") || !strings.Contains(err.Error(), strconv.Itoa(job.escaped)) || !strings.Contains(err.Error(), "was resumed") {
		t.Fatalf("the refusal does not say what happened: %v", err)
	}
	requireRowUnchanged(t, s, before)
	requireThreads(t, false, "after the refused pause", job.pid, job.counter)
	progress := job.count(t)
	job.counts(t, "the counter to count after the refused pause", func(count int) bool { return count > progress })
}

// A row whose record does not name the group is refused before any thread is touched.
func TestWindowsPauseOfAStaleRowSuspendsNothing(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	stale := Object{"pgid": job.pid, "pid": job.pid, "boot_uuid": job.worker["boot_uuid"], "members": []Object{{"pid": job.pid + 1000000, "birth": fixtureBirth}}}
	runningWithWorker(t, s, 0, stale)
	before := transitionRow(t, s, 0)

	if _, err := d.control("pause-job", Object{"id": 0}); !errors.Is(err, errGroupOwnershipUnverified) {
		t.Fatalf("a stale row was not refused: %v", err)
	}
	requireRowUnchanged(t, s, before)
	requireThreads(t, false, "after the stale pause", job.pid, job.counter)
}

// A paused job can still be killed: terminating the Job Object ends threads that are suspended.
func TestWindowsAPausedJobCanBeKilled(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	if err := d.signal(transitionRow(t, s, 0), syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for pidRunning(job.counter) {
		if time.Now().After(deadline) {
			t.Fatal("the paused job's counter is still running after a kill")
		}
		time.Sleep(time.Millisecond)
	}
}
