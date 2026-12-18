//go:build unix

package backend

// daemonLockFree is true only when no daemon holds the queue's lifetime lock. The lock file is opened
// without being created or changed, and a lock that cannot be inspected counts as held.
func daemonLockFree(g *Gate) bool {
	busy, err := installInspectLock(g.State, "queue-daemon.lock")
	return err == nil && !busy
}
