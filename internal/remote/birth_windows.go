//go:build windows

package remote

import (
	"errors"
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
)

// platformBirth is the creation time of the process, to the 100 ns FILETIME resolution, so a PID that is reused never shares
// one with its predecessor. A process that has exited has no birth; one that cannot be read is an error, never "exited".
func (c *controller) platformBirth(pid int) (string, error) {
	birth, err := winproc.Birth(pid)
	if errors.Is(err, winproc.ErrExited) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("Could not establish process identity: %w", err)
	}
	return birth, nil
}

// platformBoot is the boot identity winproc derives from the System process's creation time and the machine GUID.
func (c *controller) platformBoot() (string, error) { return winproc.BootIdentity() }
