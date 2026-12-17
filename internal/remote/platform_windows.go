//go:build windows

package remote

import (
	"errors"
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

var errWindows = errors.New("private files and process control are not supported on windows yet")

// shortcut: fail-closed stub, replace with a DACL-checked CreateFile open in the Windows port
func openPrivate(path string, kind openKind) (*os.File, error) { return nil, errWindows }

// shortcut: fail-closed stub, replace with GetFileInformationByHandle link count in the Windows port
func linkCount(info os.FileInfo) uint64 { return 0 }

// shortcut: fail-closed stub, replace with an owner SID comparison in the Windows port
func ownedByCurrentUser(info os.FileInfo) bool { return false }

// shortcut: fail-closed stub, replace with LockFileEx in the Windows port
func tryLock(f *os.File) (unlock func(), busy bool, err error) { return nil, false, errWindows }

// shortcut: fail-closed stub, replace with Job Object membership in the Windows port
func processGroupOf(pid int) (int, error) { return 0, errWindows }

// shortcut: fail-closed stub, replace with TerminateProcess in the Windows port
func signalProcess(pid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with TerminateJobObject in the Windows port
func signalProcessGroup(pid int, signal syscall.Signal) error { return errWindows }

// shortcut: fail-closed stub, replace with a Job Object in the Windows port
func ownProcessGroup(cmd *exec.Cmd) { cmd.Err = errWindows }

// shortcut: no umask on windows, replace with an explicit DACL in the Windows port
func privateUmask() func() { return func() {} }
