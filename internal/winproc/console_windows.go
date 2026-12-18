//go:build windows

package winproc

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

var (
	procAttachConsole = kernel32.NewProc("AttachConsole")
	procFreeConsole   = kernel32.NewProc("FreeConsole")
)

// SendCtrlBreak delivers CTRL_BREAK_EVENT to the process group that pid leads, through the hidden
// console the worker owns. Ctrl+C cannot be used: it is disabled in a new process group.
//
// A process attaches to one console at a time, so run it only in a short-lived helper that has no
// console of its own (started with DETACHED_PROCESS), never in the daemon.
func SendCtrlBreak(pid int) error {
	// The helper has no console, so this only fails when one exists, which the attach then replaces.
	procFreeConsole.Call()
	if r, _, err := procAttachConsole.Call(uintptr(pid)); r == 0 {
		return err
	}
	defer procFreeConsole.Call()
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

// Cancel asks the worker's processes to stop with sendBreak, waits up to grace for them to leave, then
// terminates whatever remains. It returns once the Job Object is empty. The worker's process handle
// stays open until then, so the PID sendBreak receives cannot have been reused by another process. That holds
// only if sendBreak returns after its helper has finished with the PID, which it must.
func (w *Worker) Cancel(sendBreak func(pid int) error, grace time.Duration) error {
	if sendBreak != nil && sendBreak(w.ID.PID) == nil && w.Job.WaitEmpty(grace) {
		return nil
	}
	if err := w.Job.Terminate(); err != nil {
		return err
	}
	return w.Job.waitTerminated()
}

// WaitEmpty reports whether the job's processes all left within grace.
func (j *Job) WaitEmpty(grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if pids, err := j.PIDs(); err == nil && len(pids) == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// waitTerminated waits for the job's processes to be gone after a termination, which is asynchronous.
func (j *Job) waitTerminated() error {
	if !j.WaitEmpty(10 * time.Second) {
		return errors.New("processes in the Job Object did not exit after termination")
	}
	return nil
}
