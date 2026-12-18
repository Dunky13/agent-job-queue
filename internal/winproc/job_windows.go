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

// ErrJobExists reports a worker Job Object name that is already taken, which means
// a previous process with this PID left members running.
var ErrJobExists = errors.New("a Job Object with this name already exists")

// Job is an open Job Object handle.
type Job struct{ handle windows.Handle }

func (j *Job) Close() { _ = windows.CloseHandle(j.handle) }

// WorkerJobName is the name of the Job Object that holds a worker and its descendants.
// The worker's PID names it; its creation time guards the PID (see Identity).
func WorkerJobName(pid int) string { return `Local\agent-heavy-worker-` + strconv.Itoa(pid) }

func setLimits(handle windows.Handle, flags uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// CreateWorkerJob creates the named Job Object for the calling worker: an owner-only DACL,
// no kill-on-close so a restarted daemon can reopen it, and breakaway allowed so a build tool that
// creates processes with CREATE_BREAKAWAY_FROM_JOB does not fail with access denied.
func CreateWorkerJob(name string) (*Job, error) {
	sd, err := winsec.PrivateDescriptor("GA")
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, _, callErr := procCreateJobObject.Call(uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(pointer)))
	if handle == 0 {
		return nil, callErr
	}
	job := &Job{windows.Handle(handle)}
	if errors.Is(callErr, windows.ERROR_ALREADY_EXISTS) {
		job.Close()
		return nil, ErrJobExists
	}
	if err = setLimits(job.handle, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK); err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

const (
	jobTerminate = 0x0008
	jobQuery     = 0x0004
)

// OpenWorkerJob reopens a worker's Job Object by name to query or terminate it.
func OpenWorkerJob(name string) (*Job, error) {
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, _, callErr := procOpenJobObject.Call(uintptr(jobTerminate|jobQuery|windows.SYNCHRONIZE), 0, uintptr(unsafe.Pointer(pointer)))
	if handle == 0 {
		return nil, callErr
	}
	return &Job{windows.Handle(handle)}, nil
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

// assignSelf is replaced only by tests, to make the refusal reproducible.
var assignSelf = func(job windows.Handle) error {
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}

// AssignSelf puts the calling process in the job, so the command it starts next is born inside.
// Go exposes no thread handle for a suspended start, so the worker joins before it starts anything.
// Windows refuses it when the Job Object this process is in cannot nest, and the error names UI limits when it sees them.
func (j *Job) AssignSelf() error {
	err := assignSelf(j.handle)
	if err == nil {
		return nil
	}
	limits, limitsErr := ImmediateLimits()
	if limitsErr == nil && limits.UILimits != 0 {
		return fmt.Errorf("cannot join the worker Job Object: the terminal or editor that started this command runs it inside a Job Object with UI limits (0x%x), which can prevent nesting. Start the queue from a regular terminal or the Agent Job Queue app: %w", limits.UILimits, err)
	}
	return fmt.Errorf("cannot join the worker Job Object: %w", err)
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
func (j *Job) Terminate(code uint32) error { return windows.TerminateJobObject(j.handle, code) }

// JoinKillOnClose puts the calling process in a new unnamed Job Object that kills its members when
// the last handle closes, which is when this process dies. Members may still break away
// (JOB_OBJECT_LIMIT_BREAKAWAY_OK), so a queue worker the daemon starts with CREATE_BREAKAWAY_FROM_JOB
// outlives the app. The returned job stays open for the life of the process. An error means the
// process stays outside it and the lifeline is the only guard: nesting fails when either Job Object
// sets UI limits.
func JoinKillOnClose() (*Job, error) {
	handle, _, callErr := procCreateJobObject.Call(0, 0)
	if handle == 0 {
		return nil, callErr
	}
	job := &Job{windows.Handle(handle)}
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
