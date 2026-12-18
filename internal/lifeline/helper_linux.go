//go:build linux

package lifeline

import (
	"os/exec"
	"runtime"
	"syscall"
)

// StartHelper arranges for the kernel to send SIGTERM to a helper when the thread
// that started it exits. Helpers are what `supervise` launches: never a queue
// worker, and never an agent-remote serve child, which survives its supervisor
// until cleanup is confirmed. This is a second line behind the lifeline pipe.
//
// The signal follows the parent's thread, not its process, so every helper must be
// started from the goroutine RunOnOwnThread gives, which outlives its helpers
// (golang/go#27505). cmd must not have SysProcAttr.Pdeathsig set already.
func StartHelper(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
	return cmd.Start()
}

// RunOnOwnThread runs fn on a goroutine locked to an OS thread that is not the
// program's first one, and ends that thread when fn returns, which signals every
// helper fn started with StartHelper. The first thread never exits, so a goroutine
// the scheduler puts there is parked and fn is tried on a new goroutine.
func RunOnOwnThread(fn func()) {
	done := make(chan struct{})
	var attempt func()
	attempt = func() {
		runtime.LockOSThread()
		if syscall.Gettid() == syscall.Getpid() {
			go attempt()
			select {} // keeps the first thread locked and out of the way
		}
		defer close(done)
		fn()
		// Returning while locked ends the thread.
	}
	go attempt()
	<-done
}
