//go:build windows

package winproc

import (
	"fmt"
	"sync"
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

var (
	pdh                      = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQuery         = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounter = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData  = pdh.NewProc("PdhCollectQueryData")
	procPdhGetRawCounter     = pdh.NewProc("PdhGetRawCounterValue")
)

// pagingQuery keeps the performance counter query open: the counters are cumulative, so one query serves
// every reading.
var pagingQuery struct {
	sync.Mutex
	query, in, out uintptr
	err            error
	ready          bool
}

// Paging returns the cumulative pages the system has read from and written to the page file since boot
// (the counters \Memory\Pages Input/sec and \Memory\Pages Output/sec, read raw), which the scheduler
// turns into swap rates by differencing.
func Paging() (in, out uint64, err error) {
	pagingQuery.Lock()
	defer pagingQuery.Unlock()
	if !pagingQuery.ready {
		pagingQuery.ready = true
		pagingQuery.err = openPagingQuery()
	}
	if pagingQuery.err != nil {
		return 0, 0, pagingQuery.err
	}
	if status, _, _ := procPdhCollectQueryData.Call(pagingQuery.query); status != 0 {
		return 0, 0, fmt.Errorf("PdhCollectQueryData: 0x%x", status)
	}
	read := func(counter uintptr) (uint64, error) {
		var raw struct {
			Status        uint32
			TimeStamp     windows.Filetime
			First, Second int64
			Multi         uint32
		}
		var kind uint32
		if status, _, _ := procPdhGetRawCounter.Call(counter, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&raw))); status != 0 || raw.First < 0 {
			return 0, fmt.Errorf("PdhGetRawCounterValue: 0x%x", status)
		}
		return uint64(raw.First), nil
	}
	if in, err = read(pagingQuery.in); err != nil {
		return 0, 0, err
	}
	out, err = read(pagingQuery.out)
	return in, out, err
}

func openPagingQuery() error {
	if status, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&pagingQuery.query))); status != 0 {
		return fmt.Errorf("PdhOpenQuery: 0x%x", status)
	}
	for path, counter := range map[string]*uintptr{`\Memory\Pages Input/sec`: &pagingQuery.in, `\Memory\Pages Output/sec`: &pagingQuery.out} {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		if status, _, _ := procPdhAddEnglishCounter.Call(pagingQuery.query, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(counter))); status != 0 {
			return fmt.Errorf("PdhAddEnglishCounter %s: 0x%x", path, status)
		}
	}
	return nil
}
