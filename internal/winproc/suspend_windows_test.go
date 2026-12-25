//go:build windows

package winproc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	stopped := counted(t, file)
	requireAll(t, suspendCounts(t, pids), true, "after Suspend")
	if counted(t, file) != stopped {
		t.Fatal("the counters made progress while suspended")
	}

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
