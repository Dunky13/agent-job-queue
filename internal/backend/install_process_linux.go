package backend

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"golang.org/x/sys/unix"
)

const ioctlReadTermios = unix.TCGETS

// installProcessExecutable returns the path pid was executed from. After a package upgrade replaced the
// file, the link reads " (deleted)" after the old path; the ownership check accepts that for the
// recorded path alone (installHolderChain).
func installProcessExecutable(pid int) (string, error) {
	return os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
}

// installProcessOwned checks that /proc/<pid> belongs to this user, as the macOS record's real user ID does.
func installProcessOwned(pid int) error {
	info, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return err
	}
	if status, ok := info.Sys().(*syscall.Stat_t); !ok || int(status.Uid) != os.Getuid() {
		return errors.New("process does not belong to this user")
	}
	return nil
}

// installProcessParent returns the parent the kernel records for a process this user owns.
func installProcessParent(pid int) (int, error) {
	if err := installProcessOwned(pid); err != nil {
		return 0, err
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, err
	}
	stat, err := census.ParseStat(raw)
	if err != nil {
		return 0, err
	}
	return stat.PPID, nil
}

// installProcessArguments returns the argument vector pid was started with, argv[0] included.
func installProcessArguments(pid int) ([]string, error) {
	if err := installProcessOwned(pid); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("process %d has no readable arguments", pid)
	}
	var arguments []string
	for _, argument := range bytes.Split(bytes.TrimSuffix(raw, []byte{0}), []byte{0}) {
		arguments = append(arguments, string(argument))
	}
	return arguments, nil
}

// installProcessStart is the process's start time in clock ticks since boot, which together with its pid names it.
func installProcessStart(pid int) (string, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	stat, err := census.ParseStat(raw)
	if err != nil {
		return "", err
	}
	return strconv.FormatUint(stat.StartTicks, 10), nil
}

// installProcessUnlinked is true when the file pid runs has no name left: its executable link then reads
// " (deleted)" because of that, not because some file carries the text in its name.
func installProcessUnlinked(pid int) bool {
	info, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return false
	}
	status, ok := info.Sys().(*syscall.Stat_t)
	return ok && status.Nlink == 0
}
