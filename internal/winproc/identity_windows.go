//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"os"
)

// ErrReused reports a PID that now belongs to a different process than the one recorded.
var ErrReused = errors.New("the process id now belongs to a different process")

// ErrNotMember reports a process that is not in the Job Object its record names.
var ErrNotMember = errors.New("the process is not in its recorded Job Object")

// Identity names a worker by its PID and creation time; its named Job Object follows from both. The image
// path is no part of it, because the installer renames images.
type Identity struct {
	PID   int
	Birth string
}

// SelfIdentity is the identity of the calling process.
func SelfIdentity() (Identity, error) {
	birth, err := Birth(os.Getpid())
	return Identity{os.Getpid(), birth}, err
}

// JobName is the name of the identity's Job Object.
func (id Identity) JobName() (string, error) { return WorkerJobName(id.PID, id.Birth) }

// Worker is a verified worker: its process and Job Object, both held open. The open process handle pins
// the PID, so nothing done through a Worker can reach a different process that reuses it.
type Worker struct {
	ID      Identity
	Job     *Job
	process *Process
}

func (w *Worker) Close() {
	w.Job.Close()
	w.process.Close()
}

// OpenIdentified opens the process id names, with extra rights, if and only if it still runs and has the recorded
// creation time. The handle pins the PID, so nothing done through it can reach a different process that reuses it. A
// process that is gone is ErrExited and one whose PID now belongs to another is ErrReused.
func OpenIdentified(id Identity, extra uint32) (*Process, error) {
	process, err := OpenProcess(id.PID, extra)
	if err != nil {
		return nil, err
	}
	if !process.Running() {
		process.Close()
		return nil, ErrExited
	}
	birth, err := process.Birth()
	if err != nil {
		process.Close()
		return nil, err
	}
	if birth != id.Birth {
		process.Close()
		return nil, fmt.Errorf("%w: recorded %s, now %s", ErrReused, id.Birth, birth)
	}
	return process, nil
}

// ServiceJobName is the name of the identity's Job Object when a service started the process with StartGroup.
func (id Identity) ServiceJobName() (string, error) { return ServiceJobName(id.PID, id.Birth) }

// Verify opens the Job Object of a recorded identity, if and only if the process with that PID is the
// recorded one (same creation time) and is in that Job Object. Anything else fails closed.
func Verify(id Identity) (*Worker, error) { return verify(id, Identity.JobName) }

// VerifyService is Verify for a process a service started with StartGroup.
func VerifyService(id Identity) (*Worker, error) { return verify(id, Identity.ServiceJobName) }

func verify(id Identity, jobName func(Identity) (string, error)) (*Worker, error) {
	process, err := OpenIdentified(id, 0)
	if err != nil {
		return nil, err
	}
	name, err := jobName(id)
	if err != nil {
		process.Close()
		return nil, err
	}
	job, err := OpenWorkerJob(name)
	if err != nil {
		process.Close()
		return nil, err
	}
	member, err := process.InJob(job)
	if err != nil || !member {
		job.Close()
		process.Close()
		return nil, errors.Join(ErrNotMember, err)
	}
	return &Worker{id, job, process}, nil
}
