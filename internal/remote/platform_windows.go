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

	"github.com/Dunky13/agent-job-queue/internal/paths"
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

var errWindows = errors.New("process control is not supported on windows yet")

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

// shortcut: fail-closed stub, replace with Job Object membership in the Windows port
func processGroupOf(pid int) (int, error) { return 0, errWindows }

// shortcut: fail-closed stub, replace with TerminateProcess in the Windows port
func signalProcess(pid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with TerminateJobObject in the Windows port
func signalProcessGroup(pid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with a Job Object in the Windows port
func ownProcessGroup(cmd *exec.Cmd) { cmd.Err = errWindows }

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
