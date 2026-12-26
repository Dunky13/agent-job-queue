//go:build windows

package backend

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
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
	job.pid, rest, _ = startFixtureProcessIn(t, withoutAsyncPreemption(), args...)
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

// threadCounts reads each thread of the processes by the suspend count it had, which it does by suspending the thread once
// more and resuming it, so the thread ends as it began. The key is the thread's id.
func threadCounts(t *testing.T, pids ...int) map[uint32]uint32 {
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
	counts := map[uint32]uint32{}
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
			counts[entry.ThreadID] = uint32(previous)
		}
		_ = windows.CloseHandle(handle)
	}
	return counts
}

// requireThreads requires every thread of the processes suspended, or every one running.
func requireThreads(t *testing.T, suspended bool, when string, pids ...int) {
	t.Helper()
	counts := threadCounts(t, pids...)
	if len(counts) == 0 {
		t.Fatalf("%s: found no threads of %v", when, pids)
	}
	for tid, count := range counts {
		if (count > 0) != suspended {
			t.Fatalf("%s: thread %d has suspend count %d, want suspended=%v", when, tid, count, suspended)
		}
	}
}

// holdOutside suspends one thread of the process as something other than the pause would (a runtime preempting it, a
// debugger), after checking that the thread belongs to the process, and resumes it when the test ends. among, when given,
// limits the choice to those thread ids. It returns the thread's id.
func holdOutside(t *testing.T, pid int, among map[uint32]bool) uint32 {
	t.Helper()
	var tid uint32
	for id := range threadCounts(t, pid) {
		if among == nil || among[id] {
			tid = max(tid, id)
		}
	}
	if tid == 0 {
		t.Fatalf("process %d has no thread to hold", pid)
	}
	// Suspending needs THREAD_SUSPEND_RESUME and asking which process owns the thread needs THREAD_QUERY_LIMITED_INFORMATION.
	handle, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, tid)
	if err != nil {
		t.Fatal(err)
	}
	// GetProcessIdOfThread answers 0 when it fails, so a 0 is its error and not a process.
	owner, _, ownerErr := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIdOfThread").Call(uintptr(handle))
	if owner == 0 || int(owner) != pid {
		t.Fatalf("thread %d belongs to process %d (%v), not %d", tid, owner, ownerErr, pid)
	}
	if previous, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("SuspendThread").Call(uintptr(handle)); uint32(previous) == ^uint32(0) {
		t.Fatal("cannot suspend the thread the test holds")
	}
	t.Cleanup(func() {
		_, _ = windows.ResumeThread(handle)
		_ = windows.CloseHandle(handle)
	})
	return tid
}

// The fixtures whose suspend counts the tests read run with the runtime's own thread suspension off, in the worker and in the
// counter it started: see withoutAsyncPreemption.
func TestWindowsFixturesDoNotSuspendTheirOwnThreads(t *testing.T) {
	// startTicker returns once the counter has counted, and the counter says what it runs with before it opens the count file.
	job := startTicker(t, false)
	said, err := os.ReadFile(job.file + ".godebug")
	if err != nil || !strings.Contains(string(said), "asyncpreemptoff=1") {
		t.Fatalf("the counter runs with GODEBUG=%q (%v), so the Go runtime may suspend its threads and a suspend count read after a resume can hold its suspension", said, err)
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

// A daemon that restarted while a job was paused holds no threads; its resume takes back one count from each thread of the job.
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

// A paused job can still be killed: terminating the Job Object ends threads that are suspended. Once the job is gone the
// daemon's sweep lets go of the group, and with it the thread handles the pause held.
func TestWindowsAPausedJobCanBeKilledAndItsHeldThreadsAreReleased(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	heldGroups.Lock()
	held := heldGroups.byPID[job.pid].suspension
	heldGroups.Unlock()
	if held == nil || held.Threads() == 0 {
		t.Fatal("the pause holds no threads")
	}
	// Handles to the job's processes, opened before the kill: terminating a Job Object is asynchronous, and a handle is what
	// says a process has ended.
	pids := []int{job.pid, job.counter}
	ended := []windows.Handle{}
	for _, pid := range pids {
		handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(handle)
		ended = append(ended, handle)
	}
	if err := d.signal(transitionRow(t, s, 0), syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	for i, handle := range ended {
		if event, err := windows.WaitForSingleObject(handle, 30000); err != nil || event != windows.WAIT_OBJECT_0 {
			t.Fatalf("process %d of the killed job did not end: %d %v", pids[i], event, err)
		}
	}
	// The daemon lets go of a group when the Job Object lists no process and the leader is gone (see settled); the test
	// makes no claim about the order in which a process leaves that list and has its handle signalled.
	deadline := time.Now().Add(30 * time.Second)
	for {
		sweepWorkerGroups()
		heldGroups.Lock()
		_, still := heldGroups.byPID[job.pid]
		heldGroups.Unlock()
		if !still {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon still holds the group of a job that was killed")
		}
		time.Sleep(time.Millisecond)
	}
	if held.Threads() != 0 {
		t.Fatalf("the killed job's held threads were not released (%d)", held.Threads())
	}
}

// A pause that cannot be recorded leaves the job running: the row still says Running, so a stopped job would be one the
// operator can neither pause again (it would say already paused) nor resume (the row is not Paused).
func TestWindowsPauseIsUndoneWhenTheRowCannotBeWritten(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	before := transitionRow(t, s, 0)
	if _, err := s.db.Exec(`CREATE TRIGGER refuse_writes BEFORE UPDATE ON queue_jobs BEGIN SELECT RAISE(ABORT, 'the store refused the write'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("pause-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "the store refused the write") || !strings.Contains(err.Error(), "the job was resumed to match its row") {
		t.Fatalf("a refused write was not reported with what was done about it: %v", err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER refuse_writes`); err != nil {
		t.Fatal(err)
	}
	requireRowUnchanged(t, s, before)
	requireThreads(t, false, "after the pause that could not be recorded", job.pid, job.counter)
	heldGroups.Lock()
	holds := heldGroups.byPID[job.pid].suspension != nil
	heldGroups.Unlock()
	if holds {
		t.Fatal("the daemon still holds the pause it undid")
	}
	// The job can be paused and resumed as if nothing had happened.
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatalf("a pause after the undone one: %v", err)
	}
	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	requireThreads(t, false, "after the resume", job.pid, job.counter)
}

// A resume that cannot be recorded puts the job back to paused: the row still says Paused, and a job that ran under it would
// leave the next resume no held threads to match, so it would start every suspended thread of the job.
func TestWindowsResumeIsUndoneWhenTheRowCannotBeWritten(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	other := holdOutside(t, job.counter, nil)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	paused := transitionRow(t, s, 0)
	if _, err := s.db.Exec(`CREATE TRIGGER refuse_writes BEFORE UPDATE ON queue_jobs BEGIN SELECT RAISE(ABORT, 'the store refused the write'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("resume-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "the store refused the write") || !strings.Contains(err.Error(), "the job is paused again to match its row") {
		t.Fatalf("a refused write was not reported with what was done about it: %v", err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER refuse_writes`); err != nil {
		t.Fatal(err)
	}
	requireRowUnchanged(t, s, paused)
	if got := threadCounts(t, job.counter)[other]; got != 2 {
		t.Fatalf("the job does not match its Paused row: the thread has suspend count %d, want 2", got)
	}
	heldGroups.Lock()
	holds := heldGroups.byPID[job.pid].suspension != nil
	heldGroups.Unlock()
	if !holds {
		t.Fatal("the daemon holds no pause for the job it paused again")
	}
	// The next resume is exact again: the thread the test suspended stays suspended.
	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := threadCounts(t, job.counter)[other]; got != 1 {
		t.Fatalf("the resume after the undone one started a thread it had not stopped: suspend count %d, want 1", got)
	}
}

// After a daemon restart the resume takes back the pause's own count and no more: a thread that something else holds
// suspended (a runtime in the middle of preempting it, a debugger) stays suspended, and every other thread runs.
func TestWindowsResumeAfterADaemonRestartLeavesAnOutsideSuspension(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	outside := holdOutside(t, job.counter, nil)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	heldGroups.Lock()
	group := heldGroups.byPID[job.pid]
	group.suspension.Release() // what a restart loses: the handles, not the paused threads
	group.suspension = nil
	heldGroups.Unlock()

	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	for tid, count := range threadCounts(t, job.pid, job.counter) {
		want := uint32(0)
		if tid == outside {
			want = 1
		}
		if count != want {
			t.Fatalf("thread %d has suspend count %d after the resume, want %d (the outside suspension is thread %d)", tid, count, want, outside)
		}
	}
}

// A resume that fails part way keeps what did not resume as the held pause, so the retry is exact: a suspension that something
// else holds on a thread stays, and a resume that succeeds clears the held state. The failure is made up by a seam that
// refuses once and does nothing.
func TestWindowsAResumeThatFailsPartWayIsRetriedFromWhatIsHeld(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	outside := holdOutside(t, job.counter, nil)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	heldGroups.Lock()
	group := heldGroups.byPID[job.pid]
	held := group.suspension
	heldGroups.Unlock()

	real, refuse := resumeHeld, true
	resumeHeld = func(h *winproc.Suspension) error {
		if refuse {
			return errors.New("a thread refused")
		}
		return real(h)
	}
	t.Cleanup(func() { resumeHeld = real })
	paused := transitionRow(t, s, 0)
	if _, err := d.control("resume-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "not fully resumed") {
		t.Fatalf("a resume that failed was not reported: %v", err)
	}
	requireRowUnchanged(t, s, paused)
	heldGroups.Lock()
	kept := group.suspension
	heldGroups.Unlock()
	if kept != held {
		t.Fatal("the pause that did not resume is not held for the retry")
	}

	refuse = false
	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	heldGroups.Lock()
	cleared := group.suspension == nil
	heldGroups.Unlock()
	if !cleared {
		t.Fatal("the held pause was not cleared by a resume that succeeded")
	}
	for tid, count := range threadCounts(t, job.pid, job.counter) {
		want := uint32(0)
		if tid == outside {
			want = 1
		}
		if count != want {
			t.Fatalf("thread %d has suspend count %d after the retry, want %d (the outside suspension is thread %d)", tid, count, want, outside)
		}
	}
}

// After a restart, a resume that fails part way is retried without taking a second count from the threads it already
// resumed: the daemon passes the retry what the first attempt did, and clears it once a resume succeeds.
func TestWindowsAResumeAfterARestartThatFailsPartWayIsRetriedWithoutASecondCount(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	heldGroups.Lock()
	group := heldGroups.byPID[job.pid]
	group.suspension.Release() // what a restart loses: the handles, not the paused threads
	group.suspension = nil
	heldGroups.Unlock()

	real, failures, passed := resumeEverything, 1, 0
	resumeEverything = func(job *winproc.Job, done map[uint32]bool) error {
		passed = len(done)
		err := real(job, done)
		if failures > 0 {
			failures--
			return errors.Join(err, errors.New("a thread refused"))
		}
		return err
	}
	t.Cleanup(func() { resumeEverything = real })
	if _, err := d.control("resume-job", Object{"id": 0}); err == nil || !strings.Contains(err.Error(), "not fully resumed") {
		t.Fatalf("a resume that failed was not reported: %v", err)
	}
	heldGroups.Lock()
	resumed := maps.Clone(group.resumed)
	heldGroups.Unlock()
	if len(resumed) == 0 || passed != 0 {
		t.Fatalf("the daemon kept %d resumed threads (the first attempt was given %d)", len(resumed), passed)
	}
	// The first attempt resumed the job; now something else suspends a thread it resumed, and the retry must leave that.
	outside := holdOutside(t, job.counter, resumed)

	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if passed != len(resumed) {
		t.Fatalf("the retry was given %d resumed threads, want %d", passed, len(resumed))
	}
	heldGroups.Lock()
	cleared := group.resumed == nil
	heldGroups.Unlock()
	if !cleared {
		t.Fatal("what the failed attempt did was not cleared by a resume that succeeded")
	}
	if got := threadCounts(t, job.counter)[outside]; got != 1 {
		t.Fatalf("the retry took a second count from a thread already resumed: suspend count %d, want 1", got)
	}
}

// A resume starts what the pause stopped and nothing else: a thread that something else had suspended stays suspended, and
// the daemon lets go of its handles once the pause is undone.
func TestWindowsResumeStartsOnlyWhatThePauseStopped(t *testing.T) {
	d, s, _, _ := corruptedDaemon(t)
	job := startTicker(t, false)
	runningWithWorker(t, s, 0, job.worker)
	other := holdOutside(t, job.counter, nil)

	if _, err := d.control("pause-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	if got := threadCounts(t, job.counter)[other]; got != 2 {
		t.Fatalf("the thread has suspend count %d after the pause, want 2", got)
	}
	if _, err := d.control("resume-job", Object{"id": 0}); err != nil {
		t.Fatal(err)
	}
	for tid, count := range threadCounts(t, job.pid, job.counter) {
		want := uint32(0)
		if tid == other {
			want = 1
		}
		if count != want {
			t.Fatalf("thread %d has suspend count %d after the resume, want %d (the test's own suspension is thread %d)", tid, count, want, other)
		}
	}
	heldGroups.Lock()
	holds := heldGroups.byPID[job.pid].suspension != nil
	heldGroups.Unlock()
	if holds {
		t.Fatal("the daemon still holds a pause it has resumed")
	}
}
