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

// withoutAsyncPreemption is the environment for the processes whose suspend counts a test reads, and only those: they pass it
// on to the counters they start. The Go runtime suspends its own threads to preempt a goroutine that has run too long, and a
// goroutine that was running when a pause stopped it looks, once resumed, as if it had run for the whole pause, so a count
// read right after a resume can hold the runtime's suspension. asyncpreemptoff leaves the counts the test's own. Production
// does not set it: the runtime's suspension is real there, and ResumeAll leaves it alone.
func withoutAsyncPreemption(environment []string) []string {
	godebug := "asyncpreemptoff=1"
	if existing := os.Getenv("GODEBUG"); existing != "" {
		godebug = existing + "," + godebug
	}
	return append(environment, "GODEBUG="+godebug)
}

// addTo starts the mode as a process of the job.
func addTo(t *testing.T, job *Job, mode, file string) {
	t.Helper()
	cmd := exec.Command(selfExe(t))
	cmd.Env = withoutAsyncPreemption(environment(mode, counterEnv+"="+file))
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

// threadCounts reports each thread of the processes by the suspend count it had, which it does by suspending the thread once
// more and resuming it, so the thread ends as it began. The key is the thread's id.
func threadCounts(t *testing.T, pids []int) map[uint32]uint32 {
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
	counts := map[uint32]uint32{}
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
			counts[entry.ThreadID] = previous
		}
		_ = windows.CloseHandle(handle)
	}
	return counts
}

func suspendCounts(t *testing.T, pids []int) []uint32 {
	t.Helper()
	counts := []uint32{}
	for _, count := range threadCounts(t, pids) {
		counts = append(counts, count)
	}
	return counts
}

// holdOutside suspends one thread of the process as something other than the pause would (a runtime preempting it, a
// debugger), after checking that the thread belongs to the process, and resumes it when the test ends. among, when given,
// limits the choice to those thread ids. It returns the thread's id.
func holdOutside(t *testing.T, pid int, among map[uint32]bool) uint32 {
	t.Helper()
	var tid uint32
	for id := range threadCounts(t, []int{pid}) {
		if among == nil || among[id] {
			tid = max(tid, id)
		}
	}
	if tid == 0 {
		t.Fatalf("process %d has no thread to hold", pid)
	}
	handle, err := windows.OpenThread(threadAccess, false, tid)
	if err != nil {
		t.Fatal(err)
	}
	if owner, err := threadOwner(handle); err != nil || int(owner) != pid {
		t.Fatalf("thread %d belongs to process %d (%v), not %d", tid, owner, err, pid)
	}
	if _, err = suspendThread(handle); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = windows.ResumeThread(handle)
		_ = windows.CloseHandle(handle)
	})
	return tid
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

	resumed, err := job.ResumeAll(nil)
	if err != nil || resumed == 0 {
		t.Fatalf("resume: %d %v", resumed, err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after ResumeAll")
	until(t, "the counters to count again", func() bool { return counted(t, file) > stopped })

	// Resuming again changes nothing, and neither error nor effect.
	if again, err := job.ResumeAll(nil); err != nil || again != 0 {
		t.Fatalf("a second resume: %d %v", again, err)
	}
	requireAll(t, suspendCounts(t, pids), false, "after a second ResumeAll")
}

// ResumeAll takes back the pause's own count and no more: a thread that something else also holds suspended (a runtime in the
// middle of preempting it, a debugger) stays suspended, and every other thread runs. Clearing the other holder's count too
// would run a thread whose context that holder is about to rewrite.
func TestWindowsResumeAllTakesBackOnlyThePausesCount(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	pids, err := job.PIDs()
	if err != nil || len(pids) != 1 {
		t.Fatalf("the job's processes: %v %v", pids, err)
	}
	outside := holdOutside(t, pids[0], nil)
	suspension, err := job.Suspend()
	if err != nil {
		t.Fatal(err)
	}
	suspension.Release()
	if got := threadCounts(t, pids)[outside]; got != 2 {
		t.Fatalf("the thread has suspend count %d after the pause, want 2", got)
	}
	if _, err = job.ResumeAll(nil); err != nil {
		t.Fatal(err)
	}
	for tid, count := range threadCounts(t, pids) {
		want := uint32(0)
		if tid == outside {
			want = 1
		}
		if count != want {
			t.Fatalf("thread %d has suspend count %d after ResumeAll, want %d (the outside suspension is thread %d)", tid, count, want, outside)
		}
	}
}

// A resume that fails part way keeps the threads that did not resume, with their handles, and nothing else: the retry resumes
// exactly those, so a thread the first attempt resumed, which something else may hold since, loses no count to it.
func TestWindowsASuspensionThatFailsToResumeKeepsWhatDidNotResume(t *testing.T) {
	file := filepath.Join(t.TempDir(), "count")
	job := jobOf(t, "counter", file)
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	pids, err := job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	suspension, err := job.Suspend()
	if err != nil {
		t.Fatal(err)
	}
	if suspension.Threads() < 2 {
		t.Fatalf("the suspension holds %d threads, the test needs two", suspension.Threads())
	}
	refused, resumedIDs := suspension.threads[0].tid, map[uint32]bool{}
	for _, thread := range suspension.threads[1:] {
		resumedIDs[thread.tid] = true
	}
	threadID := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetThreadId")
	real := resumeThread
	resumeThread = func(handle windows.Handle) (uint32, error) {
		if tid, _, _ := threadID.Call(uintptr(handle)); uint32(tid) == refused {
			return 0, windows.ERROR_INVALID_HANDLE
		}
		return real(handle)
	}
	t.Cleanup(func() { resumeThread = real })
	err = suspension.Resume()
	resumeThread = real
	if err == nil || !strings.Contains(err.Error(), "thread "+strconv.Itoa(int(refused))) {
		t.Fatalf("the refused thread was not named: %v", err)
	}
	if suspension.Threads() != 1 || suspension.threads[0].tid != refused {
		t.Fatalf("the suspension keeps %d threads, want only the refused one", suspension.Threads())
	}
	// Something else now holds a thread the first attempt resumed. The retry must not take its count.
	outside := holdOutside(t, pids[0], resumedIDs)
	if err = suspension.Resume(); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if suspension.Threads() != 0 {
		t.Fatalf("a resume that succeeded left %d threads held", suspension.Threads())
	}
	for tid, count := range threadCounts(t, pids) {
		want := uint32(0)
		if tid == outside {
			want = 1
		}
		if count != want {
			t.Fatalf("thread %d has suspend count %d after the retry, want %d (the outside suspension is thread %d)", tid, count, want, outside)
		}
	}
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
		previous, err := real(handle)
		if err == nil {
			// Only a suspension that took: a thread that refused is not held and may be tried again.
			tid, _, _ := threadID.Call(uintptr(handle))
			calls[tid]++
		}
		return previous, err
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
	// The counter says what it runs with before it opens the count file, so once it has counted the answer is there.
	until(t, "the counter to count", func() bool { return counted(t, file) > 0 })
	said, err := os.ReadFile(file + ".godebug")
	if err != nil || !strings.Contains(string(said), "asyncpreemptoff=1") {
		t.Fatalf("the counter runs with GODEBUG=%q (%v), so the Go runtime may suspend its threads and a count read after a resume can hold its suspension", said, err)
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
			owner, err := threadOwner(handle)
			if err != nil {
				t.Error(err)
				return real(handle)
			}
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
	done := map[uint32]bool{}
	resumed, err := job.ResumeAll(done)
	openMember = real
	if err == nil || !strings.Contains(err.Error(), "process "+strconv.Itoa(unreadable)) || resumed == 0 || len(done) == 0 {
		t.Fatalf("resumed %d (%d threads noted) with %v", resumed, len(done), err)
	}
	requireAll(t, suspendCounts(t, []int{pids[1]}), false, "the reachable process")
	requireAll(t, suspendCounts(t, []int{unreadable}), true, "the unreachable process")
	// Someone else now holds a thread of the process that is already resumed. The repeat, given what the first call did,
	// takes nothing more from it: a second count would be the other holder's.
	outside := holdOutside(t, pids[1], done)
	if _, err = job.ResumeAll(done); err != nil {
		t.Fatal(err)
	}
	requireAll(t, suspendCounts(t, []int{unreadable}), false, "the process the repeat reached")
	if got := threadCounts(t, []int{pids[1]})[outside]; got != 1 {
		t.Fatalf("the repeat took a count from a thread it had already resumed: its count is %d, want 1", got)
	}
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

// A thread handle that cannot be asked which process owns it is an error, not a thread of process 0: GetProcessIdOfThread
// needs THREAD_QUERY_LIMITED_INFORMATION and answers 0 without it. eachThread reports such a thread instead of skipping it
// as if it belonged to another process, which would leave it running through a pause.
func TestWindowsThreadOwnerIsAnErrorWhenTheHandleCannotBeAsked(t *testing.T) {
	tid := windows.GetCurrentThreadId()
	blind, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, tid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(blind)
	if owner, err := threadOwner(blind); err == nil {
		t.Fatalf("a handle without query access said its thread belongs to process %d", owner)
	}
	asking, err := windows.OpenThread(windows.THREAD_QUERY_LIMITED_INFORMATION, false, tid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(asking)
	if owner, err := threadOwner(asking); err != nil || int(owner) != os.Getpid() {
		t.Fatalf("the owner is %d (%v), want %d", owner, err, os.Getpid())
	}
}
