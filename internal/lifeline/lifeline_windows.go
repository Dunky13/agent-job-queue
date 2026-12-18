//go:build windows

package lifeline

import (
	"os"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The app passes the read end of an anonymous pipe as an inheritable handle and names its value in
// AGENT_QUEUE_LIFELINE. The helper reads until the write end closes, which the kernel does when the
// app dies, and then ends itself. A kill-on-close Job Object (internal/winproc) is the second guard.

// watched keeps the handle for the life of the process.
var watched windows.Handle

// Adopt claims the lifeline before the helper can spawn any process. It must be called first from
// every helper entry point. The variable is removed so no environment built from this process
// forwards it, and the handle stops being inheritable so no child holds the read end open.
// Only the long-running commands pass watch. The handle is used only if it is a pipe opened for
// reading alone; anything else is ignored. Adopt reports whether a watcher was started.
func Adopt(watch bool) bool {
	return adopt(watch, terminateSelf)
}

func terminateSelf() { os.Exit(143) }

func adopt(watch bool, onClose func()) bool {
	value, present := os.LookupEnv(Env)
	if !present {
		return false
	}
	_ = os.Unsetenv(Env)
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return false
	}
	handle := windows.Handle(number)
	if !watch || !pipeReadEnd(handle) {
		return false
	}
	_ = windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0)
	watched = handle
	go func() {
		buffer := make([]byte, 64)
		for {
			var read uint32
			if err := windows.ReadFile(handle, buffer, &read, nil); err != nil {
				break
			}
		}
		onClose()
	}()
	return true
}

// pipeReadEnd is true for a pipe whose handle can read and cannot write.
func pipeReadEnd(handle windows.Handle) bool {
	if kind, err := windows.GetFileType(handle); err != nil || kind != windows.FILE_TYPE_PIPE {
		return false
	}
	var block windows.IO_STATUS_BLOCK
	var access uint32
	const fileAccessInformation = 8
	if err := windows.NtQueryInformationFile(handle, &block, (*byte)(unsafe.Pointer(&access)), 4, fileAccessInformation); err != nil {
		return false
	}
	return access&windows.FILE_READ_DATA != 0 && access&windows.FILE_WRITE_DATA == 0
}
