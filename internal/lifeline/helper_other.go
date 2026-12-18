//go:build !linux

package lifeline

import "os/exec"

// StartHelper starts a helper. Only Linux has a parent-death signal; the other
// platforms rely on the lifeline pipe alone.
func StartHelper(cmd *exec.Cmd) error { return cmd.Start() }

// RunOnOwnThread runs fn; only Linux needs a thread of its own for helpers.
func RunOnOwnThread(fn func()) { fn() }
