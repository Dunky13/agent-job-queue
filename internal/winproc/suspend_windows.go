//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A Job Object has no stop and continue. Pausing it suspends every thread of every process in it, with the documented
// calls: JobObjectBasicProcessIdList names the processes, a Toolhelp thread snapshot names their threads, and
// SuspendThread and ResumeThread move each thread's suspend count. NtSuspendProcess does it in one call but has no
// Microsoft documentation, so a Windows update may change or remove it; this does not depend on it.

var (
	procSuspendThread        = kernel32.NewProc("SuspendThread")
	procGetProcessIDOfThread = kernel32.NewProc("GetProcessIdOfThread")
	procGetExitCodeThread    = kernel32.NewProc("GetExitCodeThread")
)

// suspendThread is SuspendThread, a variable so a test can make one thread refuse and watch the rollback.
var suspendThread = func(handle windows.Handle) (uint32, error) {
	previous, _, err := procSuspendThread.Call(uintptr(handle))
	if uint32(previous) == ^uint32(0) {
		return 0, err
	}
	return uint32(previous), nil
}

// openMember opens a process of the job, a variable so a test can make one process unreadable.
var openMember = func(pid int) (*Process, error) { return OpenProcess(pid, 0) }

const (
	// suspendCleanPasses is how many passes in a row must suspend nothing new before a job counts as stopped: a
	// thread inside CreateProcess or CreateThread can add one more after a pass that saw nothing.
	suspendCleanPasses = 2
	// maxSuspendPasses bounds the search for a stable job, which a job that keeps starting threads never reaches.
	maxSuspendPasses = 16
	// SYNCHRONIZE lets the handle be waited on, which is how a thread that has exited is told from one that refuses.
	threadAccess = windows.THREAD_SUSPEND_RESUME | windows.THREAD_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
	stillActive  = 259
	// gracePerOperation is the most one Suspend, one rollback, one Resume or one ResumeAll waits in all for threads that
	// answered access denied, which is what a thread that is still ending answers, to be signalled as exited before the
	// refusal counts as real. The wait is shared by the operation, not given to each thread.
	gracePerOperation = 250 * time.Millisecond
)

// suspendBudget bounds a whole Suspend, checked after every thread it suspends and before every pass after the first, so a
// job that keeps starting threads is given up on well inside the 15 seconds the CLI allows the daemon for one control
// request and the 25 the Windows app allows the CLI. The rollback that follows waits at most gracePerOperation more, and
// the pass itself at most gracePerOperation. A variable for a test.
var suspendBudget = 10 * time.Second

// threadExitCode and waitForThread are the two kernel questions threadGone asks about a thread, variables so a test can state
// what an ending thread answers: its exit code is not set yet, and its handle is signalled only after a wait.
var threadExitCode = func(handle windows.Handle) (uint32, bool) {
	var code uint32
	r, _, _ := procGetExitCodeThread.Call(uintptr(handle), uintptr(unsafe.Pointer(&code)))
	return code, r != 0
}

var waitForThread = func(handle windows.Handle, milliseconds uint32) bool {
	event, err := windows.WaitForSingleObject(handle, milliseconds)
	return err == nil && event == windows.WAIT_OBJECT_0
}

// patience is the waiting one operation may still spend on threads that are ending.
type patience struct{ left time.Duration }

func newPatience() *patience { return &patience{gracePerOperation} }

type suspendedThread struct {
	handle   windows.Handle
	pid, tid uint32
}

// Suspension is the threads one Suspend call stopped. Resume starts exactly those, so a thread that something else had
// suspended before stays suspended.
type Suspension struct {
	threads  []suspendedThread
	seen     map[uint32]bool
	patience *patience
	deadline time.Time
}

// Threads is how many threads the suspension holds.
func (s *Suspension) Threads() int { return len(s.threads) }

// Release closes the thread handles and leaves the threads suspended, so a later Job.ResumeAll is the way back.
func (s *Suspension) Release() {
	for _, thread := range s.threads {
		_ = windows.CloseHandle(thread.handle)
	}
	s.threads, s.seen = nil, nil
}

// resumeThread is ResumeThread, a variable so a test can make one thread refuse.
var resumeThread = windows.ResumeThread

// Resume undoes the suspension: one ResumeThread for each SuspendThread. A thread that has exited needs nothing. A thread
// that could not be resumed is named in the error and stays suspended, and the suspension keeps it, with its handle, and
// nothing else: calling Resume again retries exactly those threads and takes no second count from any other.
func (s *Suspension) Resume() error {
	var failed []string
	var kept []suspendedThread
	// Its own wait, so a pause resumed much later is not short of the time its Suspend used.
	wait := newPatience()
	for _, thread := range s.threads {
		if _, err := resumeThread(thread.handle); err != nil && !wait.threadGone(thread.handle, err) {
			failed = append(failed, fmt.Sprintf("thread %d of process %d (%v)", thread.tid, thread.pid, err))
			kept = append(kept, thread)
			continue
		}
		_ = windows.CloseHandle(thread.handle)
	}
	s.threads, s.seen = kept, nil
	if len(failed) > 0 {
		return fmt.Errorf("could not resume %s", strings.Join(failed, ", "))
	}
	return nil
}

// threadGone says the thread has ended: its exit code is set, or its handle is signalled. A thread that is still ending
// answers access denied before it is signalled, so for that error the signal is waited for, out of what is left of the
// operation's patience.
func (p *patience) threadGone(handle windows.Handle, cause error) bool {
	if code, ok := threadExitCode(handle); ok && code != stillActive {
		return true
	}
	wait := time.Duration(0)
	if errors.Is(cause, windows.ERROR_ACCESS_DENIED) {
		wait = p.left
	}
	start := time.Now()
	gone := waitForThread(handle, uint32(wait.Milliseconds()))
	p.left = max(0, p.left-time.Since(start))
	return gone
}

// members opens every running process the job lists, so each PID stays this process's until the caller closes them, and
// keeps only those the Job Object still holds: a PID that exited and was reused after the list is left out. A process
// that cannot be opened is named in unreadable, for the caller to refuse or to report; it is never skipped silently.
func (j *Job) members() (pinned map[uint32]*Process, unreadable []string, err error) {
	pids, err := j.PIDs()
	if err != nil {
		return nil, nil, err
	}
	pinned = map[uint32]*Process{}
	for _, pid := range pids {
		process, err := openMember(pid)
		if errors.Is(err, ErrExited) {
			continue
		}
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("process %d (%v)", pid, err))
			continue
		}
		member, err := process.InJob(j)
		if err != nil {
			process.Close()
			unreadable = append(unreadable, fmt.Sprintf("process %d (cannot tell whether it is in the Job Object: %v)", pid, err))
			continue
		}
		if !member || !process.Running() {
			process.Close()
			continue
		}
		pinned[uint32(pid)] = process
	}
	return pinned, unreadable, nil
}

func closeAll(processes map[uint32]*Process) {
	for _, process := range processes {
		process.Close()
	}
}

// eachThread calls visit with an open handle for every thread of a pinned process that is not in skip. A thread that
// is gone is passed over, and so is one whose id now belongs to another process. A thread that cannot be opened is
// named in failures and the walk goes on. visit owns the handle.
func eachThread(pinned map[uint32]*Process, skip map[uint32]bool, visit func(handle windows.Handle, pid, tid uint32) error) (failures []string, err error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot list threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		pid, tid := entry.OwnerProcessID, entry.ThreadID
		process, ours := pinned[pid]
		if !ours || skip[tid] || !process.Running() {
			continue
		}
		handle, err := windows.OpenThread(threadAccess, false, tid)
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("thread %d of process %d (%v)", tid, pid, err))
			continue
		}
		// The process handle held above keeps pid from naming another process; the thread id could have been reused. A thread
		// whose owner cannot be read is not skipped as if it belonged to another process: the caller is told.
		owner, ownerErr := threadOwner(handle)
		if ownerErr != nil {
			_ = windows.CloseHandle(handle)
			failures = append(failures, fmt.Sprintf("thread %d of process %d (cannot tell which process it belongs to: %v)", tid, pid, ownerErr))
			continue
		}
		if owner != pid {
			_ = windows.CloseHandle(handle)
			continue
		}
		if err = visit(handle, pid, tid); err != nil {
			return failures, err
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return failures, fmt.Errorf("cannot list threads: %w", err)
	}
	return failures, nil
}

// threadOwner is the id of the process the thread belongs to. GetProcessIdOfThread answers 0 when it fails, as when the
// handle lacks THREAD_QUERY_LIMITED_INFORMATION, so a 0 is an error and not a process.
func threadOwner(handle windows.Handle) (uint32, error) {
	owner, _, err := procGetProcessIDOfThread.Call(uintptr(handle))
	if owner == 0 {
		return 0, err
	}
	return uint32(owner), nil
}

// suspendPass suspends every thread of the job's processes that the suspension does not hold yet and returns how many.
// A process or thread it cannot open is an error: a job is not paused while part of it still runs.
func (j *Job) suspendPass(s *Suspension) (int, error) {
	pinned, unreadable, err := j.members()
	if err != nil {
		return 0, err
	}
	defer closeAll(pinned)
	added := 0
	failures, err := eachThread(pinned, s.seen, func(handle windows.Handle, pid, tid uint32) error {
		if _, callErr := suspendThread(handle); callErr != nil {
			gone := s.patience.threadGone(handle, callErr)
			_ = windows.CloseHandle(handle)
			if gone {
				return nil
			}
			return fmt.Errorf("cannot suspend thread %d of process %d: %w", tid, pid, callErr)
		}
		s.threads = append(s.threads, suspendedThread{handle, pid, tid})
		s.seen[tid] = true
		added++
		if time.Now().After(s.deadline) {
			return fmt.Errorf("the job did not settle within %v", suspendBudget)
		}
		return nil
	})
	if err != nil {
		return added, err
	}
	if cannot := append(unreadable, failures...); len(cannot) > 0 {
		return added, fmt.Errorf("cannot open %s", strings.Join(cannot, ", "))
	}
	return added, nil
}

// Suspend stops every thread of every process in the job, then looks again until a pass finds nothing new twice in a
// row, because a process or thread can be created while the first pass runs. A failure, a job that never settles, or one
// that does not settle within suspendBudget resumes everything this call suspended before it returns the error. A held
// Suspension keeps its thread handles, so a thread id it holds cannot name another thread.
func (j *Job) Suspend() (*Suspension, error) {
	s := &Suspension{seen: map[uint32]bool{}, patience: newPatience(), deadline: time.Now().Add(suspendBudget)}
	fail := func(cause error) (*Suspension, error) {
		if err := s.Resume(); err != nil {
			s.Release() // the threads it could not resume stay suspended, and nothing holds them for a retry
			return nil, fmt.Errorf("%w; and %v", cause, err)
		}
		return nil, cause
	}
	for pass, clean := 0, 0; clean < suspendCleanPasses; pass++ {
		if pass == maxSuspendPasses {
			return fail(fmt.Errorf("the job kept starting threads through %d passes", maxSuspendPasses))
		}
		if pass > 0 && time.Now().After(s.deadline) {
			return fail(fmt.Errorf("the job did not settle within %v", suspendBudget))
		}
		added, err := j.suspendPass(s)
		if err != nil {
			return fail(err)
		}
		if added == 0 {
			clean++
		} else {
			clean = 0
		}
	}
	return s, nil
}

// ResumeAll undoes a pause whose Suspension was lost (the daemon restarted): one ResumeThread per thread of every process in
// the job, which takes back the pause's own count and no more, so a suspension that someone else holds on a thread stays
// (a runtime between its SuspendThread and its ResumeThread, a debugger, a process its parent created suspended). It relies
// on the pause having suspended each thread once and on a second pause being refused. It returns how many threads it
// started, and resumes everything it can reach and names what it could not: a process or thread it cannot open, or one
// that refuses. done holds the ids of threads an earlier call already took the pause's count from and is added to: pass the
// same map when repeating after a failure, so a thread that is already resumed is not resumed again and does not lose a
// suspension someone else holds. The ids are the caller's to keep for as long as the pause is being undone.
func (j *Job) ResumeAll(done map[uint32]bool) (int, error) {
	pinned, unreadable, err := j.members()
	if err != nil {
		return 0, err
	}
	defer closeAll(pinned)
	if done == nil {
		done = map[uint32]bool{}
	}
	resumed := 0
	failed := unreadable
	wait := newPatience()
	failures, err := eachThread(pinned, done, func(handle windows.Handle, pid, tid uint32) error {
		defer windows.CloseHandle(handle)
		previous, err := resumeThread(handle)
		if err != nil {
			if !wait.threadGone(handle, err) {
				failed = append(failed, fmt.Sprintf("thread %d of process %d (%v)", tid, pid, err))
			}
			return nil
		}
		done[tid] = true
		// A count of 1 was the pause's alone; more means someone else holds the thread too, and it is still suspended.
		if previous == 1 {
			resumed++
		}
		return nil
	})
	failed = append(failed, failures...)
	if err != nil {
		return resumed, err
	}
	if len(failed) > 0 {
		return resumed, fmt.Errorf("could not resume %s", strings.Join(failed, ", "))
	}
	return resumed, nil
}
