//go:build windows

package backend

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// superviseConfine is the second guard behind the lifeline (ADR 0014, decision 8): this process joins a
// kill-on-close Job Object that its helpers inherit, so the app killing supervise, or supervise dying, ends
// every helper. The daemon's workers leave it (winproc.BreakawayFlag), so queue jobs outlive the app. An
// error leaves the lifeline as the only guard, which is reported but never fatal. The returned job stays open
// for the life of the process.
func superviseConfine() (any, error) { return winproc.JoinKillOnClose() }

// superviseIsolate gives a helper its own process group and no console window, so a console event aimed at
// the app never reaches it. WP4b part 2's daemon wiring (PR 169) owns the worker Job Objects and the
// Windows acceptance for these helpers.
func superviseIsolate(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW, HideWindow: true}
	return nil
}

// superviseTerminate does nothing: Windows has no SIGTERM, and closing the helper's lifeline is
// its graceful stop (internal/lifeline).
func superviseTerminate(*os.Process) {}
