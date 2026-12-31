//go:build windows

package winproc

import (
	"fmt"
	"os"
	"sync"
	"syscall"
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

// systemPerformance is the front of SYSTEM_PERFORMANCE_INFORMATION, up to the paging counters this package
// reads. The kernel returns a longer, version-dependent structure; the leading fields are stable.
type systemPerformance struct {
	IdleProcessTime       int64
	IoReadTransferCount   int64
	IoWriteTransferCount  int64
	IoOtherTransferCount  int64
	IoReadOperationCount  uint32
	IoWriteOperationCount uint32
	IoOtherOperationCount uint32
	AvailablePages        uint32
	CommittedPages        uint32
	CommitLimit           uint32
	PeakCommitment        uint32
	PageFaultCount        uint32
	CopyOnWriteCount      uint32
	TransitionCount       uint32
	CacheTransitionCount  uint32
	DemandZeroCount       uint32
	PageReadCount         uint32 // every hard-fault read, page file and mapped files alike
	PageReadIoCount       uint32
	CacheReadCount        uint32
	CacheIoCount          uint32
	DirtyPagesWriteCount  uint32 // pages the modified page writer sent to the page file
	DirtyWriteIoCount     uint32
	MappedPagesWriteCount uint32 // pages written back to mapped files, which are not swap
	MappedWriteIoCount    uint32
	Reserved              [64]byte
}

// Paging returns the cumulative pages written to the page file since boot, for both swap directions. Windows
// keeps no page-file-only read count (PageReadCount includes mapped files), so swap-in mirrors the page-file writes.
// The counters only grow, which the scheduler differences into rates. Pages written come from DirtyPagesWriteCount,
// which leaves out mapped-file write-back, so a linker writing a large output does not look like swapping.
func Paging() (in, out uint64, err error) {
	// The kernel refuses a buffer shorter than the whole structure, which grows with the Windows version.
	buffer := make([]byte, 1024)
	var returned uint32
	if err = windows.NtQuerySystemInformation(windows.SystemPerformanceInformation, unsafe.Pointer(&buffer[0]), uint32(len(buffer)), &returned); err != nil {
		return 0, 0, fmt.Errorf("cannot read the paging counters: %w", err)
	}
	out = uint64((*systemPerformance)(unsafe.Pointer(&buffer[0])).DirtyPagesWriteCount)
	return out, out, nil
}

// enumPageFileInformation is ENUM_PAGE_FILE_INFORMATION. The sizes are in pages.
type enumPageFileInformation struct {
	Size, Reserved                   uint32
	TotalSize, TotalInUse, PeakUsage uintptr
}

var (
	procEnumPageFiles = kernel32.NewProc("K32EnumPageFilesW")
	// EnumPageFilesW reports through a callback with a caller context. The callback is made once and never freed, so it
	// adds to this guarded total instead of carrying a Go pointer through the context.
	pageFileLock  sync.Mutex
	pageFilePages uint64
	pageFileEntry = windows.NewCallback(addPageFile)
)

func addPageFile(_ uintptr, info *enumPageFileInformation, _ uintptr) uintptr {
	pageFilePages += uint64(info.TotalInUse)
	return 1 // TRUE: go on to the next page file
}

// PageFileInUse is the bytes of every page file in use now, from EnumPageFilesW (psapi.h, Windows 7 and later), which Microsoft
// documents as calling back "for each installed pagefile" with sizes "in pages". That is the real page-file use, the figure
// Win32_PageFileUsage gives, and unlike commit charge it needs no subtraction. It needs no rights and starts no process.
func PageFileInUse() (uint64, error) {
	pageFileLock.Lock()
	defer pageFileLock.Unlock()
	pageFilePages = 0
	r, _, err := procEnumPageFiles.Call(pageFileEntry, 0)
	return pageFileBytes(r != 0, err, pageFilePages)
}

// pageFileBytes turns the call's answer into bytes. A machine with no page file has nothing to call back for and uses none:
// the page says nothing of a FALSE answer for it, so a FALSE that carries no error (ERROR_SUCCESS) reads as none. Any other
// error is the API failing, and is returned.
func pageFileBytes(succeeded bool, err error, pages uint64) (uint64, error) {
	if !succeeded {
		if errno, ok := err.(syscall.Errno); !ok || errno != 0 {
			return 0, fmt.Errorf("cannot read the page file use: %w", err)
		}
	}
	return pages * uint64(os.Getpagesize()), nil
}
