//go:build linux

package remote

import (
	"fmt"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// platformBirth is the build-selected birth: /proc on Linux.
func (c *controller) platformBirth(pid int) (string, error) { return procBirth(pid) }

// platformBoot is the build-selected boot identity: the kernel's boot id.
func (c *controller) platformBoot() (string, error) {
	return linuxBootIdentity(census.LinuxBootIdentity)
}

// procBirth is the start time in /proc/<pid>/stat, exact to a clock tick. A
// process that is gone or a zombie has no birth. An unreadable entry is an
// error, never "exited".
func procBirth(pid int) (string, error) {
	process, present, err := census.Lookup(census.ProcRoot, pid)
	if err != nil {
		// Keep the cause: a hidden /proc carries its remedy.
		return "", fmt.Errorf("Could not establish process identity: %w", err)
	}
	if !present {
		return "", nil
	}
	return process.RawBirth, nil
}
