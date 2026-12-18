//go:build linux

package remote

import (
	"errors"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// platformBirth is the build-selected birth: /proc on Linux.
func (c *controller) platformBirth(pid int) (string, error) { return procBirth(pid) }

// procBirth is the start time in /proc/<pid>/stat, exact to a clock tick. A
// process that is gone or a zombie has no birth. An unreadable entry is an
// error, never "exited".
func procBirth(pid int) (string, error) {
	process, present, err := census.Lookup(census.ProcRoot, pid)
	if err != nil {
		return "", errors.New("Could not establish process identity")
	}
	if !present {
		return "", nil
	}
	return process.RawBirth, nil
}
