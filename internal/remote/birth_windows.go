//go:build windows

package remote

import (
	"errors"
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// processBirth reads a process's creation time, a variable so a test can state what the system answers.
var processBirth = winproc.Birth

// platformBirth is the creation time of the process, to the 100 ns FILETIME resolution, so a PID that is reused never shares
// one with its predecessor. A process that has exited has no birth; one that cannot be read is an error, never "exited".
//
// One refusal is not an error: access denied. Every process this service records, its supervisor and its children, belongs
// to its own user at its own integrity level, and a process can always be opened by its owner, so a recorded PID that now
// answers access denied belongs to some other account's process (a system service that took the number after the child
// exited, which a standard user cannot open). It is not the recorded process, so it has no birth the record can match, and
// the callers that compare births read it as gone. That is an answer about identity only: nothing treats a process with no
// birth as one to signal, and the signal functions open the process themselves and prove its creation time before acting.
// Without this, one such PID would stop phone access from starting and from stopping until that process ended.
func (c *controller) platformBirth(pid int) (string, error) {
	birth, err := processBirth(pid)
	if errors.Is(err, winproc.ErrExited) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("Could not establish process identity: %w", err)
	}
	return birth, nil
}

// platformBoot is the boot identity winproc derives from the System process's creation time and the machine GUID.
func (c *controller) platformBoot() (string, error) { return winproc.BootIdentity() }
