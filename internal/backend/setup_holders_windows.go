//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/winsec"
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

// setupLock is what one of the queue's lifetime locks says once it has been looked at until the answer stopped changing: a holder that is
// still exiting, or a named holder that is not the app's own. A lock that is free, held by the app's own chain, or whose holder cannot be shown to be
// wrong is not listed: a refusal needs proof that something is wrong, and it clears by itself once the holder is gone.
type setupLock struct {
	name    string
	exiting bool
	// who names the exiting holder (its program and process id), so a wait that does not end can be said and acted on.
	who     string
	refusal error
}

// setupLockFiles are the queue's lifetime locks under the state directory, with the program that holds each: the daemon and the scheduler are
// `agent-heavy`, the phone service `agent-remote`. adopts marks the lock whose holder `supervise` adopts when it answers (the daemon). probe says whether the
// lock may be tried with a lock of our own: the phone service takes its lock without waiting and exits when it is taken, so that one is only read.
type setupLockFile struct {
	name, helper, command string
	adopts, probe         bool
}

// command is what `supervise` starts the holder with (supervise.go): a holder runs `daemon`, `scheduler` or `serve`, and a process that has the file open for another
// command (`status`, `update-gate`, a question of ours) is not one.
var setupLockFiles = []setupLockFile{
	{"queue-daemon.lock", "agent-heavy", "daemon", true, true},
	{"resource-controller.lock", "agent-heavy", "scheduler", false, true},
	{filepath.Join("remote", "supervisor.lock"), "agent-remote", "serve", false, false},
}

// The reads a test replaces: who has the file open, whether it is held, and whether a daemon answers.
var (
	lockHolders  = windowsFileHolders
	lockBusy     = setupLockBusy
	daemonServes = func() bool {
		g, err := NewGate()
		if err != nil {
			return false
		}
		g.ControlDeadline = time.Now().Add(2 * time.Second)
		_, err = g.QueueControl("build", nil) // what supervise asks before it adopts
		return err == nil
	}
)

// setupLockRounds bounds how many times a lock is looked at again while what it shows keeps changing; each round is a real read of the system, and none waits.
const setupLockRounds = 4

// setupLockBusy says whether anything holds the lock file: a probe lock that is let go at once. A file that is not there is free; it is never created.
func setupLockBusy(path string) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	file, err := winsec.Open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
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

// queueImage matches the programs that hold the queue's locks, wherever they run from and whether or not the installer has renamed them.
var queueImage = regexp.MustCompile(`(?i)^agent-(heavy|remote)(\.old-[a-z0-9]+)?\.exe$`)

// setupHolderState classifies one holder against the installation in directory: owned, still exiting, or not ours (the refusal says why). A holder that runs the
// recorded program or a renamed image, with nothing of its app left above it, is exiting even when it never was renamed: the app died and its helpers are being
// ended, which is the moment the installer's rename leaves behind too. It is never owned for that.
func setupHolderState(directory, helper string, pid int) (owned, exiting bool, refusal error) {
	err := installWindowsHolderState(directory, helper, pid)
	switch {
	case err == nil:
		return true, false, nil
	case errors.Is(err, errHolderExiting):
		return false, true, nil
	}
	if runsRecordedImage(directory, helper, pid) || runsRenamedImage(directory, helper, pid) {
		either := func(directory, helper string, pid int) bool {
			return runsRecordedImage(directory, helper, pid) || runsRenamedImage(directory, helper, pid)
		}
		if errors.Is(holderOrphaned(directory, pid, err, either), errHolderExiting) {
			return false, true, nil
		}
	}
	return false, false, err
}

type setupSighting struct {
	owned, exiting bool
	who            string   // the first exiting holder
	unowned        []string // "pid start": a process that is gone and one that took its id are different holders
	refusals       []error
}

// sight reads what the holders of one lock are right now. A process that is no queue program (a scanner, a backup, the search indexer, our own question) merely has the
// file open and is not a holder; one that is gone by the time it is read is not one either.
func sight(directory string, lock setupLockFile, holders []int) setupSighting {
	helper := lock.helper
	var seen setupSighting
	for _, pid := range holders {
		if pid == os.Getpid() {
			continue
		}
		executable, err := readProcessExecutable(pid)
		if err != nil || !queueImage.MatchString(filepath.Base(executable)) {
			continue
		}
		// A holder is the program started with the command that takes this lock; a process that cannot be read that far is not shown to be one.
		if arguments, err := readProcessArguments(pid); err != nil || len(arguments) < 2 || arguments[1] != lock.command {
			continue
		}
		start, err := readProcessStart(pid)
		if err != nil {
			continue // gone since it was listed
		}
		owned, exiting, refusal := setupHolderState(directory, helper, pid)
		switch {
		case owned:
			seen.owned = true
		case exiting:
			if !seen.exiting {
				seen.who = fmt.Sprintf("%s (process %d)", filepath.Base(executable), pid)
			}
			seen.exiting = true
		default:
			if _, again := readProcessStart(pid); again != nil {
				continue // it ended while it was being walked
			}
			seen.unowned = append(seen.unowned, fmt.Sprintf("%d %s", pid, start))
			seen.refusals = append(seen.refusals, refusal)
		}
	}
	return seen
}

// evaluateLock looks at one lock until what it shows stops changing. Free means free: a lock that is no longer held, a daemon that answers (supervise adopts it, so
// setup does not stand in its way), nobody who is a queue program, or a holder that is the app's own all say nothing. A holder that is exiting is a wait. A holder that
// is not ours and is still there on two looks in a row is a refusal.
func evaluateLock(directory, state string, lock setupLockFile) *setupLock {
	path := filepath.Join(state, lock.name)
	if _, err := os.Lstat(path); err != nil {
		return nil
	}
	var previous []string
	for round := 0; round < setupLockRounds; round++ {
		if lock.probe {
			if busy, err := lockBusy(path); err != nil || !busy {
				return nil
			}
		}
		if lock.adopts && daemonServes() {
			return nil
		}
		holders, err := lockHolders(path)
		if err != nil {
			return nil // setup cannot show that anything is wrong
		}
		seen := sight(directory, lock, holders)
		switch {
		case seen.owned:
			return nil
		case seen.exiting:
			return &setupLock{name: lock.name, exiting: true, who: seen.who}
		case len(seen.unowned) == 0:
			return nil
		case slices.Equal(seen.unowned, previous):
			return &setupLock{name: lock.name, refusal: fmt.Errorf("An unowned queue process holds %s; setup refused: %w", lock.name, seen.refusals[0])}
		}
		previous = seen.unowned
	}
	return nil // the holders kept changing: nothing is proven
}

// windowsSetupLocks says what each lifetime lock of the queue under state says, for the installation in directory.
func windowsSetupLocks(directory, state string) []setupLock {
	var locks []setupLock
	for _, lock := range setupLockFiles {
		if result := evaluateLock(directory, state, lock); result != nil {
			locks = append(locks, *result)
		}
	}
	return locks
}
