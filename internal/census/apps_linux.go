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

// clockTicks is USER_HZ, the unit of /proc's CPU and start times. The kernel
// fixes it at 100 for user space on every Linux architecture.
const clockTicks = 100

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

func appOf(directory string, pid int, uptime float64, pageSize int64) (AppProcess, error) {
	data, err := os.ReadFile(filepath.Join(directory, "stat"))
	if err != nil {
		return AppProcess{}, err
	}
	stat, err := ParseStat(data)
	if err != nil {
		return AppProcess{}, err
	}
	process := AppProcess{PID: pid, PPID: stat.PPID, PGID: stat.PGID}
	info, err := os.Stat(directory)
	if err != nil {
		return AppProcess{}, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return AppProcess{}, ErrInvalid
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
	if running := uptime - float64(stat.StartTicks)/clockTicks; running > 0 {
		process.CPUPercent = float64(stat.UserTicks+stat.SystemTicks) / clockTicks / running * 100
	}
	process.Command, process.Name = linuxNames(directory)
	return process, nil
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
