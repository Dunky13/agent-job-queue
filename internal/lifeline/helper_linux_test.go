//go:build linux

package lifeline

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestHelperDiesWithItsStartingThread starts a long-running child from a locked
// goroutine, lets the goroutine return, and requires SIGTERM. A child started
// with a plain Start has no such signal, so a sibling control proves the
// signal comes from StartHelper and not from the test ending.
func TestHelperDiesWithItsStartingThread(t *testing.T) {
	helper, control := exec.Command("sleep", "60"), exec.Command("sleep", "60")
	var started error
	RunOnOwnThread(func() { started = StartHelper(helper) })
	if started != nil {
		t.Fatal(started)
	}
	if err := control.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.Process.Kill(); _ = control.Wait() })
	err := helper.Wait()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("helper ended with %v, want SIGTERM", err)
	}
	if err := control.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the control child must still run: %v", err)
	}
}
