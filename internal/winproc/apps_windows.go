//go:build windows

package winproc

import (
	"errors"
	"sync"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

// App is one running process as the hog list reads it. Memory and CPU are zero for a process this user cannot open (a
// system service, another user's process): the list then undercounts rather than guessing.
type App struct {
	PID, ParentPID int
	Mine           bool
	Image          string // the executable's full path, or the snapshot's file name when the path cannot be read
	MemoryBytes    uint64
	CPUPercent     float64
}

// memoryCountersEx2 is PROCESS_MEMORY_COUNTERS_EX2. Microsoft documents PrivateWorkingSetSize for Windows 10 22H2
// with the September 2023 update and later; an older Windows refuses the structure and gets the working set.
type memoryCountersEx2 struct {
	Size                                     uint32
	PageFaultCount                           uint32
	PeakWorkingSetSize, WorkingSetSize       uintptr
	QuotaPeakPagedPool, QuotaPagedPool       uintptr
	QuotaPeakNonPagedPool, QuotaNonPagedPool uintptr
	Pagefile, PeakPagefile, PrivateUsage     uintptr
	PrivateWorkingSetSize                    uintptr
	SharedCommitUsage                        uint64
}

// privateWorkingSetKnown says this Windows reports a private working set: a running process, this one, never has none.
// Without that check a Windows that accepts the structure and does not fill it would read every process as empty.
var privateWorkingSetKnown = sync.OnceValue(func() bool {
	self := &Process{windows.CurrentProcess()}
	size, ok := self.privateWorkingSet()
	return ok && size > 0
})

func (p *Process) privateWorkingSet() (uint64, bool) {
	var memory memoryCountersEx2
	memory.Size = uint32(unsafe.Sizeof(memory))
	r, _, _ := procGetProcessMemoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&memory)), uintptr(memory.Size))
	return uint64(memory.PrivateWorkingSetSize), r != 0
}

// residentBytes is the physical memory the process holds that no other process shares: its private working set. The
// plain working set also counts the DLL and mapped-file pages every process of a browser maps, so summing it over a
// group counts them once per process. The working set stands in only on a Windows that has no private working set; a
// process whose private pages are all trimmed away honestly reads zero.
func (p *Process) residentBytes() (uint64, bool) {
	if privateWorkingSetKnown() {
		return p.privateWorkingSet()
	}
	var basic struct {
		Size                                     uint32
		PageFaultCount                           uint32
		PeakWorkingSetSize, WorkingSetSize       uintptr
		QuotaPeakPagedPool, QuotaPagedPool       uintptr
		QuotaPeakNonPagedPool, QuotaNonPagedPool uintptr
		Pagefile, PeakPagefile                   uintptr
	}
	basic.Size = uint32(unsafe.Sizeof(basic))
	if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&basic)), uintptr(basic.Size)); r != 0 {
		return uint64(basic.WorkingSetSize), true
	}
	return 0, false
}

// Apps lists every running process with its parent, owner, image path, resident memory and lifetime CPU share, from a
// Toolhelp process snapshot and one handle per process.
func Apps() ([]App, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	me, err := winsec.CurrentSID()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	apps := []App{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		pid := int(entry.ProcessID)
		if pid <= 0 {
			continue
		}
		app := App{PID: pid, ParentPID: int(entry.ParentProcessID), Image: windows.UTF16ToString(entry.ExeFile[:])}
		process, openErr := OpenProcess(pid, 0)
		if errors.Is(openErr, ErrExited) {
			continue
		}
		if openErr == nil {
			if !process.Running() {
				process.Close()
				continue
			}
			app.Mine = owner(process, me)
			if path := process.image(); path != "" {
				app.Image = path
			}
			if memory, ok := process.residentBytes(); ok {
				app.MemoryBytes = memory
			}
			var created, exited, kernel, user windows.Filetime
			if windows.GetProcessTimes(process.handle, &created, &exited, &kernel, &user) == nil {
				// Kernel and user times are durations in 100 ns units, not instants, so Nanoseconds (which moves the epoch) is wrong.
				cpu := time.Duration((ticks(kernel) + ticks(user)) * 100)
				if running := now.Sub(time.Unix(0, created.Nanoseconds())); running > 0 {
					app.CPUPercent = float64(cpu) / float64(running) * 100
				}
			}
			process.Close()
		}
		apps = append(apps, app)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return apps, nil
}

func ticks(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
