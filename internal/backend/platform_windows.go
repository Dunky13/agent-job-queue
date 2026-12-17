//go:build windows

package backend

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type openKind int

const (
	openReadNoFollow openKind = iota
	openReadNonblock
	openLockFile
	openAppendNonblock
	openAppendNoFollow
)

var errWindows = errors.New("private files, locks and process control are not supported on windows yet")

// shortcut: fail-closed stub, replace with a DACL-checked CreateFile open in the Windows port
func openPrivate(path string, kind openKind) (*os.File, error) { return nil, errWindows }

// shortcut: fail-closed stub, replace with a DACL-checked CreateFile (CREATE_NEW) in the Windows port
func createExclusive(path string, closeOnExec bool) error { return errWindows }

// shortcut: fail-closed stub, replace with an owner SID comparison in the Windows port
func ownedByCurrentUser(info os.FileInfo) bool { return false }

// shortcut: fail-closed stub, replace with GetFileInformationByHandle in the Windows port
func linkCountKnown(info os.FileInfo) (uint64, bool) { return 0, false }

// shortcut: fail-closed stub, replace with GetFileInformationByHandle in the Windows port
func linkCount(info os.FileInfo) uint64 { return 0 }

// shortcut: fail-closed stub, replace with the volume serial and file index in the Windows port
func fileIdentity(info os.FileInfo) (uint64, uint64) { return 0, 0 }

// shortcut: fail-closed stub, replace with LockFileEx in the Windows port
func tryLock(f *os.File) (unlock func(), busy bool, err error) { return nil, false, errWindows }

// shortcut: windows has no stop and continue signals, replace with job suspension in the Windows port
const (
	sigStop = syscall.Signal(0x13)
	sigCont = syscall.Signal(0x12)
)

// shortcut: fail-closed stub, replace with Job Object membership in the Windows port
func processGroup() int { return -1 }

// shortcut: fail-closed stub, replace with TerminateProcess in the Windows port
func signalProcess(pid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with TerminateJobObject in the Windows port
func signalProcessGroup(pgid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with a Job Object in the Windows port
func ownProcessGroup(cmd *exec.Cmd) { cmd.Err = errWindows }

// shortcut: fail-closed stub, replace with a Job Object in the Windows port
func ownSession(cmd *exec.Cmd) { cmd.Err = errWindows }

// shortcut: no umask on windows, replace with an explicit DACL in the Windows port
func setPrivateUmask() {}

// shortcut: fail-closed stub, replace with GetProcessTimes and PeakWorkingSetSize in the Windows port
func resourceFigures(usage *syscall.Rusage) (float64, int64, error) {
	return 0, 0, errWindows
}
