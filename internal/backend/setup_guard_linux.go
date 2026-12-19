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
		if err != nil {
			// A process that exited is no holder. One of ours that cannot be read could be one, so it refuses;
			// other programs' unreadable processes (a non-dumpable ssh-agent) cannot hold our private lock.
			if comm, readErr := os.ReadFile("/proc/" + process.Name() + "/comm"); !errors.Is(err, os.ErrNotExist) && readErr == nil && strings.HasPrefix(string(comm), "agent-") {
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
		holders, err := install.hostQueries().LockHolders(ctx, path)
		if errors.Is(err, os.ErrNotExist) || (err == nil && len(holders) == 0) {
			continue
		}
		if err := install.managedHeldByApp(ctx, "", path, lock.helper); err != nil {
			return fmt.Errorf("An unowned queue process holds %s; setup refused: %w", lock.name, err)
		}
	}
	return nil
}
