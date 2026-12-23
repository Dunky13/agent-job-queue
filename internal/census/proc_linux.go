//go:build linux

package census

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// On Linux the census reads /proc instead of running ps. A process is identified
// by the start time in /proc/<pid>/stat, in clock ticks since boot: exact, so
// two processes that share a PID never share a birth, even within one second.
// The boot identity (LinuxBootIdentity) tells the same tick count on another
// boot apart. Birth and RawBirth both hold the decimal tick count.

// ProcRoot is the proc filesystem.
const ProcRoot = "/proc"

// ClockTicks is USER_HZ, the unit of /proc's CPU and start times. The kernel
// fixes it at 100 for user space on every Linux architecture.
const ClockTicks = 100

// Stat is the part of /proc/<pid>/stat the backend reads.
type Stat struct {
	State                  string
	PPID, PGID             int
	UserTicks, SystemTicks uint64
	StartTicks             uint64
}

// ParseStat parses one stat record. The command name is in parentheses and may
// itself hold spaces and parentheses, so the fields start after the last ')'.
func ParseStat(data []byte) (Stat, error) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 || bytes.IndexByte(data, '(') < 0 {
		return Stat{}, ErrInvalid
	}
	fields := strings.Fields(string(data[end+1:]))
	// state is field 3; starttime is field 22, so index 19 here.
	const starttime = 19
	if len(fields) <= starttime {
		return Stat{}, ErrTruncated
	}
	var stat Stat
	var err [5]error
	stat.State = fields[0]
	stat.PPID, err[0] = strconv.Atoi(fields[1])
	stat.PGID, err[1] = strconv.Atoi(fields[2])
	stat.UserTicks, err[2] = strconv.ParseUint(fields[11], 10, 64)
	stat.SystemTicks, err[3] = strconv.ParseUint(fields[12], 10, 64)
	stat.StartTicks, err[4] = strconv.ParseUint(fields[starttime], 10, 64)
	if errors.Join(err[:]...) != nil || len(stat.State) != 1 {
		return Stat{}, ErrInvalid
	}
	if releasedTask(fields) {
		return Stat{}, errReleased
	}
	if stat.PPID < 0 || stat.PGID < 0 {
		return Stat{}, ErrInvalid
	}
	return stat, nil
}

// errReleased marks a record whose fields were never filled in: see releasedTask. It is still ErrInvalid, so a caller that
// does not ask the kernel again (ParseStat's callers outside this file) rejects it as it always did.
var errReleased = fmt.Errorf("%w: the record has the fields of a task whose signal structure is released", ErrInvalid)

// releasedTask is the record the kernel prints for a task whose signal structure is already released. do_task_stat starts
// with parent 0, process group and session -1, no controlling terminal (tty 0, its foreground group -1) and zero threads,
// and overwrites them only under the task's sighand lock, which cannot be taken once the task is released. The start time
// and counters come from elsewhere and stay valid.
//
// That is what a reaped task looks like, but it is not proof of death: the state letter is read before the lock, so the
// same shape appears with Z and R as well as X, and a multithreaded exec from a thread other than the main one releases
// the old leader's task while the process goes on under the same pid and start time. So the shape never decides anything
// by itself: settledStat asks the kernel again, and only a vanished entry means gone.
func releasedTask(fields []string) bool {
	const threads = 17 // num_threads is field 20; the state is field 3, index 0
	return len(fields) > threads && fields[1] == "0" && fields[2] == "-1" && fields[3] == "-1" && fields[4] == "0" && fields[5] == "-1" && fields[threads] == "0"
}

// settledStat parses a record and, when it has the shape of a released task, reads it once more before believing it: the
// entry gone (the kernel has unhashed the pid) is a task that exited, which reads as os.ErrNotExist; a record that parses
// is the process as it is now; a second released shape rejects the listing, like any record that cannot be trusted. again
// reads the same entry, so the pid cannot have been reused in between.
func settledStat(data []byte, again func() ([]byte, error)) (Stat, error) {
	stat, err := ParseStat(data)
	if !errors.Is(err, errReleased) {
		return stat, err
	}
	next, readErr := again()
	if readErr != nil {
		if vanished(readErr) {
			return Stat{}, fmt.Errorf("the task exited: %w", os.ErrNotExist)
		}
		return Stat{}, readErr
	}
	stat, err = ParseStat(next)
	if errors.Is(err, errReleased) {
		return Stat{}, fmt.Errorf("%w: the record of a released task twice running, %q", ErrInvalid, clip(next))
	}
	return stat, err
}

// readStatFile and readIn read a stat record, as variables so a test can show what the second read of a released task finds.
var readStatFile = os.ReadFile

// ReadStat reads /proc/<pid>/stat under root. A process that exited returns
// os.ErrNotExist.
func ReadStat(root string, pid int) (Stat, error) {
	path := filepath.Join(root, strconv.Itoa(pid), "stat")
	data, err := readStatFile(path)
	if errors.Is(err, syscall.ESRCH) {
		return Stat{}, os.ErrNotExist
	}
	if err != nil {
		return Stat{}, err
	}
	return settledStat(data, func() ([]byte, error) { return readStatFile(path) })
}

// processOf reads one process through a directory descriptor of its /proc entry,
// opened with O_PATH, so the owner and stat always describe the same process
// even if the PID is reused while the listing runs.
func processOf(root string, pid int) (Process, error) {
	fd, err := unix.Open(filepath.Join(root, strconv.Itoa(pid)), unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return Process{}, &os.PathError{Op: "open", Path: strconv.Itoa(pid), Err: err}
	}
	directory := os.NewFile(uintptr(fd), strconv.Itoa(pid))
	defer directory.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return Process{}, err
	}
	data, err := readIn(directory, "stat")
	if err != nil {
		return Process{}, err
	}
	stat, err := settledStat(data, func() ([]byte, error) { return readIn(directory, "stat") })
	if err != nil {
		// The cause stays in the error so a rejected listing can say which record it was.
		return Process{}, fmt.Errorf("%w: pid %d stat %q", err, pid, clip(data))
	}
	birth := strconv.FormatUint(stat.StartTicks, 10)
	return Process{PID: pid, PGID: stat.PGID, UID: int(info.Uid), State: stat.State, Birth: birth, RawBirth: birth}, nil
}

// clip is the start of a record, for an error message.
func clip(data []byte) []byte {
	if len(data) > 200 {
		return data[:200]
	}
	return data
}

// readIn reads name relative to an open directory.
var readIn = func(directory *os.File, name string) ([]byte, error) {
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	return io.ReadAll(file)
}

func vanished(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

// ReadTable lists every process under root. A process that exits while the
// listing runs is left out, which is what it is; any other unreadable or
// malformed entry rejects the whole listing, like a rejected ps listing.
func ReadTable(root string, observer Observer) (Table, error) {
	if root == ProcRoot {
		if err := requireVisibleProc(); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, ErrUnreadable
	}
	table := Table{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || strconv.Itoa(pid) != entry.Name() {
			continue
		}
		process, err := processOf(root, pid)
		if vanished(err) {
			continue
		}
		if err != nil {
			if errors.Is(err, ErrTruncated) || errors.Is(err, ErrInvalid) {
				return nil, err
			}
			return nil, ErrUnreadable
		}
		table[pid] = process
	}
	process, seen := table[observer.PID]
	if !seen || process.PGID != observer.PGID || IsZombie(process.State) {
		return nil, ErrIncomplete
	}
	return table, nil
}

// Lookup reads one process. present is false once it has exited or is a zombie.
func Lookup(root string, pid int) (process Process, present bool, err error) {
	if root == ProcRoot {
		if err := requireVisibleProc(); err != nil {
			return Process{}, false, err
		}
	}
	process, err = processOf(root, pid)
	if vanished(err) {
		return Process{}, false, nil
	}
	if err != nil {
		return Process{}, false, err
	}
	return process, !IsZombie(process.State), nil
}
