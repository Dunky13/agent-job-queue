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

// Descendants returns the processes that descend from the worker pid with the recorded birth, found through the
// parent PIDs the process table keeps. A parent PID goes stale when its process exits, and its number can then
// name an unrelated process, so a child counts only if it was created after its parent was (starting from the
// recorded birth): a long-running process whose stale parent PID happens to equal the worker's is older than the
// worker and is left out. If a live process now holds the PID with another birth, it is not the worker, and
// processes created after that impostor are its children, not the worker's. A process that cannot be opened is counted,
// because nothing says it is gone.
//
// shortcut: a survivor whose parent chain is broken (its parent exited) is not reachable through live parents; replace with a
// held Job Object handle that outlives the daemon when that gap matters.
func Descendants(pid int, birth string) ([]int, error) {
	recorded, err := BirthNanos(birth)
	if err != nil {
		return nil, err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	table := map[int][]int{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parent := int(entry.ParentProcessID)
		table[parent] = append(table[parent], int(entry.ProcessID))
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	if len(table[pid]) == 0 {
		// Nothing names this PID as a parent, so there is nothing to follow.
		return nil, nil
	}
	var impostor uint64
	if holder, openErr := OpenProcess(pid, 0); openErr == nil {
		if holder.Running() {
			if value, birthErr := holder.Birth(); birthErr == nil {
				if nanos, parseErr := BirthNanos(value); parseErr == nil && nanos != recorded {
					impostor = nanos
				}
			}
		}
		holder.Close()
	}
	return survivors(table, pid, recorded, impostor, processBirth), nil
}

// BelowWorker reports whether pid is a live descendant of the worker root with the recorded birth, by a chain of parent
// PIDs that each name a live process created no later than its child, ending at a root with exactly that birth. It
// refuses whatever it cannot read, unlike Descendants, which counts an unreadable process: a yes lets a command run inline
// in the worker's slot, so a stale or reused parent PID must never satisfy it.
func BelowWorker(pid, root int, birth string) bool {
	recorded, err := BirthNanos(birth)
	if err != nil {
		return false
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snapshot)
	parents := map[int]int{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parents[int(entry.ProcessID)] = int(entry.ParentProcessID)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false
	}
	return chainReaches(parents, pid, root, recorded, processBirth)
}

// chainReaches follows the parent PIDs from pid up to root. Every process on the way must be readable and alive, no
// younger than its child, and root must have the recorded birth.
func chainReaches(parents map[int]int, pid, root int, recorded uint64, birthOf func(int) (uint64, bool, bool)) bool {
	born, gone, unknown := birthOf(pid)
	if gone || unknown || pid == root {
		return false
	}
	for depth := 0; depth < 256; depth++ {
		parent, known := parents[pid]
		if !known {
			return false
		}
		parentBorn, gone, unknown := birthOf(parent)
		if gone || unknown || parentBorn > born {
			return false
		}
		if parent == root {
			return parentBorn == recorded
		}
		pid, born = parent, parentBorn
	}
	return false
}

// processBirth is a process's creation time in nanoseconds: gone when it has exited, unknown when it cannot be read.
func processBirth(pid int) (nanos uint64, gone, unknown bool) {
	process, err := OpenProcess(pid, 0)
	if errors.Is(err, ErrExited) {
		return 0, true, false
	}
	if err != nil {
		return 0, false, true
	}
	defer process.Close()
	if !process.Running() {
		return 0, true, false
	}
	value, err := process.Birth()
	if err != nil {
		return 0, false, true
	}
	nanos, err = BirthNanos(value)
	return nanos, false, err != nil
}

// survivors walks children by parent PID from root with its recorded birth. A child must be created no earlier than
// its parent, and, when an impostor holds root's PID, before the impostor was created.
func survivors(children map[int][]int, root int, recorded, impostor uint64, birthOf func(int) (uint64, bool, bool)) []int {
	type step struct {
		pid   int
		birth uint64
	}
	var found []int
	seen := map[int]bool{root: true}
	for queue := []step{{root, recorded}}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0].pid] {
			if seen[child] {
				continue
			}
			seen[child] = true
			born, gone, unknown := birthOf(child)
			if gone {
				continue
			}
			if !unknown {
				if born < queue[0].birth || (queue[0].pid == root && impostor != 0 && born >= impostor) {
					continue
				}
			}
			found = append(found, child)
			// An unreadable creation time keeps the parent's bound for its own children.
			next := born
			if unknown {
				next = queue[0].birth
			}
			queue = append(queue, step{child, next})
		}
	}
	return found
}
