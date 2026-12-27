//go:build !windows

package trustedexec

// Check accepts every path: on Unix a rooted path names the file it says, and the system directories are the callers' own.
func Check(string) error { return nil }
