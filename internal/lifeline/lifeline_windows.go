//go:build windows

package lifeline

import (
	"fmt"
	"os"
)

// Adopt refuses a supervised start on windows: with no lifeline watcher the helper would run unsupervised.
// shortcut: fail-closed stub, replace with a handle-based lifeline over a Job Object in the Windows port
func Adopt(watch bool) bool {
	_, present := os.LookupEnv(Env)
	_ = os.Unsetenv(Env)
	if watch && present {
		fmt.Fprintln(os.Stderr, "agent-queue: supervised helpers are not supported on windows yet")
		os.Exit(125)
	}
	return false
}
