//go:build unix

package backend

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// daemonLockFree is true only when no daemon holds the queue's lifetime lock. The lock file is opened
// without being created or changed, and a lock that cannot be inspected counts as held.
func daemonLockFree(g *Gate) bool {
	busy, err := installInspectLock(g.State, "queue-daemon.lock")
	return err == nil && !busy
}

// updateGateLock serialises every drain operation of the update flow (begin, keep closed, release) across the
// processes that run them, so a `cancel` that releases cannot be followed by a `run` that drains again.
func updateGateLock(g *Gate) (func(), error) {
	if err := g.Prepare(); err != nil {
		return nil, err
	}
	fd, err := unix.Open(filepath.Join(g.State, "update-gate.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return func() { unix.Close(fd) }, nil
}
