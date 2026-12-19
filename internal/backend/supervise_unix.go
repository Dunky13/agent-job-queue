//go:build unix

package backend

import (
	"os"
	"os/exec"
	"syscall"
)

// superviseIsolate gives a helper its own session, so signals sent to the app's group never
// reach it: only its lifeline and its supervisor end it.
func superviseIsolate(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

// superviseConfine has nothing to add on Unix: the lifeline and, on Linux, the parent-death signal are the guards.
func superviseConfine() (any, error) { return nil, nil }

func superviseTerminate(process *os.Process) { _ = process.Signal(syscall.SIGTERM) }
