//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// What `setup next` reads on Windows besides the installation: whether an installer is running, and who holds the queue's
// lifetime locks. Both are reads. The lock probe takes a lock for an instant, as the update gate's does, and lets it go.

// installerMutex is the name the installer owns while it renames, copies and rolls back (ADR 0015); the app's side is
// InstallerLock.cs. An open handle to it means an installer is inside.
const installerMutex = `Local\AgentQueue.Installer`

// installerRunning says whether an installer holds its mutex. A mutex this process may not open is some other process's:
// it counts as held, so setup waits instead of judging files an installer is replacing.
func installerRunning() bool {
	name, err := windows.UTF16PtrFromString(installerMutex)
	if err != nil {
		return false
	}
	handle, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	_ = windows.CloseHandle(handle)
	return true
}

var (
	rstrtmgr           = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession = rstrtmgr.NewProc("RmStartSession")
	procRmRegister     = rstrtmgr.NewProc("RmRegisterResources")
	procRmGetList      = rstrtmgr.NewProc("RmGetList")
	procRmEndSession   = rstrtmgr.NewProc("RmEndSession")
)

// rmProcessInfo is RM_PROCESS_INFO: the process (id and creation time), its display names, its type and status, its
// terminal-services session and whether it restarts. Its size is the contract with rstrtmgr.dll.
type rmProcessInfo struct {
	ProcessID        uint32
	StartTime        windows.Filetime
	AppName          [256]uint16
	ServiceShortName [64]uint16
	ApplicationType  int32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

const (
	_ = uint(668 - unsafe.Sizeof(rmProcessInfo{}))
	_ = uint(unsafe.Sizeof(rmProcessInfo{}) - 668)
)

func rmError(r uintptr) error {
	if r == 0 {
		return nil
	}
	return windows.Errno(r)
}

// windowsFileHolders lists the processes that have path open, from the Restart Manager, which reads the system's handle table:
// the one documented way to ask Windows who uses a file. A process id is returned only when the creation time the Restart
// Manager names is the one the process has now, so an id that was reused is never taken for the holder; a process that is
// gone by then holds nothing. A holder whose creation time cannot be read is an error: the caller fails closed.
func windowsFileHolders(path string) ([]int, error) {
	if err := rstrtmgr.Load(); err != nil {
		return nil, fmt.Errorf("the Restart Manager is not available: %w", err)
	}
	var session uint32
	key := make([]uint16, 33) // CCH_RM_SESSION_KEY + 1
	r, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0])))
	if err := rmError(r); err != nil {
		return nil, fmt.Errorf("the Restart Manager could not start: %w", err)
	}
	defer procRmEndSession.Call(uintptr(session))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	files := []*uint16{name}
	r, _, _ = procRmRegister.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&files[0])), 0, 0, 0, 0)
	if err := rmError(r); err != nil {
		return nil, fmt.Errorf("the Restart Manager could not register %s: %w", filepath.Base(path), err)
	}
	// The list can grow between the size and the read, so it is asked for again with the size it now needs, a bounded number of times.
	var infos []rmProcessInfo
	for range 4 {
		var needed, count, reasons uint32
		count = uint32(len(infos))
		var first *rmProcessInfo
		if len(infos) > 0 {
			first = &infos[0]
		}
		r, _, _ = procRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(first)), uintptr(unsafe.Pointer(&reasons)))
		switch err := rmError(r); {
		case err == nil:
			return confirmHolders(infos[:count])
		case errors.Is(err, windows.ERROR_MORE_DATA):
			infos = make([]rmProcessInfo, needed+4)
		default:
			return nil, fmt.Errorf("the Restart Manager could not list the holders of %s: %w", filepath.Base(path), err)
		}
	}
	return nil, fmt.Errorf("the holders of %s kept changing while they were listed", filepath.Base(path))
}

func confirmHolders(infos []rmProcessInfo) ([]int, error) {
	var pids []int
	for _, info := range infos {
		pid := int(info.ProcessID)
		if pid <= 0 {
			continue // a service or the shell, listed by name only
		}
		birth, err := winproc.Birth(pid)
		if errors.Is(err, winproc.ErrExited) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("holder %d cannot be read: %w", pid, err)
		}
		if nanos, err := winproc.BirthNanos(birth); err != nil || nanos != uint64(info.StartTime.Nanoseconds()) {
			return nil, fmt.Errorf("process %d changed while its hold on the lock was read", pid)
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// setupLock is what one of the queue's lifetime locks says: nothing wrong, a holder that is still exiting, or a holder setup
// refuses.
type setupLock struct {
	name    string
	exiting bool
	refusal error
}

// setupLockFiles are the queue's lifetime locks under the state directory, with the program that holds each: the daemon and
// the scheduler are `agent-heavy`, the phone service `agent-remote`.
var setupLockFiles = []struct{ name, helper string }{
	{"queue-daemon.lock", "agent-heavy"},
	{"resource-controller.lock", "agent-heavy"},
	{filepath.Join("remote", "supervisor.lock"), "agent-remote"},
}

// lockHolders is the Restart Manager's list; a test replaces it.
var lockHolders = windowsFileHolders

// setupLockBusy says whether anything holds the lock file: a probe lock that is let go at once. A file that is not there is free.
func setupLockBusy(path string) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		return false, err
	}
	defer file.Close()
	unlock, busy, err := tryLock(file)
	if busy {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	unlock()
	return false, nil
}

// windowsSetupLocks classifies the holder of each lifetime lock against the installation in directory, with
// installWindowsHolderState: owned holders and free locks say nothing, an exiting holder is a wait, and every other holder,
// and anything that cannot be read, is a refusal. A lock that is held while no holder can be named is a refusal too.
func windowsSetupLocks(directory, state string) []setupLock {
	var locks []setupLock
	for _, lock := range setupLockFiles {
		path := filepath.Join(state, lock.name)
		result := setupLock{name: lock.name}
		busy, err := setupLockBusy(path)
		if err != nil {
			result.refusal = fmt.Errorf("Cannot check who holds %s; setup refused: %w", lock.name, err)
			locks = append(locks, result)
			continue
		}
		if !busy {
			continue
		}
		holders, err := lockHolders(path)
		if err == nil && len(holders) == 0 {
			err = errors.New("no process could be named as the holder")
		}
		if err != nil {
			result.refusal = fmt.Errorf("Cannot check who holds %s; setup refused: %w", lock.name, err)
			locks = append(locks, result)
			continue
		}
		for _, pid := range holders {
			switch err := installWindowsHolderState(directory, lock.helper, pid); {
			case err == nil:
			case errors.Is(err, errHolderExiting):
				result.exiting = true
			default:
				result.refusal = fmt.Errorf("An unowned queue process holds %s; setup refused: %w", lock.name, err)
			}
		}
		if result.exiting || result.refusal != nil {
			locks = append(locks, result)
		}
	}
	return locks
}
