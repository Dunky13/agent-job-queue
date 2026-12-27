//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// assignProcess is AssignProcessToJobObject, a variable so a test can make the assignment fail.
var assignProcess = windows.AssignProcessToJobObject

// StartGroup starts cmd as the leader of a process group this process creates and owns: a named Job Object (see
// ServiceJobName) holding the leader and everything it starts. Go's exec.Cmd has no hook between creating a process and
// letting it run, so the leader is created suspended, assigned to the Job Object, and only then resumed: it never runs
// a line outside the group, and nothing it starts can be born outside it. PROC_THREAD_ATTRIBUTE_JOB_LIST would avoid
// the suspension but needs CreateProcess called directly, which exec.Cmd does not allow.
//
// The Job Object has JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, so the group ends with its owner: closing the returned Worker
// terminates whatever still runs in it, and so does the owner dying (the kernel closes its handles). That keeps the
// lifetime of a service's children inside the service's: nothing is left behind to find later by a name that vanishes
// with the last handle. It does not have JOB_OBJECT_LIMIT_BREAKAWAY_OK, so a member that asks for
// CREATE_BREAKAWAY_FROM_JOB is refused with access denied instead of leaving the group unseen; the queue worker's Job
// Object allows breakaway for build tools (see CreateWorkerJob), a service's own children do not need it.
//
// The leader also gets its own console process group (CREATE_NEW_PROCESS_GROUP), as the queue worker does, so a
// Ctrl+C or Ctrl+Break aimed at the owner's console does not reach it.
//
// On success the caller owns the Worker, closes it after the leader has been waited for, and may signal the group
// through Worker.Job. On failure nothing is left running or open: a started leader is killed and reaped, so the caller
// must not Wait for cmd again.
func StartGroup(cmd *exec.Cmd) (worker *Worker, err error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			worker = nil
		}
	}()
	// The os.Process handle stays open until Wait, so this PID cannot name another process meanwhile.
	process, err := OpenProcess(cmd.Process.Pid, windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE)
	if err != nil {
		return nil, fmt.Errorf("cannot open the process it started: %w", err)
	}
	defer func() {
		if err != nil {
			process.Close()
		}
	}()
	birth, err := process.Birth()
	if err != nil {
		return nil, fmt.Errorf("cannot read the creation time of the process it started: %w", err)
	}
	id := Identity{cmd.Process.Pid, birth}
	name, err := id.ServiceJobName()
	if err != nil {
		return nil, err
	}
	job, err := createNamedJob(name, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE)
	if err != nil {
		return nil, fmt.Errorf("cannot create the Job Object of the process group: %w", err)
	}
	defer func() {
		if err != nil {
			job.Close() // kill-on-close: nothing the failed start created can outlive it
		}
	}()
	if err = assignProcess(job.handle, process.handle); err != nil {
		return nil, fmt.Errorf("cannot put the process in its Job Object: %w", err)
	}
	if err = resumeStarted(process, id.PID); err != nil {
		return nil, err
	}
	return &Worker{id, job, process}, nil
}

// resumeStarted resumes the one thread of a process created suspended, and refuses anything else: a thread count other
// than one, or a thread that was not suspended exactly once, is not the process StartGroup made.
func resumeStarted(process *Process, pid int) error {
	resumed := 0
	failures, err := eachThread(map[uint32]*Process{uint32(pid): process}, nil, func(handle windows.Handle, _, _ uint32) error {
		defer windows.CloseHandle(handle)
		previous, err := resumeThread(handle)
		if err != nil {
			return err
		}
		if previous != 1 {
			return fmt.Errorf("its thread was suspended %d times, not once", previous)
		}
		resumed++
		return nil
	})
	switch {
	case err != nil:
		return fmt.Errorf("cannot resume the process it started: %w", err)
	case len(failures) > 0:
		return fmt.Errorf("cannot resume the process it started: %v", failures)
	case resumed != 1:
		return errors.New("cannot resume the process it started: its thread was not found")
	}
	return nil
}
