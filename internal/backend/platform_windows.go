//go:build windows

package backend

import (
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/paths"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

// hookLogKind is how a plugin hook log is opened: append-only, since no queued program writes to it.
const hookLogKind = openAppendNoFollow

type openKind int

const (
	openReadNoFollow openKind = iota
	openReadNonblock
	openLockFile
	openAppendNonblock
	openAppendNoFollow
)

// openPrivate opens path without following a reparse point; files it creates get an owner-only DACL.
func openPrivate(path string, kind openKind) (*os.File, error) {
	switch kind {
	case openLockFile:
		return winsec.Open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, true)
	case openAppendNoFollow:
		return winsec.Open(path, windows.FILE_APPEND_DATA, true) // Writes land at the end of the file.
	case openAppendNonblock:
		// The handle goes to the queued program as its stdout. An msys or Cygwin program (Git Bash) exits with status 1
		// on a handle that grants append access alone, so it also grants write access, which ends the kernel's
		// write-at-end rule; the position starts at the end instead.
		// shortcut: this handle writes at its own position, so a note another opener appends mid-run is overwritten by its
		// next write; stop the daemon appending while a worker runs, or feed the log through a pipe (#188).
		file, err := winsec.Open(path, windows.FILE_APPEND_DATA|windows.FILE_WRITE_DATA, true)
		if err != nil {
			return nil, err
		}
		if _, err = file.Seek(0, io.SeekEnd); err != nil {
			_ = file.Close()
			return nil, err
		}
		return file, nil
	}
	return winsec.Open(path, windows.GENERIC_READ, false)
}

// createExclusive creates path as a new private file and closes it again.
func createExclusive(path string, closeOnExec bool) error { return winsec.CreateExclusive(path) }

// ownedByCurrentUser is false for anything winsec did not inspect, so it fails closed.
func ownedByCurrentUser(info os.FileInfo) bool {
	inspected, ok := info.(*winsec.Info)
	return ok && inspected.Owned
}

func linkCountKnown(info os.FileInfo) (uint64, bool) {
	inspected, ok := info.(*winsec.Info)
	if !ok {
		return 0, false
	}
	return uint64(inspected.Links), true
}

// linkCount is 0 when unknown, so a check for exactly one link fails closed.
func linkCount(info os.FileInfo) uint64 {
	n, _ := linkCountKnown(info)
	return n
}

// fileIdentity returns the volume serial number and file index, or zeros when unknown.
func fileIdentity(info os.FileInfo) (uint64, uint64) {
	inspected, ok := info.(*winsec.Info)
	if !ok {
		return 0, 0
	}
	return uint64(inspected.Volume), inspected.Index
}

func tryLock(f *os.File) (unlock func(), busy bool, err error) { return winsec.TryLock(f) }

func sameFile(a, b os.FileInfo) bool {
	first, ok := a.(*winsec.Info)
	second, other := b.(*winsec.Info)
	return ok && other && first.Volume == second.Volume && first.Index == second.Index
}

// lstat and fstat return the handle-based info the ownership checks need.
func lstat(path string) (os.FileInfo, error) { return winsec.Lstat(path) }
func fstat(f *os.File) (os.FileInfo, error)  { return winsec.Stat(f) }

// createTemporary creates a new file with the owner-only DACL in one step, failing if the path exists.
func createTemporary(path string) (*os.File, error) { return winsec.CreateNew(path) }

// replaceFile renames a finished temporary file over its target, which readers may hold open.
func replaceFile(from, to string) error { return winsec.Replace(from, to) }

// syncDirectory flushes the directory through a write handle, so a finished rename is durable.
func syncDirectory(path string) error { return winsec.SyncDirectory(path) }

// sqlitePath is the path part of the database URI; see winsec.SQLitePath.
func sqlitePath(path string) (string, error) { return winsec.SQLitePath(path) }

// connectionRefused reports that nothing listens on the socket. Winsock errors do not
// match the syscall package's invented errno values.
func connectionRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, windows.WSAECONNREFUSED)
}

// connectionLost reports that the peer closed or reset the connection.
func connectionLost(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, windows.WSAECONNABORTED) || errors.Is(err, windows.ERROR_BROKEN_PIPE)
}

// protectDirectory is chmod 0700: an inheritable owner-only DACL.
func protectDirectory(path string) error { return winsec.ProtectDirectory(path) }

// homeDirectory is the Known Folder home. A test binary may name another with AGENT_HEAVY_TEST_HOME, as paths.Home lets
// one use $HOME on Unix; testing.Testing is false in every release binary, so the override is unreachable there.
func homeDirectory() (string, error) {
	if testing.Testing() {
		if home := os.Getenv("AGENT_HEAVY_TEST_HOME"); home != "" {
			return home, nil
		}
	}
	return winsec.Home()
}

func defaultStateDirectory(string) (string, error) {
	folder, err := winsec.LocalAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "agent-heavy", "state"), nil
}

// defaultDataDirectory is under the Known Folder home, as the update check always read it.
func defaultDataDirectory(home string) (string, error) {
	return filepath.Join(home, ".local/share/agent-heavy"), nil
}

// defaultConfigDirectory is under the local application data folder. A test binary may name another with
// AGENT_HEAVY_TEST_CONFIG, so a test never writes the real runners.json; testing.Testing is false in every release binary.
func defaultConfigDirectory(string) (string, error) {
	if testing.Testing() {
		if directory := os.Getenv("AGENT_HEAVY_TEST_CONFIG"); directory != "" {
			return directory, nil
		}
	}
	folder, err := winsec.LocalAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "agent-heavy", "config"), nil
}

// platformEnvironment is the allowlisted helper environment; see winsec.Environment.
func platformEnvironment() (map[string]string, error) { return winsec.Environment() }

// strictPauseState makes the daemon refuse a pause of a job that is not running and a resume of one that is not paused.
const strictPauseState = true

// Windows has no stop and continue signals; these numbers are only the names signalProcessGroup maps onto suspending and resuming the Job Object.
const (
	sigStop = syscall.Signal(0x13)
	sigCont = syscall.Signal(0x12)
)

// ownProcessGroup gives a short-lived command a console process group of its own, so a CTRL_BREAK meant for the caller does
// not reach it, as a process group does on Unix. It is not a group the queue can signal: a Job Object is not inherited from a
// console process group, and the queue's only signalled group is a worker's own named Job Object, which the worker joins
// itself (see ownWorkerGroup and joinWorkerGroup).
func ownProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

// ownSession starts a command that runs outside the queue in a process group of its own, so a CTRL_BREAK meant for
// the caller does not reach it. Windows has no session to leave.
func ownSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// setPrivateUmask makes new files and directories owner-only, which Windows has no umask for.
func setPrivateUmask() {
	if err := winsec.PrivateDefaults(); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot make new files private to the current user:", err)
		os.Exit(1)
	}
}

// resourceFigures is the command's CPU seconds from its exit times. Windows keeps no peak resident size in the exit
// usage, so the peak is 0, which the resource learning reads as unmeasured and fills from its sampled peaks.
// shortcut: no peak memory at exit, replace with a handle-based GetProcessMemoryInfo read before the process is reaped.
func resourceFigures(usage *syscall.Rusage) (float64, int64, error) {
	ticks := func(t syscall.Filetime) float64 {
		return float64(uint64(t.HighDateTime)<<32|uint64(t.LowDateTime)) / 1e7
	}
	return ticks(usage.KernelTime) + ticks(usage.UserTime), 0, nil
}

// readPrivateFile reads a private file through the handle-based seams.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	file, err := openPrivate(path, openReadNoFollow)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := fstat(file)
	if err != nil {
		return nil, err
	}
	if !fileOwned(info, true) {
		return nil, paths.ErrUnsafe
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, paths.ErrTooLarge
	}
	return data, nil
}

// ignoreInterruptsAfterCommand does nothing on Windows, and must not ignore the signal: Go maps CTRL_BREAK to
// SIGINT, and an ignored SIGINT leaves the runtime's handler to refuse the event, which ends the process by default.
// The worker's own signal.Notify for SIGINT, which it never stops, already absorbs a cancel that resends the break.
// Nor does the worker start a ps or sysctl child whose group a break could reach.
func ignoreInterruptsAfterCommand() {}

// consoleBreakExit is the status Windows gives a console process that a CTRL_BREAK ended without a handler.
const consoleBreakExit = 0xC000013A

// platformExitCode fits a Windows exit status into the 0 to 255 the queue records. A job's command ended by
// CTRL_BREAK reads as an interrupt (130), as a signal does on Unix; any other status above 255 (a crash such as
// 0xC0000005) becomes 255 rather than a value the job row cannot hold.
func platformExitCode(code int) int {
	switch {
	case code == consoleBreakExit:
		return 130
	case code < 0 || code > 255:
		return 255
	}
	return code
}

// workerExitCode is the status recorded for a worker that ended before it wrote its outcome. A cancelled job
// whose worker the Job Object terminated (137) or the break ended (0xC000013A) is 130, as on Unix.
func workerExitCode(cancelled bool, exit int) int {
	if cancelled && (exit == winproc.TerminatedCode || exit == consoleBreakExit) {
		return 130
	}
	if exit > 255 {
		return 255
	}
	return exit
}

// invalidPathError reports that Windows refused text as a path name: a command argument such as a script or a flag is
// checked as a possible path, and Windows says "invalid name" where Unix says "no such file".
func invalidPathError(err error) bool {
	for _, code := range []syscall.Errno{windows.ERROR_INVALID_NAME, windows.ERROR_BAD_PATHNAME, windows.ERROR_FILENAME_EXCED_RANGE, windows.ERROR_DIRECTORY, windows.ERROR_BAD_NETPATH} {
		if errors.Is(err, code) {
			return true
		}
	}
	return false
}

// statIdentity is the volume serial number and file index of the file at path. os.Stat does not return them on
// Windows, and zeros would make every repository look like the same one.
func statIdentity(path string, info os.FileInfo) (uint64, uint64) {
	volume, index, err := winsec.FileID(path)
	if err != nil {
		// Unknown identity must not make two files look the same: the path stands in, so nothing merges.
		hash := fnv.New64a()
		_, _ = hash.Write([]byte(path))
		return hash.Sum64(), 0
	}
	return volume, index
}

// ignoreInterruptsBeforeNotify does nothing on Windows, for the reason ignoreInterruptsAfterCommand does not ignore.
func ignoreInterruptsBeforeNotify() {}

// replaceSocket puts the bound socket in place of a stale one. Windows refuses to rename over the socket file a
// crashed daemon left (a reparse point), so the stale one is removed first: the daemon lock proves nobody serves it.
func replaceSocket(staging, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return replaceFile(staging, path) // retried while a scanner holds the new file
}
