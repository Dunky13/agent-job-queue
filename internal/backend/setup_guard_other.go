//go:build !linux

package backend

// setupGuard has no holder chain to check off Linux: macOS setup is `install`, which checks its own.
func setupGuard(string) error { return nil }
