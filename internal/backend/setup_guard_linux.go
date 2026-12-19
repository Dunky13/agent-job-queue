//go:build linux

package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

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
	for _, process := range processes {
		pid, err := strconv.Atoi(process.Name())
		if err != nil || pid <= 1 {
			continue
		}
		descriptors, err := os.ReadDir("/proc/" + process.Name() + "/fd")
		if errors.Is(err, os.ErrNotExist) {
			continue // exited meanwhile
		}
		if err != nil {
			comm, _ := os.ReadFile("/proc/" + process.Name() + "/comm")
			status, _ := os.ReadFile("/proc/" + process.Name() + "/status")
			if unreadableHolderMatters(strings.TrimSpace(string(comm)), procUIDs(string(status)), uint32(os.Getuid())) {
				return nil, fmt.Errorf("process %d (%s) cannot be inspected: %w", pid, strings.TrimSpace(string(comm)), err)
			}
			continue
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
			return fmt.Errorf("An unowned queue process holds %s; setup refused: %w", lock.name, err)
		}
	}
	return nil
}
