//go:build windows

package backend

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// The Windows chain of ADR 0014, decision 8: the app, `agent-heavy supervise` and the helper, each read from the
// image path the process runs and its creation time, never from a name. The installer's `.old-<UTC stamp><digits>.exe` rename
// (ADR 0015) never makes a holder owned: installWindowsHolderState tells such a holder, an old daemon that is still
// exiting, from an unowned one, so setup can wait for its lock to clear.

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

// oldImagePattern is the name the installer gives a helper's image before it writes the new one (ADR 0015).
var oldImagePattern = map[string]*regexp.Regexp{
	"agent-heavy":  regexp.MustCompile(`(?i)^agent-heavy\.old-[a-z0-9]+\.exe$`),
	"agent-remote": regexp.MustCompile(`(?i)^agent-remote\.old-[a-z0-9]+\.exe$`),
}

// runsRenamedImage says whether pid runs a renamed image of helper in the recorded installation directory.
func runsRenamedImage(directory, helper string, pid int) bool {
	pattern, known := oldImagePattern[helper]
	if !known {
		return false
	}
	executable, err := readProcessExecutable(pid)
	return err == nil && samePath(filepath.Dir(executable), directory) && pattern.MatchString(filepath.Base(executable))
}

// processIsGone says whether the process that noted start for pid no longer exists as that process: its id is free, or
// the id now names a process that started later (a reused id).
func processIsGone(pid int, childStart string) bool {
	start, err := readProcessStart(pid)
	return err != nil || !parentIsOlder(start, childStart)
}

// errHolderExiting says a lock holder is a daemon still exiting from an image the installer renamed. It is never owned.
var errHolderExiting = errors.New("the holder is a daemon still exiting from a renamed image")

// installWindowsHolderState classifies one lock holder against the installation in directory: nil when the real chain of
// the installation runs it (owned), an error wrapping errHolderExiting when it runs a renamed image of the recorded
// program in the recorded directory and nothing of the old app's chain above it is left, and any other error when it is
// refused. Its app quit before the installer renamed the image, so an exiting holder's parent is gone, or is the old
// `supervise` whose own parent is gone. Setup waits for an exiting holder's lock to clear and then refuses (ADR 0014).
// A renamed image whose old app still runs is refused.
//
// `setup next` calls it for each holder of the queue's lifetime locks (windowsSetupLocks), where the macOS and Linux paths
// call installAppOwnsHolder. The tests pin the contract with real processes.
func installWindowsHolderState(directory, helper string, pid int) error {
	refusal := installAppOwnsHolder(directory, helper, pid)
	if refusal == nil {
		return nil
	}
	if !runsRenamedImage(directory, helper, pid) {
		return refusal
	}
	return holderOrphaned(directory, pid, refusal, runsRenamedImage)
}

// runsRecordedImage says whether pid runs the recorded program itself in the recorded directory, under its own name.
func runsRecordedImage(directory, helper string, pid int) bool {
	executable, err := readProcessExecutable(pid)
	return err == nil && samePath(executable, filepath.Join(directory, helper+".exe"))
}

// holderOrphaned says whether nothing of the app's chain is left above a holder that runs an image of the installation (the renamed one, or, where the
// caller allows it, its own): its parent is gone, or is the `supervise` of an app that is gone, which outlives it only for the moment the lifeline takes to
// close. It returns an error wrapping errHolderExiting then, and wraps refusal otherwise. images says which images of the installation the walk may follow.
func holderOrphaned(directory string, pid int, refusal error, images func(directory, helper string, pid int) bool) error {
	start, err := readProcessStart(pid)
	if err != nil {
		return fmt.Errorf("holder %d cannot be read: %w", pid, err)
	}
	parent, err := readProcessParent(pid)
	if err != nil {
		return fmt.Errorf("holder %d has no readable parent: %w", pid, err)
	}
	if processIsGone(parent, start) {
		return fmt.Errorf("holder %d: %w", pid, errHolderExiting)
	}
	// The old supervise outlives its app only for the moment the lifeline takes to close, so it is also an exiting link.
	if images(directory, "agent-heavy", parent) {
		if arguments, err := readProcessArguments(parent); err == nil && len(arguments) == 2 && arguments[1] == "supervise" {
			superviseStart, err := readProcessStart(parent)
			if err != nil {
				return fmt.Errorf("parent %d of holder %d cannot be read: %w", parent, pid, err)
			}
			if app, err := readProcessParent(parent); err == nil && (app <= 1 || processIsGone(app, superviseStart)) {
				return fmt.Errorf("holder %d: %w", pid, errHolderExiting)
			}
		}
	}
	return fmt.Errorf("holder %d runs an image of the installation while its app is still running: %w", pid, refusal)
}
