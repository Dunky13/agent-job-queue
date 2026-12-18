//go:build windows

package lifeline

import (
	"os"
	"strconv"
	"sync"
	"syscall"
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

// A helper that registers with Notify gets its ordinary shutdown path, as SIGTERM gives on Unix.
// One that does not is ended outright, because nothing else would stop it.
var (
	mu        sync.Mutex
	listeners []chan<- os.Signal
)

// Notify sends SIGTERM to c when the lifeline closes, so the caller shuts down in order.
func Notify(c chan<- os.Signal) {
	mu.Lock()
	defer mu.Unlock()
	listeners = append(listeners, c)
}

func terminateSelf() {
	mu.Lock()
	defer mu.Unlock()
	sent := false
	for _, c := range listeners {
		select {
		case c <- syscall.SIGTERM:
			sent = true
		default:
			// A full buffer already holds a wakeup the helper has not read yet.
			sent = sent || (cap(c) > 0 && len(c) == cap(c))
		}
	}
	// A helper nobody could tell would otherwise run on unsupervised.
	if !sent {
		os.Exit(143)
	}
}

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
	// Like close-on-exec on Unix, whatever the helper does next: no child may hold the read end open.
	_ = windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0)
	if !watch || !pipeReadEnd(handle) {
		return false
	}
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
