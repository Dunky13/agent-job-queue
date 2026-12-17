//go:build windows

package lifeline

import "os"

// Adopt reports false: no lifeline is watched on windows yet. The variable is still removed so no child inherits it.
// shortcut: fail-closed stub, replace with a handle-based lifeline over a Job Object in the Windows port
func Adopt(watch bool) bool {
	_ = os.Unsetenv(Env)
	return false
}
