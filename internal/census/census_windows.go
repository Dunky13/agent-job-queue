//go:build windows

package census

// shortcut: fail-closed stub, replace with Job Object membership in the Windows port
func processGroup() int { return -1 }
