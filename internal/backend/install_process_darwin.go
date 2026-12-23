package backend

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const ioctlReadTermios = unix.TIOCGETA

// procArguments reads kern.procargs2 for pid. A variable so a test can make the kernel fail it.
//
// XNU answers it in sysctl_procargsx (bsd/kern/kern_sysctl.c, checked in xnu-11215.81.4 and main). The size probe, with a
// null buffer, returns the length before any memory is touched unless the call has to omit environment variables (a target
// that is code-signing restricted, read by another process); a read of one's own or an unrestricted process is the call
// that copies. The copy takes the target's argument area out of its address space, and EIO comes from either step of it:
// vm_map_copyin from the target's map, or vm_map_copy_overwrite into the kernel buffer. sysctl(3) lists no EIO for the call.
// Other projects report it for processes that are exiting or still finishing exec (OpenJDK JDK-8276651); nothing found
// documents a cause for a live process reading itself, and this one run is the only sighting here. The callers do not
// retry: an error refuses, so the ownership checks that use it stay closed, and they say it was a read failure.
var procArguments = func(pid int) ([]byte, error) { return unix.SysctlRaw("kern.procargs2", pid) }

// installProcessExecutable returns the path pid was executed from, independent
// of the argv[0] it presents. It is that path as a string, not the file's identity:
// it stays the same after the bundle is moved, replaced or deleted.
func installProcessExecutable(pid int) (string, error) {
	raw, err := procArguments(pid)
	if err != nil {
		return "", err
	}
	if len(raw) < 5 {
		return "", errors.New("process arguments are truncated")
	}
	path, _, found := bytes.Cut(raw[4:], []byte{0})
	if !found || len(path) == 0 || path[0] != '/' {
		return "", errors.New("process executable path is unavailable")
	}
	return string(path), nil
}

// installProcessParent returns the parent the kernel records for a process this
// user owns.
func installProcessParent(pid int) (int, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0, err
	}
	if int(info.Proc.P_pid) != pid || info.Eproc.Pcred.P_ruid != uint32(os.Getuid()) {
		return 0, errors.New("process does not belong to this user")
	}
	return int(info.Eproc.Ppid), nil
}

// installProcessArguments returns the argument vector pid was started with, argv[0] included. The kernel
// keeps it as a count, the executable path, padding, then the arguments, each ended by a NUL.
func installProcessArguments(pid int) ([]string, error) {
	raw, err := procArguments(pid)
	if err != nil {
		return nil, err
	}
	if len(raw) < 5 {
		return nil, errors.New("process arguments are truncated")
	}
	count := int(binary.NativeEndian.Uint32(raw[:4]))
	_, rest, found := bytes.Cut(raw[4:], []byte{0})
	if !found {
		return nil, errors.New("process arguments are truncated")
	}
	rest = bytes.TrimLeft(rest, "\x00")
	var arguments []string
	for len(arguments) < count {
		argument, after, found := bytes.Cut(rest, []byte{0})
		if !found {
			return nil, errors.New("process arguments are truncated")
		}
		arguments = append(arguments, string(argument))
		rest = after
	}
	if count == 0 {
		return nil, errors.New("process has no arguments")
	}
	return arguments, nil
}

// installProcessStart is the process's start time, which together with its pid names it.
func installProcessStart(pid int) (string, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if int(info.Proc.P_pid) != pid {
		return "", errors.New("process is gone")
	}
	return fmt.Sprintf("%d.%d", info.Proc.P_starttime.Sec, info.Proc.P_starttime.Usec), nil
}

// installProcessUnlinked is false here: the " (deleted)" form belongs to Linux's executable links.
func installProcessUnlinked(int) bool { return false }
