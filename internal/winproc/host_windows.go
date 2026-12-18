//go:build windows

package winproc

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Memory is the host's physical and commit figures from GlobalMemoryStatusEx.
type Memory struct {
	Load                     uint32 // percent of physical memory in use
	TotalPhys, AvailPhys     uint64
	TotalCommit, AvailCommit uint64
}

func HostMemory() (Memory, error) {
	var status struct {
		Length                                      uint32
		Load                                        uint32
		TotalPhys, AvailPhys                        uint64
		TotalPageFile, AvailPageFile                uint64
		TotalVirtual, AvailVirtual, AvailExtVirtual uint64
	}
	status.Length = uint32(unsafe.Sizeof(status))
	if r, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); r == 0 {
		return Memory{}, err
	}
	return Memory{status.Load, status.TotalPhys, status.AvailPhys, status.TotalPageFile, status.AvailPageFile}, nil
}

// CPUTimes are the host's cumulative idle, kernel and user times in 100 ns units. Kernel includes idle.
type CPUTimes struct{ Idle, Kernel, User uint64 }

func HostCPUTimes() (CPUTimes, error) {
	var idle, kernel, user windows.Filetime
	if r, _, err := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); r == 0 {
		return CPUTimes{}, err
	}
	ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	return CPUTimes{ticks(idle), ticks(kernel), ticks(user)}, nil
}

// Counters are one process's memory, CPU and I/O figures.
type Counters struct {
	PrivateBytes, CPUNanoseconds, ReadBytes, WriteBytes uint64
}

func (p *Process) Counters() (Counters, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(p.handle, &created, &exited, &kernel, &user); err != nil {
		return Counters{}, err
	}
	var memory struct {
		Size                                     uint32
		PageFaults                               uint32
		PeakWorkingSet, WorkingSet               uintptr
		QuotaPeakPagedPool, QuotaPagedPool       uintptr
		QuotaPeakNonPagedPool, QuotaNonPagedPool uintptr
		Pagefile, PeakPagefile, PrivateUsage     uintptr
	}
	memory.Size = uint32(unsafe.Sizeof(memory))
	if r, _, err := procGetProcessMemoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&memory)), uintptr(memory.Size)); r == 0 {
		return Counters{}, err
	}
	var io windows.IO_COUNTERS
	if r, _, err := procGetProcessIoCounters.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&io))); r == 0 {
		return Counters{}, err
	}
	cpu := func(t windows.Filetime) uint64 { return (uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime)) * 100 }
	return Counters{uint64(memory.PrivateUsage), cpu(kernel) + cpu(user), io.ReadTransferCount, io.WriteTransferCount}, nil
}
