//go:build windows

package backend

import (
	"os"
	"path/filepath"
	"time"
)

// daemonLockFree is true only when no daemon holds the queue's lifetime lock. A missing lock file is free; an
// existing one is probed with a non-blocking LockFileEx lock that is let go at once. A lock that cannot be
// inspected counts as held, so the gate waits for the daemon like any other command.
func daemonLockFree(g *Gate) bool {
	path := filepath.Join(g.State, "queue-daemon.lock")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return true
	}
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		return false
	}
	defer file.Close()
	unlock, busy, err := tryLock(file)
	if err != nil || busy {
		return false
	}
	unlock()
	return true
}

// updateGateLock serialises the update flow's drain operations across processes (see update_gate_unix.go). LockFileEx
// has a try form only here, so it polls briefly; every holder keeps the lock for a few file operations.
func updateGateLock(g *Gate) (func(), error) {
	if err := g.Prepare(); err != nil {
		return nil, err
	}
	file, err := openPrivate(filepath.Join(g.State, "update-gate.lock"), openLockFile)
	if err != nil {
		return nil, err
	}
	for {
		unlock, busy, err := tryLock(file)
		if err == nil {
			return func() { unlock(); file.Close() }, nil
		}
		if !busy {
			file.Close()
			return nil, err
		}
		time.Sleep(25 * time.Millisecond)
	}
}
