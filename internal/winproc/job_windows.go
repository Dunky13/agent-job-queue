//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"strconv"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

// ErrJobExists reports a Job Object name that is already taken. A name carries the PID and the creation time of the
// process it is for, and its prefix says which kind of group it names (a queue worker's, or a service child's, see
// ServiceJobName), so it is taken only by the same process creating the same kind of Job Object twice, or by someone
// who squatted on it.
var ErrJobExists = errors.New("a Job Object with this name already exists")

// TerminatedCode is the exit code of processes ended by Job Object termination, matching Unix SIGKILL.
const TerminatedCode = 137

// Job is an open Job Object handle.
type Job struct{ handle windows.Handle }

func (j *Job) Close() { _ = windows.CloseHandle(j.handle) }

// WorkerJobName is the name of the Job Object that holds a worker and its descendants. It carries the PID
// and the creation time, so a reused PID never reaches the Job Object of its predecessor. A named Job
// Object loses its name when its last handle closes even while members live, so whoever must cancel the
// worker later (the daemon) keeps a handle open for the queue job's lifetime.
func WorkerJobName(pid int, birth string) (string, error) {
	nanos, err := BirthNanos(birth)
	if err != nil {
		return "", err
	}
	return `Local\agent-heavy-worker-` + strconv.Itoa(pid) + "-" + strconv.FormatUint(nanos/100, 10), nil
}

// ServiceJobName is the name of the Job Object a service creates for a child it starts (see StartGroup). Its prefix is
// not the queue worker's, so a worker and a service child never meet on one name, and a service cannot be made to
// signal a worker's group, or the other way round, through a recorded PID and creation time.
func ServiceJobName(pid int, birth string) (string, error) {
	nanos, err := BirthNanos(birth)
	if err != nil {
		return "", err
	}
	return `Local\agent-heavy-service-` + strconv.Itoa(pid) + "-" + strconv.FormatUint(nanos/100, 10), nil
}

func setLimits(handle windows.Handle, flags uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// CreateWorkerJob creates the named Job Object for the calling worker: an owner-only DACL, no
// kill-on-close so a restarted daemon can reopen it, and breakaway allowed so a build tool that
// creates processes with CREATE_BREAKAWAY_FROM_JOB does not fail with access denied. It returns
// the worker's identity, which names the Job Object.
func CreateWorkerJob() (*Job, Identity, error) {
	id, err := SelfIdentity()
	if err != nil {
		return nil, id, err
	}
	name, err := id.JobName()
	if err != nil {
		return nil, id, err
	}
	job, err := createNamedJob(name, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	return job, id, err
}

// createNamedJob creates the owner-only Job Object name with the given limit flags.
func createNamedJob(name string, flags uint32) (*Job, error) {
	attributes, err := winsec.PrivateAttributes("GA")
	if err != nil {
		return nil, err
	}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	// The x/sys wrapper hides ERROR_ALREADY_EXISTS, which says the name was taken, so call it directly.
	handle, _, callErr := procCreateJobObject.Call(uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(pointer)))
	if handle == 0 {
		return nil, callErr
	}
	job := &Job{windows.Handle(handle)}
	if errors.Is(callErr, windows.ERROR_ALREADY_EXISTS) {
		job.Close()
		return nil, ErrJobExists
	}
	if err = setLimits(job.handle, flags); err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

const (
	jobTerminate = 0x0008
	jobQuery     = 0x0004
)

// OpenWorkerJob reopens a worker's Job Object by name to query or terminate it. Only a Job Object the
// current user owns is returned, so a name another user squats on fails closed.
func OpenWorkerJob(name string) (*Job, error) {
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, _, callErr := procOpenJobObject.Call(uintptr(jobTerminate|jobQuery|windows.SYNCHRONIZE|windows.READ_CONTROL), 0, uintptr(unsafe.Pointer(pointer)))
	if handle == 0 {
		return nil, callErr
	}
	job := &Job{windows.Handle(handle)}
	descriptor, err := windows.GetSecurityInfo(job.handle, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err == nil {
		var owner *windows.SID
		owner, _, err = descriptor.Owner()
		var me *windows.SID
		if err == nil {
			if me, err = winsec.CurrentSID(); err == nil && !windows.EqualSid(owner, me) {
				err = errors.New("the Job Object is owned by another user")
			}
		}
	}
	if err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

// Limits describes the Job Object a process is immediately in.
type Limits struct {
	InJob     bool
	Breakaway bool // JOB_OBJECT_LIMIT_BREAKAWAY_OK, so CREATE_BREAKAWAY_FROM_JOB may be used
	UILimits  uint32
}

// ImmediateLimits queries the calling process's own Job Object with a null handle. A child cannot
// break away when this Job Object forbids it, even if a parent job allows it.
func ImmediateLimits() (Limits, error) {
	self := &Process{windows.CurrentProcess()}
	in, err := self.InJob(nil)
	if err != nil || !in {
		return Limits{}, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err = windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return Limits{}, fmt.Errorf("cannot read the Job Object this process is in: %w", err)
	}
	var ui windows.JOBOBJECT_BASIC_UI_RESTRICTIONS
	if err = windows.QueryInformationJobObject(0, windows.JobObjectBasicUIRestrictions, uintptr(unsafe.Pointer(&ui)), uint32(unsafe.Sizeof(ui)), nil); err != nil {
		return Limits{}, fmt.Errorf("cannot read the Job Object UI limits: %w", err)
	}
	flags := info.BasicLimitInformation.LimitFlags
	return Limits{
		InJob:     true,
		Breakaway: flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0,
		UILimits:  ui.UIRestrictionsClass,
	}, nil
}

// AssignSelf puts the calling process in the job, so the command it starts next is born inside.
// Go exposes no thread handle for a suspended start, so the worker joins before it starts anything.
// A failure reports the limits of the Job Object the process is in, without guessing a cause. Microsoft's
// documentation says a nested Job Object with UI limits can block nesting; windows-2022 and windows-2025
// allowed a limit-free worker Job Object under a parent with UI limits, and other builds may refuse. A refusal
// ends the queue job rather than running its command outside a group that can be cancelled.
func (j *Job) AssignSelf() error {
	err := windows.AssignProcessToJobObject(j.handle, windows.CurrentProcess())
	if err == nil {
		return nil
	}
	limits, limitsErr := ImmediateLimits()
	switch {
	case limitsErr != nil:
		return fmt.Errorf("cannot join the worker Job Object: %w", err)
	case !limits.InJob:
		return fmt.Errorf("cannot join the worker Job Object (this process is in no other Job Object): %w", err)
	}
	return fmt.Errorf("cannot join the worker Job Object (the Job Object this process is in: breakaway %v, UI limits 0x%x): %w", limits.Breakaway, limits.UILimits, err)
}

// PIDs lists the processes in the job.
func (j *Job) PIDs() ([]int, error) {
	capacity := 64
	for {
		// The two uint32 header fields occupy the first 8 bytes, then the list starts.
		offset := 8 / int(unsafe.Sizeof(uintptr(0)))
		buffer := make([]uintptr, offset+capacity)
		var returned uint32
		err := windows.QueryInformationJobObject(j.handle, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&buffer[0])), uint32(len(buffer))*uint32(unsafe.Sizeof(uintptr(0))), &returned)
		header := (*[2]uint32)(unsafe.Pointer(&buffer[0]))
		if errors.Is(err, windows.ERROR_MORE_DATA) {
			capacity = int(header[0]) + 16
			continue
		}
		if err != nil {
			return nil, err
		}
		pids := make([]int, 0, header[1])
		for _, value := range buffer[offset : offset+int(header[1])] {
			pids = append(pids, int(value))
		}
		return pids, nil
	}
}

// Terminate kills every process in the job.
func (j *Job) Terminate() error { return windows.TerminateJobObject(j.handle, TerminatedCode) }

// JoinKillOnClose puts the calling process in a new unnamed Job Object that kills its members when
// the last handle closes, which is when this process dies. Members may still break away
// (JOB_OBJECT_LIMIT_BREAKAWAY_OK), so a queue worker the daemon starts with CREATE_BREAKAWAY_FROM_JOB
// outlives the app. The returned job stays open for the life of the process. An error means the
// process stays outside it and the lifeline is the only guard.
func JoinKillOnClose() (*Job, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	job := &Job{handle}
	if err := setLimits(job.handle, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK); err != nil {
		job.Close()
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(job.handle, windows.CurrentProcess()); err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

// BreakawayFlag is the process creation flag that leaves the immediate Job Object, or 0 when that
// Job Object forbids it. Using the flag against a job that forbids it makes CreateProcess fail.
func BreakawayFlag() (uint32, error) {
	limits, err := ImmediateLimits()
	if err != nil {
		return 0, err
	}
	if limits.Breakaway {
		return windows.CREATE_BREAKAWAY_FROM_JOB, nil
	}
	return 0, nil
}
