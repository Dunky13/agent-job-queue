//go:build windows

package winproc

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

var (
	procAttachConsole         = kernel32.NewProc("AttachConsole")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
	procSetConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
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
	// The helper shares the console it attached to, so it must ignore the event it sends.
	procSetConsoleCtrlHandler.Call(0, 1)
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

// Cancel asks the job's processes to stop with sendBreak, waits up to grace for them to leave, then
// terminates whatever remains. It returns once the job is empty.
func (j *Job) Cancel(sendBreak func() error, grace time.Duration) error {
	if sendBreak != nil && sendBreak() == nil {
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if pids, err := j.PIDs(); err == nil && len(pids) == 0 {
				return nil
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	if err := j.Terminate(1); err != nil {
		return err
	}
	return j.waitEmpty()
}

// waitEmpty waits for the job's processes to be gone after a termination, which is asynchronous.
func (j *Job) waitEmpty() error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		pids, err := j.PIDs()
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("processes in the Job Object did not exit after termination")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
