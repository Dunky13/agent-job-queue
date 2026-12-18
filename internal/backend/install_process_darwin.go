package backend

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const ioctlReadTermios = unix.TIOCGETA

// installProcessExecutable returns the path pid was executed from, independent
// of the argv[0] it presents. It is that path as a string, not the file's identity:
// it stays the same after the bundle is moved, replaced or deleted.
func installProcessExecutable(pid int) (string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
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
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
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
