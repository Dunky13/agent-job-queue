//go:build linux

package census

import (
	"bytes"
	"errors"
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
	if errors.Join(err[:]...) != nil || len(stat.State) != 1 || stat.PPID < 0 || stat.PGID < 0 {
		return Stat{}, ErrInvalid
	}
	return stat, nil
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

// processOf reads one process through a directory descriptor of its /proc
// entry, so stat and the owner always describe the same process even if the PID
// is reused while the listing runs.
func processOf(root string, pid int) (Process, error) {
	directory, err := os.Open(filepath.Join(root, strconv.Itoa(pid)))
	if err != nil {
		return Process{}, err
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil {
		return Process{}, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Process{}, ErrInvalid
	}
	data, err := readIn(directory, "stat")
	if err != nil {
		return Process{}, err
	}
	stat, err := ParseStat(data)
	if err != nil {
		return Process{}, err
	}
	birth := strconv.FormatUint(stat.StartTicks, 10)
	return Process{PID: pid, PGID: stat.PGID, UID: int(owner.Uid), State: stat.State, Birth: birth, RawBirth: birth}, nil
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
		if vanished(err) || hiddenFromUs(root, pid, err) {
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

// hiddenFromUs is a permission refusal for another user's process, which a
// hidepid=1 mount causes for every such process. The daemon identifies its own
// user's processes, so those are left out; an unreadable process of ours is
// still an error.
func hiddenFromUs(root string, pid int, err error) bool {
	if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
		return false
	}
	info, statErr := os.Stat(filepath.Join(root, strconv.Itoa(pid)))
	if statErr != nil {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(owner.Uid) != os.Getuid()
}

// Lookup reads one process. present is false once it has exited or is a zombie.
func Lookup(root string, pid int) (process Process, present bool, err error) {
	process, err = processOf(root, pid)
	if vanished(err) {
		return Process{}, false, nil
	}
	if err != nil {
		return Process{}, false, err
	}
	return process, !IsZombie(process.State), nil
}
