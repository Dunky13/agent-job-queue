//go:build windows

package remote

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/paths"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

type openKind int

const (
	openRead openKind = iota
	openAppendGateway
	openLock
	openAppendLog
)

// openPrivate opens path without following a reparse point; files it creates get an owner-only DACL.
func openPrivate(path string, kind openKind) (*os.File, error) {
	switch kind {
	case openLock:
		return winsec.Open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, true)
	case openAppendGateway, openAppendLog:
		return winsec.Open(path, windows.FILE_APPEND_DATA, true)
	}
	return winsec.Open(path, windows.GENERIC_READ, false)
}

// linkCount is 0 when unknown, so a check for exactly one link fails closed.
func linkCount(info os.FileInfo) uint64 {
	inspected, ok := info.(*winsec.Info)
	if !ok {
		return 0
	}
	return uint64(inspected.Links)
}

// ownedByCurrentUser is false for anything winsec did not inspect, so it fails closed.
func ownedByCurrentUser(info os.FileInfo) bool {
	inspected, ok := info.(*winsec.Info)
	return ok && inspected.Owned
}

func tryLock(f *os.File) (unlock func(), busy bool, err error) { return winsec.TryLock(f) }

// lstat and fstat return the handle-based info the ownership checks need.
func lstat(path string) (os.FileInfo, error) { return winsec.Lstat(path) }
func fstat(f *os.File) (os.FileInfo, error)  { return winsec.Stat(f) }

// replaceFile renames a finished temporary file over its target, which readers may hold open.
func replaceFile(from, to string) error {
	if err := winsec.Replace(from, to); err != nil {
		return err
	}
	return winsec.SyncDirectory(filepath.Dir(to))
}

// createTemporary creates a uniquely named file with the owner-only DACL in one step.
func createTemporary(directory, pattern string) (*os.File, error) {
	prefix, suffix, _ := strings.Cut(pattern, "*")
	for attempt := 0; attempt < 10; attempt++ {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		f, err := winsec.CreateNew(filepath.Join(directory, prefix+hex.EncodeToString(random[:])+suffix))
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, errors.New("Cannot create a unique private temporary file")
}

// mkdirPrivate creates the directory and gives it an owner-only DACL, since MkdirAll's mode is
// ignored. Like the Unix mode, which applies only at creation, it leaves an existing directory
// as it is; protectDirectory is for the directories that must be repaired.
func mkdirPrivate(path string) error {
	_, statErr := os.Lstat(path)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	if statErr == nil {
		return nil
	}
	return winsec.ProtectDirectory(path)
}

// protectDirectory is chmod 0700: an inheritable owner-only DACL.
func protectDirectory(path string) error { return winsec.ProtectDirectory(path) }

func homeDirectory() (string, error) { return winsec.Home() }

func defaultStateDirectory(string) (string, error) {
	folder, err := winsec.LocalAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "agent-heavy", "state"), nil
}

// defaultDataDirectory is under the Known Folder home.
func defaultDataDirectory(home string) (string, error) {
	return filepath.Join(home, ".local/share/agent-heavy"), nil
}

func defaultConfigDirectory(string) (string, error) {
	folder, err := winsec.LocalAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "agent-heavy", "config"), nil
}

// platformEnvironment is the allowlisted helper environment; see winsec.Environment.
func platformEnvironment() (map[string]string, error) { return winsec.Environment() }

// A Windows process has no process group the kernel can signal as one. The group of a service child is a named Job Object
// that the service creates and owns (winproc.StartGroup): it holds the child and everything the child starts, it is named by
// the child's PID and creation time, and it ends with its owner. Every function below takes the creation time the caller
// recorded with the PID and proves it before acting, so a PID that was recycled is never signalled: it reads as gone.
//
// Windows has no signal a process can catch except CTRL_BREAK, which reaches only a console the sender shares, and a service
// child has none of its own (the queue worker gets a hidden console and a helper for its users' commands; the service's own
// children do not warrant one). So SIGTERM, SIGINT and SIGHUP end the target at once, the way SIGKILL does. A stop that
// can ask first does not send SIGTERM here (see termEndsAtOnce): the supervisor is asked by deactivating its generation,
// which it polls and answers by cleaning up and exiting, and the stop waits for that before it forces anything. The
// supervisor also stops in order when its lifeline closes (see supervisor). A child's own orderly shutdown is lost when
// the supervisor ends it; that costs little, because service state is written by replacing private files.

// termEndsAtOnce is true where SIGTERM cannot be a request the target may answer: it ends the target at once.
const termEndsAtOnce = true

// errUnsupportedSignal refuses a signal with no Windows meaning, so it is never sent as a stronger one.
var errUnsupportedSignal = errors.New("this signal has no Windows equivalent")

// terminating is whether signal ends its target here: SIGKILL, and the signals a Unix service treats as a request to stop.
func terminating(signal syscall.Signal) (bool, error) {
	switch signal {
	case 0:
		return false, nil
	case syscall.SIGTERM, syscall.SIGKILL, syscall.SIGINT, syscall.SIGHUP:
		return true, nil
	}
	return false, fmt.Errorf("%w: %d", errUnsupportedSignal, int(signal))
}

// gone maps a process that is exited, or whose PID another process now holds, to the answer Unix gives for no such process.
func gone(err error) error {
	if errors.Is(err, winproc.ErrExited) || errors.Is(err, winproc.ErrReused) {
		return syscall.ESRCH
	}
	return err
}

// openGroup opens the group the process pid with the recorded creation time leads, holding the leader so its PID stays its
// own. A running process that leads no Job Object of its own is refused: it is not a group this service can signal.
func openGroup(pid int, birth string) (*winproc.Worker, error) {
	id := winproc.Identity{PID: pid, Birth: birth}
	worker, err := winproc.VerifyService(id)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		// A group lives only while its owner holds it, and ends with it (kill on close). A leader that still runs with no
		// group named may be one whose owner has just gone, and whose members the kernel is still ending, so give it the
		// moment that takes, on its handle, before calling it a process that leads no group.
		process, openErr := winproc.OpenIdentified(id, 0)
		if openErr != nil {
			return nil, gone(openErr)
		}
		defer process.Close()
		if process.WaitExit(groupRundown) {
			return nil, syscall.ESRCH
		}
		return nil, fmt.Errorf("%w: process %d leads no Job Object", winproc.ErrNotMember, pid)
	}
	return worker, gone(err)
}

// groupRundown is how long a leader with no named group is given to end, when its owner has gone. A variable for a test.
var groupRundown = 2 * time.Second

// killWait is how long a forced end waits for the process to be gone. TerminateProcess is asynchronous; an end that has
// not finished could be seen by the next look at the service's records as a process still running with its group gone.
const killWait = 5 * time.Second

// processGroupOf is the group id of the process: its own PID when it leads a Job Object this service made, which is the only
// group a service child is ever in. Anything else is an error, which the caller treats as an identity it cannot verify.
func processGroupOf(pid int, birth string) (int, error) {
	worker, err := openGroup(pid, birth)
	if err != nil {
		return 0, err
	}
	worker.Close()
	return pid, nil
}

// signalProcess signals one process, never a different one that reuses the PID. Signal 0 only checks that it is there.
func signalProcess(pid int, birth string, signal syscall.Signal) error {
	terminate, err := terminating(signal)
	if err != nil {
		return err
	}
	// A probe asks only for what it needs to read, so a process it may see but not end still answers it.
	var rights uint32
	if terminate {
		rights = windows.PROCESS_TERMINATE
	}
	process, err := winproc.OpenIdentified(winproc.Identity{PID: pid, Birth: birth}, rights)
	if err != nil {
		return gone(err)
	}
	defer process.Close()
	if !terminate {
		return nil
	}
	if err = process.Terminate(); err != nil {
		if !process.Running() {
			return syscall.ESRCH
		}
		return err
	}
	process.WaitExit(killWait)
	return nil
}

// signalProcessGroup signals the group the process pid leads, as TerminateJobObject does, never one that another process now
// leads. Signal 0 only checks that the group is there.
func signalProcessGroup(pid int, birth string, signal syscall.Signal) error {
	terminate, err := terminating(signal)
	if err != nil {
		return err
	}
	worker, err := openGroup(pid, birth)
	if err != nil {
		return err
	}
	defer worker.Close()
	if !terminate {
		return nil
	}
	return worker.Job.Terminate()
}

// ownProcessGroup gives a short-lived command a console process group of its own, so a Ctrl+Break aimed at this process does
// not reach it. It is not a group that can be signalled: a service child that must be, starts with startOwned.
func ownProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

// startOwned starts cmd as the leader of a group that signalProcessGroup can signal, and keeps the group until release is
// called, which the caller does once it has waited for cmd. Releasing ends whatever the leader left running. A failed start
// leaves nothing started or open, and cmd must not be waited for.
func startOwned(cmd *exec.Cmd) (release func(), err error) {
	worker, err := winproc.StartGroup(cmd)
	if err != nil {
		return nil, err
	}
	return worker.Close, nil
}

// privateUmask makes new files and directories owner-only, which Windows has no umask for;
// the setting stays for the life of the process.
func privateUmask() func() {
	if err := winsec.PrivateDefaults(); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot make new files private to the current user:", err)
		os.Exit(1)
	}
	return func() {}
}

// readPrivateFile reads a private file through the handle-based seams.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	file, err := openPrivate(path, openRead)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := fstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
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
