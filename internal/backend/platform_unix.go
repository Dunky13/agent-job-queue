//go:build unix

package backend

// In this package "unix" means darwin and linux: the terminal and process-identity
// helpers exist only there, so other Unix systems are unsupported.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/paths"
)

type openKind int

const (
	openReadNoFollow openKind = iota
	openReadNonblock
	openLockFile
	openAppendNonblock
	openAppendNoFollow
)

// hookLogKind is how a plugin hook log is opened.
const hookLogKind = openAppendNonblock

// openPrivate opens path without following a final symlink.
func openPrivate(path string, kind openKind) (*os.File, error) {
	if kind == openAppendNoFollow {
		return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	}
	var flags int
	var perm uint32
	switch kind {
	case openReadNoFollow:
		flags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	case openReadNonblock:
		flags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	case openLockFile:
		flags, perm = syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600
	case openAppendNonblock:
		flags, perm = syscall.O_CREAT|syscall.O_APPEND|syscall.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600
	}
	fd, err := syscall.Open(path, flags, perm)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// createExclusive creates path as a new private file and closes it again.
func createExclusive(path string, closeOnExec bool) error {
	flags := syscall.O_CREAT | syscall.O_EXCL | syscall.O_WRONLY | syscall.O_NOFOLLOW
	if closeOnExec {
		flags |= syscall.O_CLOEXEC
	}
	fd, err := syscall.Open(path, flags, 0600)
	if err != nil {
		return err
	}
	syscall.Close(fd)
	return nil
}

func sameFile(a, b os.FileInfo) bool { return os.SameFile(a, b) }

// lstat and fstat are the plain os calls: the Unix mode and Sys carry everything the checks need.
func lstat(path string) (os.FileInfo, error) { return os.Lstat(path) }
func fstat(f *os.File) (os.FileInfo, error)  { return f.Stat() }

// createTemporary creates a new private file, failing if the path exists.
func createTemporary(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// replaceFile renames a finished temporary file over its target.
func replaceFile(from, to string) error { return os.Rename(from, to) }

// syncDirectory makes a rename in the directory durable.
func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// sqlitePath is the path part of the database URI.
func sqlitePath(path string) (string, error) { return path, nil }

// connectionRefused reports that nothing listens on the socket.
func connectionRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

// connectionLost reports that the peer closed or reset the connection.
func connectionLost(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// protectDirectory makes an existing directory private to its owner.
func protectDirectory(path string) error { return os.Chmod(path, 0o700) }

// homeDirectory is the passwd home on Linux and $HOME on macOS.
func homeDirectory() (string, error) { return paths.Home() }

// The state and configuration directories come from the Linux paths record, or
// the fixed layout on macOS.
func defaultStateDirectory(home string) (string, error) {
	location, err := paths.LoadFor(home)
	return location.State, err
}

func defaultDataDirectory(home string) (string, error) {
	location, err := paths.LoadFor(home)
	return location.Data, err
}

func defaultConfigDirectory(home string) (string, error) {
	location, err := paths.LoadFor(home)
	return location.Config, err
}

// readPrivateFile reads a private file through the shared reader.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	return paths.ReadPrivateFile(path, limit)
}

// platformEnvironment adds nothing on Unix; the allowlist names the variables to copy.
func platformEnvironment() (map[string]string, error) { return nil, nil }

// ownedByCurrentUser is false when the platform cannot report an owner.
func ownedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

func linkCountKnown(info os.FileInfo) (uint64, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(stat.Nlink), true
}

// linkCount is 0 when unknown, so a check for exactly one link fails closed.
func linkCount(info os.FileInfo) uint64 {
	n, _ := linkCountKnown(info)
	return n
}

// fileIdentity returns the device and inode, or zeros when unknown.
func fileIdentity(info os.FileInfo) (uint64, uint64) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return uint64(stat.Dev), stat.Ino
}

// tryLock takes a non-blocking exclusive lock. busy reports another holder.
func tryLock(f *os.File) (unlock func(), busy bool, err error) {
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, false, err
	}
	var fd int
	if err = raw.Control(func(descriptor uintptr) { fd = int(descriptor) }); err != nil {
		return nil, false, err
	}
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return nil, err == syscall.EWOULDBLOCK || err == syscall.EAGAIN, err
	}
	return func() { _ = syscall.Flock(fd, syscall.LOCK_UN) }, false, nil
}

const (
	sigStop = syscall.SIGSTOP
	sigCont = syscall.SIGCONT
)

func processGroup() int { return syscall.Getpgrp() }

// groupNote is what a platform adds to an unverified-group refusal to show why the group still exists.
func groupNote(int) string { return "" }

// inProcessGroup reports whether this process runs in the worker group pgid.
func inProcessGroup(pgid int, _ Object) bool { return pgid == processGroup() }

func signalProcess(pid int, signal syscall.Signal) error { return syscall.Kill(pid, signal) }

func signalProcessGroup(pgid int, signal syscall.Signal) error { return syscall.Kill(-pgid, signal) }

func ownProcessGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func ownSession(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func setPrivateUmask() { syscall.Umask(0o077) }

// resourceFigures returns CPU seconds and peak resident memory in bytes.
func resourceFigures(usage *syscall.Rusage) (float64, int64, error) {
	cpu := float64(usage.Utime.Sec) + float64(usage.Utime.Usec)/1e6 + float64(usage.Stime.Sec) + float64(usage.Stime.Usec)/1e6
	return cpu, maxrssBytes(int64(usage.Maxrss), runtime.GOOS), nil
}

// groupProcesses returns a process group's members from a census.
func groupProcesses(table census.Table, pgid int) []census.Process { return table.Group(pgid) }

// ownWorkerGroup starts a queue worker in a process group of its own.
func ownWorkerGroup(cmd *exec.Cmd) { ownProcessGroup(cmd) }

// trackWorkerGroup has nothing to hold on Unix: a process group is the kernel's.
func trackWorkerGroup(*exec.Cmd) {}

// joinWorkerGroup is the worker's own group on Windows, where a Job Object is not inherited from a
// process group. A Unix worker already leads its group from birth.
func joinWorkerGroup() error { return nil }

// ctrlBreakMain is the Windows console helper; it has no Unix form.
func ctrlBreakMain([]string) int {
	fmt.Fprintln(os.Stderr, "agent-heavy: ctrl-break is only available on Windows")
	return exitUsage
}

// ignoreInterruptsAfterCommand makes SIGINT ignored for this process and, because
// an ignored disposition survives exec, for the ps and sysctl listings it starts
// next. Setpgid moves such a child out of the worker's group only after fork, so a
// cancel's group SIGINT in that gap would otherwise kill it. The job's command has
// already ended, so it cannot inherit this.
func ignoreInterruptsAfterCommand() { signal.Ignore(syscall.SIGINT) }

// ignoreInterruptsBeforeNotify runs before the worker's signal.Notify. Notify records
// the disposition it replaces, and the runtime forwards a SIGINT that arrives while
// ignoreInterruptsAfterCommand switches back to ignoring to that recorded one. Recorded
// as the default, it ends the worker; recorded as ignored, the signal is dropped as
// intended. Notify still hands the command's children the default disposition.
func ignoreInterruptsBeforeNotify() { signal.Ignore(syscall.SIGINT) }

// platformExitCode is the exit status as the command gave it.
func platformExitCode(code int) int { return code }

// workerExitCode is the status a worker that ended early recorded: its own exit status.
func workerExitCode(_ bool, exit int) int { return exit }

// workerExited and sweepWorkerGroups have nothing to do on Unix, where a process group is the kernel's.
func workerExited(int)   {}
func sweepWorkerGroups() {}

// noteGroupLeader has nothing to record on Unix, where the kernel keeps a group's members.
func noteGroupLeader(int, any) {}

// invalidPathError is false on Unix, where an argument that is no path fails as missing, not a directory or too long.
func invalidPathError(error) bool { return false }

// statIdentity is the device and inode number of the file at path, whose os.Stat result is info.
func statIdentity(_ string, info os.FileInfo) (uint64, uint64) { return fileIdentity(info) }

// replaceSocket puts the bound socket in place of a stale one in a single step, so there is no missing-path gap.
func replaceSocket(staging, path string) error { return os.Rename(staging, path) }

// tagQueueGroups is a no-op here: ps and /proc already say each process's process group, which is the worker's.
func tagQueueGroups([]census.AppProcess, map[int]bool) {}

// strictPauseState is false here: SIGSTOP and SIGCONT are idempotent, so a repeated pause or resume has always been allowed.
const strictPauseState = false
