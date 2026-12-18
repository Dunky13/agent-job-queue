//go:build windows

package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strconv"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// Physical memory load, in percent, from which the host counts as under warning or critical pressure.
const (
	warningMemoryLoad  = 85
	criticalMemoryLoad = 95
	pageSize           = 4096
)

// windowsResourceBackend reads the host from GlobalMemoryStatusEx and GetSystemTimes, and a worker's
// processes from its Job Object and their process counters.
type windowsResourceBackend struct {
	diskPath, machine string
	total, cores      uint64
}

func newPlatformResourceBackend(path string) (ResourceBackend, error) {
	memory, err := winproc.HostMemory()
	if err != nil || memory.TotalPhys == 0 {
		return nil, fmt.Errorf("Host memory counters are unavailable")
	}
	cores := uint64(runtime.NumCPU())
	hash := sha256.Sum256([]byte("windows\x00" + strconv.FormatUint(memory.TotalPhys, 10) + "\x00" + strconv.FormatUint(cores, 10)))
	return &windowsResourceBackend{path, hex.EncodeToString(hash[:])[:24], memory.TotalPhys, cores}, nil
}

func (b *windowsResourceBackend) HostCounters() (Object, error) {
	memory, err := winproc.HostMemory()
	if err != nil || memory.TotalPhys == 0 {
		return nil, fmt.Errorf("Host memory counters are unavailable")
	}
	times, err := winproc.HostCPUTimes()
	if err != nil {
		return nil, fmt.Errorf("Host CPU counters are unavailable")
	}
	var free uint64
	var ignored uint64
	path, err := windows.UTF16PtrFromString(b.diskPath)
	if err != nil || windows.GetDiskFreeSpaceEx(path, &free, &ignored, &ignored) != nil {
		return nil, fmt.Errorf("Available disk capacity is unavailable")
	}
	// Windows has no pressure level. Physical memory in use stands in for it.
	level := "normal"
	switch {
	case memory.Load >= criticalMemoryLoad:
		level = "critical"
	case memory.Load >= warningMemoryLoad:
		level = "warning"
	}
	// The page file holds what commit charge exceeds in physical memory.
	swap := uint64(0)
	if committed, resident := memory.TotalCommit-memory.AvailCommit, memory.TotalPhys-memory.AvailPhys; committed > resident {
		swap = committed - resident
	}
	// Kernel time includes idle time. Windows keeps no nice time.
	system := times.Kernel - times.Idle
	pagesIn, pagesOut, err := winproc.Paging()
	if err != nil {
		return nil, fmt.Errorf("Host paging counters are unavailable")
	}
	return Object{"totalMemoryBytes": b.total, "availableMemoryBytes": min(b.total, memory.AvailPhys), "cpuCores": b.cores, "cpuTicks": []any{times.User, system, times.Idle, uint64(0)}, "memoryPressure": level, "swapUsedBytes": swap, "swapInBytes": pagesIn * pageSize, "swapOutBytes": pagesOut * pageSize, "diskFreeBytes": free, "machine": b.machine}, nil
}

// groupJob opens a worker's Job Object by the name its leader's PID and creation time give. The leader's
// process handle stays open until the caller is done, so the PID cannot be reused meanwhile.
func groupJob(pgid int) (*winproc.Job, *winproc.Process, error) {
	leader, err := winproc.OpenProcess(pgid, 0)
	if err != nil {
		return nil, nil, err
	}
	birth, err := leader.Birth()
	if err != nil {
		leader.Close()
		return nil, nil, err
	}
	name, err := winproc.WorkerJobName(pgid, birth)
	if err != nil {
		leader.Close()
		return nil, nil, err
	}
	job, err := winproc.OpenWorkerJob(name)
	if err != nil {
		leader.Close()
		return nil, nil, err
	}
	return job, leader, nil
}

func (b *windowsResourceBackend) Members(pgid int) ([]Object, error) {
	job, leader, err := groupJob(pgid)
	if err != nil {
		return nil, fmt.Errorf("Process resource identities are unavailable")
	}
	defer leader.Close()
	defer job.Close()
	pids, err := job.PIDs()
	if err != nil {
		return nil, fmt.Errorf("Process resource identities are unavailable")
	}
	members := []Object{}
	for _, pid := range pids {
		member, ok, err := jobMember(job, pid)
		if err != nil {
			return nil, fmt.Errorf("Process resource identities are unavailable")
		}
		if ok {
			members = append(members, member)
		}
	}
	return members, nil
}

// jobMember describes pid if it is running and in job. Membership and birth come from one open handle, so a
// PID that exited and was reused since the Job Object listed it is left out, not taken for a member.
func jobMember(job *winproc.Job, pid int) (Object, bool, error) {
	process, err := winproc.OpenProcess(pid, 0)
	if errors.Is(err, winproc.ErrExited) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer process.Close()
	member, err := process.InJob(job)
	if err != nil {
		return nil, false, err
	}
	birth, err := process.Birth()
	if err != nil {
		return nil, false, err
	}
	if !member || !process.Running() {
		return nil, false, nil
	}
	return Object{"pid": pid, "birth": birth}, true, nil
}

func (b *windowsResourceBackend) Process(pid, pgid int) (Object, error) {
	process, err := winproc.OpenProcess(pid, windows.PROCESS_VM_READ)
	if errors.Is(err, winproc.ErrExited) {
		return nil, errResourceProcessExited
	}
	if err != nil {
		return nil, fmt.Errorf("A process resource counter is unavailable")
	}
	defer process.Close()
	if !process.Running() {
		return nil, errResourceProcessExited
	}
	job, leader, err := groupJob(pgid)
	if err != nil {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
	defer leader.Close()
	defer job.Close()
	member, err := process.InJob(job)
	if err != nil || !member {
		return nil, fmt.Errorf("A process resource identity changed")
	}
	birth, err := process.Birth()
	if err != nil {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
	counters, err := process.Counters()
	if err != nil {
		if !process.Running() {
			return nil, errResourceProcessExited
		}
		return nil, fmt.Errorf("A process resource counter is unavailable")
	}
	started, err := winproc.BirthNanos(birth)
	if err != nil {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
	return Object{"start": started, "memoryBytes": counters.PrivateBytes, "cpuNanoseconds": counters.CPUNanoseconds, "readBytes": counters.ReadBytes, "writeBytes": counters.WriteBytes}, nil
}

func processFootprint(pid int) (int64, bool) {
	process, err := winproc.OpenProcess(pid, windows.PROCESS_VM_READ)
	if err != nil {
		return 0, false
	}
	defer process.Close()
	counters, err := process.Counters()
	return int64(counters.PrivateBytes), err == nil
}

// processPath is "" on Windows: image paths identify no one here, and the hog list does not need them.
func processPath(int) string { return "" }

func responsiblePID(int) int { return 0 }

// processApp is "" on Windows: the hog list has no app attribution there yet.
func processApp(int) string { return "" }
