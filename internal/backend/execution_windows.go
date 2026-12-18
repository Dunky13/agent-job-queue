//go:build windows

package backend

import "errors"

// shortcut: fail-closed stub, replace with GetConsoleMode in the Windows port
func isTerminal(fd int) bool { return false }

// shortcut: fail-closed stub, replace with a PeekNamedPipe check in the Windows port
func RejectPipedInput() error {
	return errors.New("stdin inspection is not supported on windows yet")
}
