//go:build windows

package winproc

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"golang.org/x/sys/windows"
)

// unknownBirth stands in for a process whose creation time cannot be read (a protected system process).
// It never equals a recorded birth, so such a process is never taken for a worker.
const unknownBirth = "Thu Jan 1 00:00:00.0000000 1970"

// Listing is the process table in the census text form (see internal/census): pid, group, user, state
// and birth. Windows has no process groups, so each process leads its own, and a worker's real group
// is its Job Object. The user is -1 for the current user (os.Getuid on Windows) and -2 for anyone else.
// A process that exits during the listing is left out, as ps would leave it out.
func Listing() (string, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(snapshot)
	me, err := winsec.CurrentSID()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		pid := int(entry.ProcessID)
		if pid <= 0 {
			continue
		}
		birth, user := unknownBirth, -2
		process, openErr := OpenProcess(pid, 0)
		switch {
		case openErr == nil:
			running := process.Running()
			if running {
				if value, birthErr := process.Birth(); birthErr == nil {
					birth = value
				}
				if owner(process, me) {
					user = -1
				}
			}
			process.Close()
			if !running {
				continue
			}
		case errors.Is(openErr, ErrExited):
			continue
		}
		fmt.Fprintf(&out, "%d %d %d R %s\n", pid, pid, user, birth)
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return "", err
	}
	return out.String(), nil
}

func owner(process *Process, me *windows.SID) bool {
	var token windows.Token
	if windows.OpenProcessToken(process.handle, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	return err == nil && windows.EqualSid(user.User.Sid, me)
}

// Descendants returns the running processes whose parent chain reaches pid, from the process table. The
// parent PID is recorded when a process starts, so a process whose parent has exited still names it, which is
// how a group whose leader is gone is found to have survivors.
func Descendants(pid int) ([]int, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	children := map[int][]int{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parent := int(entry.ParentProcessID)
		children[parent] = append(children[parent], int(entry.ProcessID))
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	var found []int
	seen := map[int]bool{pid: true}
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0]] {
			if seen[child] {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			if process, openErr := OpenProcess(child, 0); openErr == nil {
				if process.Running() {
					found = append(found, child)
				}
				process.Close()
			}
		}
	}
	return found, nil
}
