//go:build windows

package backend

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procPeekNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

func isTerminal(fd int) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}

// RejectPipedInput refuses input that is already waiting in a pipe, as on Unix. A console, a file or
// NUL stay allowed, and queued workers always receive EOF.
func RejectPipedInput() error {
	handle := windows.Handle(os.Stdin.Fd())
	if kind, err := windows.GetFileType(handle); err != nil || kind != windows.FILE_TYPE_PIPE {
		return nil
	}
	var available uint32
	if r, _, err := procPeekNamedPipe.Call(uintptr(handle), 0, 0, 0, uintptr(unsafe.Pointer(&available)), 0); r == 0 {
		// A pipe whose writer is gone has nothing to read.
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) {
			return nil
		}
		return err
	}
	if available > 0 {
		return errors.New("Piped/heredoc input is unsupported; use argv or an explicit input file. Queued commands receive stdin EOF")
	}
	return nil
}
