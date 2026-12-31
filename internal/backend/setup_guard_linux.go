//go:build linux

package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// installLinuxHost lists lock holders from /proc: the Linux package has no lsof to depend on.
type installLinuxHost struct{}

// LockHolders names the processes of this user that hold path open. A process that exits while the list is
// read, or that /proc does not show to this user, is not listed: the census refuses a hidepid mount first.
func (installLinuxHost) LockHolders(ctx context.Context, path string) ([]int, error) {
	// A /proc that hides processes would read as no holder at all: refuse instead.
	if err := census.RequireVisibleProc(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	want, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("lock file identity is unavailable")
	}
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var holders []int
	budget := unreadableAttempts
	for _, process := range processes {
		pid, err := strconv.Atoi(process.Name())
		if err != nil || pid <= 1 {
			continue
		}
		descriptors, err := readProcDir("/proc/" + process.Name() + "/fd")
		if errors.Is(err, os.ErrNotExist) {
			continue // exited meanwhile
		}
		if err != nil {
			var settled bool
			descriptors, settled, err = settleUnreadable(process.Name(), err, &budget)
			if err != nil {
				comm, _ := readProcFile("/proc/" + process.Name() + "/comm")
				return nil, fmt.Errorf("process %d (%s) cannot be inspected: %w", pid, strings.TrimSpace(string(comm)), err)
			}
			if settled {
				continue // not a holder, or no process any more
			}
		}
		for _, descriptor := range descriptors {
			held, err := os.Stat("/proc/" + process.Name() + "/fd/" + descriptor.Name())
			if err != nil {
				continue
			}
			if got, ok := held.Sys().(*syscall.Stat_t); ok && got.Dev == want.Dev && got.Ino == want.Ino {
				holders = append(holders, pid)
				break
			}
		}
	}
	return holders, nil
}

// procRead are the reads of /proc a test can replace to show a process in the middle of exiting or executing.
var (
	readProcDir  = os.ReadDir
	readProcFile = os.ReadFile
	pauseForProc = time.Sleep
)

// unreadableAttempts and unreadablePause bound how long processes that /proc will not show are given to settle: one
// budget for the whole scan of a lock, so a scan that settles late costs about a second and a refusal no more.
const (
	unreadableAttempts = 100
	unreadablePause    = 10 * time.Millisecond
)

// settleUnreadable decides what a refused read of /proc/PID/fd means. The kernel also refuses it to the owner for a
// moment while a process execs or exits: a short-lived helper (a zombie not yet reaped, a child between fork and exec)
// answers "permission denied" and is gone or readable a moment later. So a permission refusal is asked again, out of the
// scan's shared budget, until the entry shows its descriptors (returned), no longer exists, is a program that could never
// hold the lock, or is proven to hold none: a zombie that is its own whole thread group has closed every descriptor. A
// process that is still there and still unreadable when the budget is used up stays refused: its error is returned.
// Any other error, or a program that could never hold the lock (only an agent-* program of this user or root could), is
// decided at once without waiting.
func settleUnreadable(name string, first error, budget *int) (descriptors []os.DirEntry, settled bool, err error) {
	err = first
	for {
		// Asked again each time: by now the process may have exec'd, or the pid may be another program, either of which
		// can be one that could never hold the lock. The rule is the one that applied before, a prefix of the command name.
		if !holderMatters(name) {
			return nil, true, nil
		}
		if !errors.Is(err, fs.ErrPermission) {
			return nil, false, err
		}
		// Before the budget: a zombie that one read clears is not refused because other processes used the budget up.
		if soleZombie(name) {
			return nil, true, nil
		}
		if *budget <= 0 {
			return nil, false, err
		}
		*budget--
		pauseForProc(unreadablePause)
		entries, readErr := readProcDir("/proc/" + name + "/fd")
		if readErr == nil {
			return entries, false, nil
		}
		if errors.Is(readErr, os.ErrNotExist) {
			return nil, true, nil
		}
		err = readErr
	}
}

// holderMatters says whether the process now at this pid could hold our lock if /proc will not show its descriptors.
func holderMatters(name string) bool {
	comm, _ := readProcFile("/proc/" + name + "/comm")
	status, _ := readProcFile("/proc/" + name + "/status")
	return unreadableHolderMatters(strings.TrimSpace(string(comm)), procUIDs(string(status)), uint32(os.Getuid()))
}

// soleZombie reports a process that has exited, is not yet reaped and has no other thread: it has closed every
// descriptor, so it holds no lock. One read of its stat record says so: state Z and a thread count of 1 (field 20). A
// zombie whose group still has threads shows more, and a record the kernel never filled in shows 0 (see
// census.releasedTask), so neither passes.
func soleZombie(name string) bool {
	data, err := readProcFile("/proc/" + name + "/stat")
	if err != nil {
		return false
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return false
	}
	fields := strings.Fields(string(data[end+1:]))
	const threads = 17 // num_threads is field 20; the state is field 3, index 0
	return len(fields) > threads && fields[0] == "Z" && fields[threads] == "1"
}

// procUIDs reads the real, effective, saved and file-system user IDs from the text of /proc/PID/status, which any
// user can read; nothing is returned for a status that does not parse.
func procUIDs(status string) []uint32 {
	for _, line := range strings.Split(status, "\n") {
		if fields, ok := strings.CutPrefix(line, "Uid:"); ok {
			var uids []uint32
			for _, field := range strings.Fields(fields) {
				uid, err := strconv.ParseUint(field, 10, 32)
				if err != nil {
					return nil
				}
				uids = append(uids, uint32(uid))
			}
			return uids
		}
	}
	return nil
}

// unreadableHolderMatters says whether a process whose descriptors cannot be read could hold our lock: an
// agent-* program running as this user or as root. Another user's queue (a shared host) cannot open our private
// lock, and other programs' non-dumpable processes (ssh-agent) are no queue helpers. Nothing known about the
// process fails closed only for an agent-* name.
func unreadableHolderMatters(comm string, uids []uint32, self uint32) bool {
	if !strings.HasPrefix(comm, "agent-") {
		return false
	}
	if len(uids) == 0 {
		return true
	}
	for _, uid := range uids {
		if uid == self || uid == 0 {
			return true
		}
	}
	return false
}

func (installLinuxHost) VerifySignature(context.Context, string) error {
	return errors.New("signature verification is not available on Linux")
}

// setupGuard refuses setup while an unowned process holds a lifetime lock. The holders it accepts are the
// running app's own chain, app, `agent-heavy supervise`, helper, from the packaged files, including those a
// package upgrade replaced under it (" (deleted)", installLinuxChain).
func setupGuard(state string) error {
	install := &installer{state: state, linuxChain: true, host: installLinuxHost{}}
	ctx := context.Background()
	for _, lock := range []struct{ name, helper string }{
		{"queue-daemon.lock", "agent-heavy"},
		{"resource-controller.lock", "agent-heavy"},
		{"remote/supervisor.lock", "agent-remote"},
	} {
		path := filepath.Join(state, lock.name)
		// Only the lock file's own absence means no holder; a /proc that is missing or hidden never does.
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		holders, err := install.hostQueries().LockHolders(ctx, path)
		if errors.Is(err, census.ErrHidepid) || errors.Is(err, census.ErrUnreadable) {
			return &setupRefusal{title: "Make every process visible to Agent Queue", detail: "The process list is incomplete, so the queue's lock holders cannot be checked: " + err.Error()}
		}
		if err != nil {
			return fmt.Errorf("Cannot check who holds %s; setup refused: %w", lock.name, err)
		}
		if len(holders) == 0 {
			continue
		}
		if err := install.managedHeldByApp(ctx, "", path, lock.helper); err != nil {
			// The operator's way out is to end that process: the error names its pid, and the command lists the queue's programs.
			return fmt.Errorf("An unowned queue process holds %s; setup refused: %w. Quit the process named above (pgrep -a agent- lists the queue's programs, but the other lines may be running jobs), then check again.", lock.name, err)
		}
	}
	return nil
}
