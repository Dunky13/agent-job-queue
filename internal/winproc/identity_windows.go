//go:build windows

package winproc

import (
	"errors"
	"fmt"
)

// ErrReused reports a PID that now belongs to a different process than the one recorded.
var ErrReused = errors.New("the process id now belongs to a different process")

// ErrNotMember reports a process that is not in the Job Object its record names.
var ErrNotMember = errors.New("the process is not in its recorded Job Object")

// Identity names a worker: its PID, its creation time and its named Job Object. The image path is no
// part of it, because the installer renames images.
type Identity struct {
	PID   int
	Birth string
	Job   string
}

// Self returns the identity of the calling process, which must already be in the named Job Object.
func Self(pid int, job string) (Identity, error) {
	birth, err := Birth(pid)
	return Identity{pid, birth, job}, err
}

// Verify opens the Job Object of a recorded identity, if and only if the process with that PID is the
// recorded one (same creation time) and is in that Job Object. Anything else fails closed.
func Verify(id Identity) (*Job, error) {
	process, err := OpenProcess(id.PID, 0)
	if err != nil {
		return nil, err
	}
	defer process.Close()
	if !process.Running() {
		return nil, ErrExited
	}
	birth, err := process.Birth()
	if err != nil {
		return nil, err
	}
	if birth != id.Birth {
		return nil, fmt.Errorf("%w: recorded %s, now %s", ErrReused, id.Birth, birth)
	}
	job, err := OpenWorkerJob(id.Job)
	if err != nil {
		return nil, err
	}
	member, err := process.InJob(job)
	if err != nil || !member {
		job.Close()
		return nil, errors.Join(ErrNotMember, err)
	}
	return job, nil
}
