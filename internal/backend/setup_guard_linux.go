//go:build linux

package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// installLinuxHost lists lock holders from /proc: the Linux package has no lsof to depend on.
type installLinuxHost struct{}

// LockHolders names the processes of this user that hold path open. A process that exits while the list is
// read, or that /proc does not show to this user, is not listed: the census refuses a hidepid mount first.
func (installLinuxHost) LockHolders(ctx context.Context, path string) ([]int, error) {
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

func (installLinuxHost) VerifySignature(context.Context, string) error { return nil }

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
