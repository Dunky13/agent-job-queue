//go:build linux

package census

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// LinuxApps lists every process's memory and CPU use from /proc, the Linux
// counterpart of Apps. It reads no argument beyond the first one and never
// publishes it: Command is the kernel's executable path (/proc/<pid>/exe), which
// carries no 15-character truncation like comm does, falling back to argv[0] and
// then to the bracketed comm of a kernel thread. CPUPercent is the process's CPU
// time over its lifetime, like ps's.
func LinuxApps(root string) ([]AppProcess, error) {
	uptime, err := readUptime(root)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	pageSize := int64(os.Getpagesize())
	processes := []AppProcess{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || strconv.Itoa(pid) != entry.Name() {
			continue
		}
		process, err := appOf(filepath.Join(root, entry.Name()), pid, uptime, pageSize)
		if vanished(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		processes = append(processes, process)
	}
	return processes, nil
}

func readUptime(root string) (float64, error) {
	data, err := os.ReadFile(filepath.Join(root, "uptime"))
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(string(data), " ")
	uptime, err := strconv.ParseFloat(first, 64)
	if err != nil || !(uptime > 0) {
		return 0, ErrInvalid
	}
	return uptime, nil
}

// statDirectory is os.Stat, as a variable so a test can make the entry vanish once.
var statDirectory = os.Stat

// appRead is an app with the start time its record carried.
type appRead struct {
	app   AppProcess
	start uint64
}

// appOf reads one process for the apps listing. An entry that is not there is looked for once more with a fresh lookup
// before it is called gone: a live process can answer "no such entry" once while it execs (see vanishedTwice).
func appOf(directory string, pid int, uptime float64, pageSize int64) (AppProcess, error) {
	read, err := appOnce(directory, pid, uptime, pageSize)
	if vanished(err) {
		read, err = vanishedTwice(err, func() (appRead, error) { return appOnce(directory, pid, uptime, pageSize) }, func(r appRead) uint64 { return r.start })
	}
	return read.app, err
}

func appOnce(directory string, pid int, uptime float64, pageSize int64) (appRead, error) {
	// One look: appOf looks again for the whole entry, the stat and the directory alike.
	stat, err := readStatByPathOnce(filepath.Join(directory, "stat"))
	if err != nil {
		return appRead{}, err
	}
	process := AppProcess{PID: pid, PPID: stat.PPID, PGID: stat.PGID}
	info, err := statDirectory(directory)
	if err != nil {
		return appRead{}, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return appRead{}, ErrInvalid
	}
	process.UID = int(owner.Uid)
	// statm's second field is the resident set in pages.
	if statm, err := os.ReadFile(filepath.Join(directory, "statm")); err == nil {
		if fields := strings.Fields(string(statm)); len(fields) >= 2 {
			if pages, err := strconv.ParseInt(fields[1], 10, 64); err == nil && pages >= 0 {
				process.RSSBytes = pages * pageSize
			}
		}
	}
	if running := uptime - float64(stat.StartTicks)/ClockTicks; running > 0 {
		process.CPUPercent = float64(stat.UserTicks+stat.SystemTicks) / ClockTicks / running * 100
	}
	process.Command, process.Name = linuxNames(directory)
	return appRead{process, stat.StartTicks}, nil
}

// linuxNames reads what names a process without the comm truncation.
func linuxNames(directory string) (command, name string) {
	if exe, err := os.Readlink(filepath.Join(directory, "exe")); err == nil && filepath.IsAbs(strings.TrimSuffix(exe, " (deleted)")) {
		command = strings.TrimSuffix(exe, " (deleted)")
		return command, filepath.Base(command)
	}
	if cmdline, err := os.ReadFile(filepath.Join(directory, "cmdline")); err == nil {
		if first, _, _ := bytes.Cut(cmdline, []byte{0}); len(first) > 0 {
			command = string(first)
			return command, filepath.Base(command)
		}
	}
	if comm, err := os.ReadFile(filepath.Join(directory, "comm")); err == nil {
		name = strings.TrimSpace(string(comm))
		return "[" + name + "]", name
	}
	return "", ""
}
