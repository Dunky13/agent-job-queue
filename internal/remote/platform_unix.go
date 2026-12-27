//go:build unix

package remote

import (
	"github.com/Dunky13/agent-job-queue/internal/paths"
	"os"
	"os/exec"
	"syscall"
)

type openKind int

const (
	openRead openKind = iota
	openAppendGateway
	openLock
	openAppendLog
)

// openPrivate opens path without following a final symlink, never blocking.
func openPrivate(path string, kind openKind) (*os.File, error) {
	var flags int
	var perm uint32
	switch kind {
	case openRead:
		flags = syscall.O_RDONLY
	case openAppendGateway:
		flags, perm = syscall.O_CREAT|syscall.O_WRONLY|syscall.O_APPEND, 0600
	case openLock:
		flags, perm = syscall.O_CREAT|syscall.O_RDWR, 0600
	case openAppendLog:
		flags, perm = syscall.O_CREAT|syscall.O_APPEND|syscall.O_WRONLY, 0600
	}
	fd, err := syscall.Open(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, perm)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// linkCount returns the hard link count, or 0 when the platform cannot report it.
func linkCount(info os.FileInfo) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Nlink)
	}
	return 0
}

func ownedByCurrentUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid())
}

func lstat(path string) (os.FileInfo, error) { return os.Lstat(path) }
func fstat(f *os.File) (os.FileInfo, error)  { return f.Stat() }

// replaceFile renames a finished temporary file over its target.
func replaceFile(from, to string) error { return os.Rename(from, to) }

// createTemporary is os.CreateTemp, which creates the file 0600.
func createTemporary(directory, pattern string) (*os.File, error) {
	f, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

func mkdirPrivate(path string) error { return os.MkdirAll(path, 0o700) }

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

// platformEnvironment adds nothing on Unix.
func platformEnvironment() (map[string]string, error) { return nil, nil }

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

// termEndsAtOnce is false where SIGTERM is a request the target answers by shutting down in order.
const termEndsAtOnce = false

// The birth the callers pass is for Windows, where a handle can hold the process the creation time names; kill(2) takes only
// a PID, so on Unix the callers' own checks of the birth before and after are the identity proof.
func processGroupOf(pid int, _ string) (int, error) { return syscall.Getpgid(pid) }

func signalProcess(pid int, _ string, signal syscall.Signal) error { return syscall.Kill(pid, signal) }

func signalProcessGroup(pid int, _ string, signal syscall.Signal) error {
	return syscall.Kill(-pid, signal)
}

func ownProcessGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// startOwned starts cmd as the leader of a process group of its own. A process group is the kernel's, so there is nothing to
// release.
func startOwned(cmd *exec.Cmd) (release func(), err error) {
	ownProcessGroup(cmd)
	return func() {}, cmd.Start()
}

// privateUmask sets umask 0077 and returns the function that restores it.
func privateUmask() func() {
	previous := syscall.Umask(0077)
	return func() { syscall.Umask(previous) }
}
