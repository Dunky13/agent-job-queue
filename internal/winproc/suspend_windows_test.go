//go:build windows

package winproc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The counting processes append one byte per step to this file, so its size is the work done so far.
const counterEnv = "WINPROC_COUNTER_FILE"

// counterMain counts until it is killed. The one-millisecond pause is its workload, not a wait for anything.
func counterMain() {
	// Said once for the test that checks the counters run without the runtime's own thread suspension.
	if os.WriteFile(os.Getenv(counterEnv)+".godebug", []byte(os.Getenv("GODEBUG")), 0o600) != nil {
		os.Exit(3)
	}
	file, err := os.OpenFile(os.Getenv(counterEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(3)
	}
	for {
		_, _ = file.Write([]byte{'x'})
		time.Sleep(time.Millisecond)
	}
}

// spawnerMain starts counters as fast as it can, each of which joins its Job Object by inheritance, so a Suspend that runs
// meanwhile meets processes that appear while it works.
func spawnerMain() {
	exe, _ := os.Executable()
	for range 40 {
		child := exec.Command(exe)
		child.Env = environment("counter", counterEnv+"="+os.Getenv(counterEnv))
		if child.Start() != nil {
			os.Exit(3)
		}
	}
	time.Sleep(time.Minute)
}

func counted(t *testing.T, file string) int {
	t.Helper()
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return int(info.Size())
}

// until waits for a condition to hold, up to a limit that only a broken test reaches.
func until(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// jobOf runs the mode in an unnamed Job Object of its own (members inherit it) and ends everything in it with the test.
func jobOf(t *testing.T, mode, file string) *Job {
	t.Helper()
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	job := &Job{handle}
	t.Cleanup(job.Close)
	addTo(t, job, mode, file)
	return job
}

// addTo starts the mode as a process of the job.
func addTo(t *testing.T, job *Job, mode, file string) {
	t.Helper()
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment(mode, counterEnv+"="+file)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = job.Terminate()
		_ = cmd.Wait()
	})
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(job.handle, process); err != nil {
		t.Fatal(err)
	}
}

// suspendCounts reports each thread of the processes by the suspend count it had: it suspends the thread once more to read
// the count, then resumes it, so the thread ends as it began.
func suspendCounts(t *testing.T, pids []int) []uint32 {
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
	counts := []uint32{}
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if !wanted[entry.OwnerProcessID] {
			continue
		}
		handle, openErr := windows.OpenThread(threadAccess, false, entry.ThreadID)
		if openErr != nil {
			continue // exited since the snapshot
		}
		previous, suspendErr := suspendThread(handle)
		if suspendErr == nil {
			_, _ = windows.ResumeThread(handle)
			counts = append(counts, previous)
		}
		_ = windows.CloseHandle(handle)
	}
	return counts
}

func requireAll(t *testing.T, counts []uint32, suspended bool, when string) {
	t.Helper()
	if len(counts) == 0 {
		t.Fatalf("%s: no threads found", when)
	}
	for _, count := range counts {
		if (count > 0) != suspended {
			t.Fatalf("%s: suspend counts %v, want every thread suspended=%v", when, counts, suspended)
		}
	}
}

func TestWindowsSuspendStopsEveryProcessOfTheJobAndResumeRestartsThem(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "spawner", file)
	// The spawner's forty counters join as they start; wait for all of them, so the job is the whole tree.
	var pids []int
	until(t, "the spawner's counters to start", func() bool {
		var err error
		pids, err = job.PIDs()
		return err == nil && len(pids) == 41
	})
	until(t, "the counters to count", func() bool { return counted(t, file) > 40 })

	suspension, err := job.Suspend()
	if err != nil {
		t.Fatal(err)
	}
	if suspension.Threads() == 0 {
		t.Fatal("nothing was suspended")
	}
	suspension.Release()
	// That they stopped is the suspend count of every thread; that they start again is the counter growing after the resume.
	stopped := counted(t, file)
	requireAll(t, suspendCounts(t, pids), true, "after Suspend")

	resumed, err := job.ResumeAll()
	if err != nil || resumed == 0 {
		t.Fatalf("resume: %d %v", resumed, err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after ResumeAll")
	until(t, "the counters to count again", func() bool { return counted(t, file) > stopped })

	// Resuming again changes nothing, and neither error nor effect.
	if again, err := job.ResumeAll(); err != nil || again != 0 {
		t.Fatalf("a second resume: %d %v", again, err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after a second ResumeAll")
}

// A pause that is asked for twice still resumes with one resume: the counts go to zero, not to one.
func TestWindowsResumeAllEndsEverySuspendCount(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	for range 2 {
		suspension, err := job.Suspend()
		if err != nil {
			t.Fatal(err)
		}
		suspension.Release()
	}
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	requireAll(t, suspendCounts(t, pids), true, "after two Suspends")
	if _, err = job.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after one ResumeAll")
}

// A thread that refuses to suspend leaves nothing suspended: the threads already stopped are resumed, and the error says which.
func TestWindowsSuspendFailureResumesWhatItSuspended(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	real, calls := suspendThread, 0
	suspendThread = func(handle windows.Handle) (uint32, error) {
		if calls++; calls == 3 {
			return 0, windows.ERROR_ACCESS_DENIED
		}
		return real(handle)
	}
	t.Cleanup(func() { suspendThread = real })
	suspension, err := job.Suspend()
	suspendThread = real
	if err == nil || suspension != nil || !strings.Contains(err.Error(), "cannot suspend thread") {
		t.Fatalf("a refused thread did not fail the suspension in words: %v", err)
	}
	if calls < 3 {
		t.Fatalf("the failure was not reached: %d calls", calls)
	}
	requireAll(t, suspendCounts(t, pids), false, "after the failed Suspend")
	before := counted(t, file)
	until(t, "the counter to count again", func() bool { return counted(t, file) > before })
}

// Every thread is suspended once, however many passes find it: a pass skips the threads the suspension holds, by thread id, so
// the job needs one resume and not several. The test counts SuspendThread calls per thread over a pass that a process joins
// during, which makes the pause run several passes over the same threads.
func TestWindowsSuspendNeverSuspendsAThreadTwice(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	threadID := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetThreadId")
	real, started, calls := suspendThread, false, map[uintptr]int{}
	suspendThread = func(handle windows.Handle) (uint32, error) {
		if !started {
			started = true
			addTo(t, job, "counter", file)
		}
		tid, _, _ := threadID.Call(uintptr(handle))
		calls[tid]++
		return real(handle)
	}
	t.Cleanup(func() { suspendThread = real })
	suspension, err := job.Suspend()
	suspendThread = real
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != suspension.Threads() {
		t.Fatalf("%d threads were suspended but the suspension holds %d", len(calls), suspension.Threads())
	}
	for tid, count := range calls {
		if count != 1 {
			t.Errorf("thread %d was suspended %d times", tid, count)
		}
	}
	// One resume of what the suspension holds starts every thread: no count is left over.
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	if err := suspension.Resume(); err != nil {
		t.Fatal(err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after the one resume")
}

// The counters run without the runtime's own thread suspension (see environment), so the counts the tests read are the
// suspension's alone.
func TestWindowsCountersDoNotSuspendTheirOwnThreads(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	jobOf(t, "counter", file)
	var said []byte
	until(t, "the counter to say what it runs with", func() bool {
		var err error
		said, err = os.ReadFile(file + ".godebug")
		return err == nil && len(said) > 0
	})
	if !strings.Contains(string(said), "asyncpreemptoff=1") {
		t.Fatalf("the counter runs with GODEBUG=%q, so the Go runtime may suspend its threads and a count read after a resume can hold its suspension", said)
	}
}

// A process that joins the job while the first pass runs is found by the next one: nothing in the job keeps running.
func TestWindowsSuspendFindsAProcessThatArrivesMeanwhile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	real, started := suspendThread, false
	suspendThread = func(handle windows.Handle) (uint32, error) {
		if !started {
			started = true
			addTo(t, job, "counter", file)
		}
		return real(handle)
	}
	t.Cleanup(func() { suspendThread = real })
	suspension, err := job.Suspend()
	suspendThread = real
	if err != nil {
		t.Fatal(err)
	}
	suspension.Release()
	pids, err := job.PIDs()
	if err != nil || len(pids) != 2 {
		t.Fatalf("the job's processes: %v %v", pids, err)
	}
	requireAll(t, suspendCounts(t, pids), true, "after a Suspend that a new process joined")
}

// A process that ends while a pass is running does not fail the pause: its threads are gone, so there is nothing to
// suspend, and the rest of the job is still stopped. The first SuspendThread meets a thread whose process was just
// terminated, which answers access denied as an ending thread does.
func TestWindowsSuspendPassesOverAProcessThatEndsMeanwhile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	addTo(t, job, "counter", file)
	until(t, "both counters to count", func() bool { return counted(t, file) > 1 })
	before, err := job.PIDs()
	if err != nil || len(before) != 2 {
		t.Fatalf("the job's processes: %v %v", before, err)
	}
	real, ended := suspendThread, 0
	suspendThread = func(handle windows.Handle) (uint32, error) {
		if ended == 0 {
			owner, _, _ := procGetProcessIDOfThread.Call(uintptr(handle))
			ended = int(owner)
			process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(owner))
			if err != nil {
				t.Error(err)
				return real(handle)
			}
			defer windows.CloseHandle(process)
			if err = windows.TerminateProcess(process, 1); err != nil {
				t.Error(err)
			}
			// The process is gone for good, not just asked to go, before the suspension is attempted.
			if event, err := windows.WaitForSingleObject(process, windows.INFINITE); err != nil || event != windows.WAIT_OBJECT_0 {
				t.Error("the process did not end", event, err)
			}
		}
		return real(handle)
	}
	t.Cleanup(func() { suspendThread = real })
	suspension, err := job.Suspend()
	suspendThread = real
	if err != nil {
		t.Fatalf("a process that ended meanwhile failed the pause: %v", err)
	}
	suspension.Release()
	left := []int{}
	for _, pid := range before {
		if pid != ended {
			left = append(left, pid)
		}
	}
	requireAll(t, suspendCounts(t, left), true, "the survivor after Suspend")
}

// A pass that runs past the budget gives the job back running, in words.
func TestWindowsSuspendGivesUpWhenItsBudgetIsSpent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	budget := suspendBudget
	suspendBudget = -1
	t.Cleanup(func() { suspendBudget = budget })
	suspension, err := job.Suspend()
	suspendBudget = budget
	if err == nil || suspension != nil || !strings.Contains(err.Error(), "did not settle") {
		t.Fatalf("a spent budget did not fail the pause in words: %v", err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after the spent budget")
}

// Resume reaches everything it can: a process it cannot open is named, and every other process still runs again.
func TestWindowsResumeAllResumesWhatItCanReachAndNamesTheRest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	addTo(t, job, "counter", file)
	until(t, "both counters to count", func() bool { return counted(t, file) > 1 })
	pids, err := job.PIDs()
	if err != nil || len(pids) != 2 {
		t.Fatalf("the job's processes: %v %v", pids, err)
	}
	suspension, err := job.Suspend()
	if err != nil {
		t.Fatal(err)
	}
	suspension.Release()

	real, unreadable := openMember, pids[0]
	openMember = func(pid int) (*Process, error) {
		if pid == unreadable {
			return nil, windows.ERROR_ACCESS_DENIED
		}
		return real(pid)
	}
	t.Cleanup(func() { openMember = real })
	resumed, err := job.ResumeAll()
	openMember = real
	if err == nil || !strings.Contains(err.Error(), "process "+strconv.Itoa(unreadable)) || resumed == 0 {
		t.Fatalf("resumed %d with %v", resumed, err)
	}
	requireAll(t, suspendCounts(t, []int{pids[1]}), false, "the reachable process")
	requireAll(t, suspendCounts(t, []int{unreadable}), true, "the unreachable process")
	if _, err = job.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after a resume that reaches both")
}

// A thread that answers access denied while it is still ending is waited for, not failed. The test states what an ending
// thread answers (access denied, an exit code that is not set yet, a handle that is signalled once waited on) through the
// seams, so it does not depend on how quickly a real thread ends, and it shows the wait was made, with the operation's
// whole allowance.
func TestWindowsSuspendWaitsForAThreadThatIsStillEnding(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	realSuspend, realCode, realWait := suspendThread, threadExitCode, waitForThread
	refused, waits := 0, []uint32{}
	suspendThread = func(handle windows.Handle) (uint32, error) {
		if refused++; refused == 1 {
			return 0, windows.ERROR_ACCESS_DENIED
		}
		return realSuspend(handle)
	}
	threadExitCode = func(windows.Handle) (uint32, bool) { return stillActive, true }
	waitForThread = func(handle windows.Handle, milliseconds uint32) bool {
		waits = append(waits, milliseconds)
		return true
	}
	restore := func() { suspendThread, threadExitCode, waitForThread = realSuspend, realCode, realWait }
	t.Cleanup(restore)
	suspension, err := job.Suspend()
	restore()
	if err != nil {
		t.Fatalf("a thread that was still ending failed the pause: %v", err)
	}
	suspension.Release()
	if len(waits) != 1 || waits[0] != uint32(gracePerOperation.Milliseconds()) {
		t.Fatalf("the refusal was not waited on with the whole allowance: %v", waits)
	}
	// The pretended ending thread is taken for gone in its pass and met again in the next, where it suspends for real.
	requireAll(t, suspendCounts(t, pids), true, "after Suspend")
}

// The wait for ending threads is one allowance for the whole operation, not one per thread: a live thread that refuses with
// access denied uses some of it up, and a wait that is answered at once is asked for what was left.
func TestWindowsWaitForEndingThreadsIsSharedByTheOperation(t *testing.T) {
	handle, err := windows.OpenThread(threadAccess, false, windows.GetCurrentThreadId())
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	const allowance = 20 * time.Millisecond
	wait := &patience{left: allowance}
	if wait.threadGone(handle, windows.ERROR_ACCESS_DENIED) {
		t.Fatal("a live thread was called gone")
	}
	if wait.left >= allowance {
		t.Fatalf("a refusal that waited left all of the allowance: %v", wait.left)
	}
	// An error that is not access denied is judged at once, whatever is left.
	if (&patience{left: time.Hour}).threadGone(handle, windows.ERROR_INVALID_HANDLE) {
		t.Fatal("a live thread was called gone")
	}
	// A thread that is signalled within the allowance is gone, and the wait is asked for what was left.
	realCode, realWait := threadExitCode, waitForThread
	asked := uint32(0)
	threadExitCode = func(windows.Handle) (uint32, bool) { return stillActive, true }
	waitForThread = func(_ windows.Handle, milliseconds uint32) bool {
		asked = milliseconds
		return true
	}
	t.Cleanup(func() { threadExitCode, waitForThread = realCode, realWait })
	signalled := &patience{left: allowance}
	if !signalled.threadGone(handle, windows.ERROR_ACCESS_DENIED) || asked != uint32(allowance.Milliseconds()) || signalled.left > allowance {
		t.Fatalf("a signalled thread: asked %d ms, %v left", asked, signalled.left)
	}
}
