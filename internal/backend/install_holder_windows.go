//go:build windows

package backend

import (
	"errors"
	"fmt"
	"path/filepath"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// The Windows chain of ADR 0014, decision 8: the app, `agent-heavy supervise` and the helper, each read from the
// image path the process runs and its creation time, never from a name. The installer's `.old-<random>.exe` rename
// (ADR 0015) is not accepted here; WP12 adds that case with the installer that makes it.

func init() {
	parentIsOlder = func(parentStart, childStart string) bool {
		parent, err := winproc.BirthNanos(parentStart)
		child, other := winproc.BirthNanos(childStart)
		return err == nil && other == nil && parent <= child
	}
}

var compareStringOrdinal = windows.NewLazySystemDLL("kernel32.dll").NewProc("CompareStringOrdinal")

// samePath compares a process's image with a recorded path the way the file system does: ordinal, case folded by the
// system's own table (strings.EqualFold folds differently from NTFS for some characters).
func samePath(actual, recorded string) bool {
	a, err := windows.UTF16FromString(filepath.Clean(actual))
	if err != nil {
		return false
	}
	b, err := windows.UTF16FromString(filepath.Clean(recorded))
	if err != nil {
		return false
	}
	const equal = 2 // CSTR_EQUAL
	result, _, _ := compareStringOrdinal.Call(uintptr(unsafe.Pointer(&a[0])), uintptr(len(a)-1), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)-1), 1)
	return result == equal
}

// installWindowsChain is the chain for an installation directory: the app and its two helpers sit beside each other
// (ADR 0015).
func installWindowsChain(directory string) installHolderChain {
	return installHolderChain{
		app:    filepath.Join(directory, "AgentQueue.exe"),
		heavy:  filepath.Join(directory, "agent-heavy.exe"),
		remote: filepath.Join(directory, "agent-remote.exe"),
	}
}

// installAppOwnsHolder checks one lock holder against the chain of the installation in directory. helper is the
// file name of the holder's program without its extension: agent-heavy or agent-remote.
func installAppOwnsHolder(directory, helper string, pid int) error {
	return installWindowsChain(directory).owns(helper, pid)
}

const processCommandLineInformation = 60 // ProcessCommandLineInformation, Windows 8.1 and later

func openForQuery(pid int) (windows.Handle, error) {
	return windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
}

// installProcessExecutable returns the image path pid runs, from its handle.
func installProcessExecutable(pid int) (string, error) {
	handle, err := openForQuery(pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buffer[:size]), nil
}

// installProcessParent returns the parent the system recorded for pid. The walk compares the parent's start time with
// its child's (parentIsOlder), from the values it noted, because the recorded id may have been reused.
func installProcessParent(pid int) (int, error) {
	handle, err := openForQuery(pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var info windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(handle, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return 0, err
	}
	return int(info.InheritedFromUniqueProcessId), nil
}

// installProcessArguments returns the argument vector pid was started with, argv[0] included, from the command
// line the system keeps for it.
func installProcessArguments(pid int) ([]string, error) {
	handle, err := openForQuery(pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(handle)
	buffer := make([]byte, 4096)
	for {
		var needed uint32
		err := windows.NtQueryInformationProcess(handle, processCommandLineInformation, unsafe.Pointer(&buffer[0]), uint32(len(buffer)), &needed)
		if err == nil {
			break
		}
		// STATUS_INFO_LENGTH_MISMATCH, STATUS_BUFFER_OVERFLOW and STATUS_BUFFER_TOO_SMALL ask for a bigger buffer.
		if (errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) || errors.Is(err, windows.STATUS_BUFFER_OVERFLOW) || errors.Is(err, windows.STATUS_BUFFER_TOO_SMALL)) && int(needed) > len(buffer) {
			buffer = make([]byte, needed)
			continue
		}
		return nil, err
	}
	text := (*windows.NTUnicodeString)(unsafe.Pointer(&buffer[0]))
	if text.Length == 0 || text.Buffer == nil {
		return nil, fmt.Errorf("process %d has no readable arguments", pid)
	}
	return windows.DecomposeCommandLine(text.String())
}

// installProcessStart is the process's creation time, which together with its pid names it.
func installProcessStart(pid int) (string, error) { return winproc.Birth(pid) }

// installProcessUnlinked is false: a Windows process has no unlinked-image form, and the Linux rule that uses it is
// not enabled here.
func installProcessUnlinked(int) bool { return false }
