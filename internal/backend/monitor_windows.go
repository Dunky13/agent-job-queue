//go:build windows

package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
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
	case memory.Load >= 95:
		level = "critical"
	case memory.Load >= 85:
		level = "warning"
	}
	// The page file holds what commit charge exceeds in physical memory.
	swap := uint64(0)
	if committed, resident := memory.TotalCommit-memory.AvailCommit, memory.TotalPhys-memory.AvailPhys; committed > resident {
		swap = committed - resident
	}
	// Kernel time includes idle time. Windows keeps no nice time. There is no cumulative swap counter
	// without performance counters, so swap traffic reads as zero and the swap brake sees only usage.
	system := times.Kernel - times.Idle
	return Object{"totalMemoryBytes": b.total, "availableMemoryBytes": min(b.total, memory.AvailPhys), "cpuCores": b.cores, "cpuTicks": []any{times.User, system, times.Idle, uint64(0)}, "memoryPressure": level, "swapUsedBytes": swap, "swapInBytes": uint64(0), "swapOutBytes": uint64(0), "diskFreeBytes": free, "machine": b.machine}, nil
}

func (b *windowsResourceBackend) Members(pgid int) ([]Object, error) {
	job, err := winproc.OpenWorkerJob(winproc.WorkerJobName(pgid))
	if err != nil {
		return nil, fmt.Errorf("Process resource identities are unavailable")
	}
	defer job.Close()
	pids, err := job.PIDs()
	if err != nil {
		return nil, fmt.Errorf("Process resource identities are unavailable")
	}
	members := []Object{}
	for _, pid := range pids {
		birth, err := winproc.Birth(pid)
		if errors.Is(err, winproc.ErrExited) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("Process resource identities are unavailable")
		}
		members = append(members, Object{"pid": pid, "birth": birth})
	}
	return members, nil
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
	job, err := winproc.OpenWorkerJob(winproc.WorkerJobName(pgid))
	if err != nil {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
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
	started, err := time.Parse("Mon Jan 2 15:04:05.0000000 2006", birth)
	if err != nil {
		return nil, fmt.Errorf("A process resource identity is unavailable")
	}
	return Object{"start": uint64(started.UnixNano()), "memoryBytes": counters.PrivateBytes, "cpuNanoseconds": counters.CPUNanoseconds, "readBytes": counters.ReadBytes, "writeBytes": counters.WriteBytes}, nil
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
