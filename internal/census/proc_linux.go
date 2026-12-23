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
	if deadTask(fields) {
		return Stat{}, errDead
	}
	if stat.PPID < 0 || stat.PGID < 0 {
		return Stat{}, ErrInvalid
	}
	return stat, nil
}

// errDead is a task that has exited and is being reaped: no process any more, so a listing leaves it out exactly as
// it leaves out one whose /proc entry vanished. It wraps os.ErrNotExist, which callers already read as "exited".
var errDead = fmt.Errorf("the task is dead and being reaped: %w", os.ErrNotExist)

// deadTask is the record of a task in state X (EXIT_DEAD, being reaped). The kernel has already released the task's signal
// structure, so the fields it fills from there keep their defaults: parent 0, process group and session -1, no controlling
// terminal (tty 0, its foreground group -1), while the start time and counters survive. A zombie (Z) is not this: it keeps
// its parent, group and session, so a Z record with this shape is malformed, not dead. Every one of the six fields has to
// match, so no live process's record and no other malformed record is taken for a dead task.
func deadTask(fields []string) bool {
	return fields[0] == "X" && fields[1] == "0" && fields[2] == "-1" && fields[3] == "-1" && fields[4] == "0" && fields[5] == "-1"
}

// ReadStat reads /proc/<pid>/stat under root. A process that exited returns
// os.ErrNotExist.
func ReadStat(root string, pid int) (Stat, error) {
	data, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if errors.Is(err, syscall.ESRCH) {
		return Stat{}, os.ErrNotExist
	}
	if err != nil {
		return Stat{}, err
	}
	return ParseStat(data)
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
	stat, err := ParseStat(data)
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
func readIn(directory *os.File, name string) ([]byte, error) {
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
