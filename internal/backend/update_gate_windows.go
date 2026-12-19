//go:build windows

package backend

// daemonLockFree is false until the Windows daemon wiring (WP4b part 2) lets the gate inspect the
// daemon's lock without taking it: the gate then waits for the daemon like any other command.
func daemonLockFree(*Gate) bool { return false }

// updateGateLock is the seam for the Windows drain serialisation (a LockFileEx lock, WP4b part 2).
func updateGateLock(*Gate) (func(), error) { return func() {}, nil }
