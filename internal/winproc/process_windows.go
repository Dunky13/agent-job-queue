//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// BirthLayout is the census birth form (see internal/census) with the 100 ns
// resolution FILETIME offers, so a reused PID never shares a birth with its predecessor.
const BirthLayout = "Mon Jan 2 15:04:05.0000000 2006"

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procIsProcessInJob       = kernel32.NewProc("IsProcessInJob")
	procOpenJobObject        = kernel32.NewProc("OpenJobObjectW")
	procCreateJobObject      = kernel32.NewProc("CreateJobObjectW")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGetProcessIoCounters = kernel32.NewProc("GetProcessIoCounters")
	procGetProcessMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
)

// ErrExited reports a process that is gone or has no running state left.
var ErrExited = errors.New("the process has exited")

// Process is an open handle to a process, queried by identity and counters.
type Process struct{ handle windows.Handle }

// OpenProcess opens pid with the rights the identity and counter queries need.
func OpenProcess(pid int, extra uint32) (*Process, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("invalid process id %d", pid)
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|extra, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil, ErrExited
		}
		return nil, err
	}
	return &Process{handle}, nil
}

func (p *Process) Close() { _ = windows.CloseHandle(p.handle) }

// ImagePath is the full path of the process's executable, or "" when it cannot be read.
func ImagePath(pid int) string {
	process, err := OpenProcess(pid, 0)
	if err != nil {
		return ""
	}
	defer process.Close()
	return process.image()
}

func (p *Process) image() string {
	buffer := make([]uint16, windows.MAX_PATH*4)
	size := uint32(len(buffer))
	if windows.QueryFullProcessImageName(p.handle, 0, &buffer[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(buffer[:size])
}

// Describe names a process for a diagnostic: pid, image file name and whether it still runs.
func Describe(pid int) string {
	process, err := OpenProcess(pid, 0)
	if err != nil {
		return fmt.Sprintf("%d (%v)", pid, err)
	}
	defer process.Close()
	state := "exited"
	if process.Running() {
		state = "running"
	}
	image := "unknown image"
	if path := process.image(); path != "" {
		image = filepath.Base(path)
	}
	return fmt.Sprintf("%d %s %s", pid, image, state)
}

// WaitExit waits up to limit for the process to end and says whether it did. It waits on the handle, so it returns the moment
// the process ends and never meets another process that reuses the PID.
func (p *Process) WaitExit(limit time.Duration) bool {
	event, err := windows.WaitForSingleObject(p.handle, uint32(limit.Milliseconds()))
	return err == nil && event == windows.WAIT_OBJECT_0
}

// Terminate ends the process the way SIGKILL does. The handle needs PROCESS_TERMINATE (see OpenProcess).
func (p *Process) Terminate() error { return windows.TerminateProcess(p.handle, TerminatedCode) }

// Running is false once the process has exited, even while a handle to it is open.
func (p *Process) Running() bool {
	event, err := windows.WaitForSingleObject(p.handle, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// Birth is the creation time in the census form. A creation time identifies one
// process for good, where a PID is reused after the process exits.
func (p *Process) Birth() (string, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(p.handle, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return time.Unix(0, created.Nanoseconds()).UTC().Format(BirthLayout), nil
}

// Birth opens pid and returns its creation time.
func Birth(pid int) (string, error) {
	process, err := OpenProcess(pid, 0)
	if err != nil {
		return "", err
	}
	defer process.Close()
	if !process.Running() {
		return "", ErrExited
	}
	return process.Birth()
}

// InJob reports whether the process belongs to job, or to any job when job is nil.
func (p *Process) InJob(job *Job) (bool, error) {
	var handle windows.Handle
	if job != nil {
		handle = job.handle
	}
	var result int32
	if r, _, err := procIsProcessInJob.Call(uintptr(p.handle), uintptr(handle), uintptr(unsafe.Pointer(&result))); r == 0 {
		return false, err
	}
	return result != 0, nil
}

// BirthNanos is a birth in nanoseconds since the Unix epoch, for counters that need a number.
func BirthNanos(birth string) (uint64, error) {
	parsed, err := time.Parse(BirthLayout, birth)
	if err != nil {
		return 0, err
	}
	return uint64(parsed.UnixNano()), nil
}
