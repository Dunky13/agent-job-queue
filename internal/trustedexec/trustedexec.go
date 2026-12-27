// Package trustedexec starts the Unix and macOS tools the controllers name by a rooted path, and on Windows starts none.
//
// A rooted path such as /bin/launchctl or /usr/bin/git means nothing on Windows, where Go resolves it against the current
// drive's root: /bin/launchctl would run C:\bin\launchctl.exe, a folder any local user can create. Check and CommandContext
// refuse every path there, with ErrRefused, so a call that is reached on Windows fails closed instead of running whatever a
// user planted. On Unix they accept every path, as the callers always ran them.
package trustedexec

import (
	"context"
	"errors"
	"os/exec"
)

// ErrRefused is the reason a path was not run: it is not an absolute path under a trusted location.
var ErrRefused = errors.New("refusing to run a program outside the trusted locations")

// CommandContext is exec.CommandContext for a program that must come from a trusted location. A refused path is the
// command's Err, so Start and Run fail with it before anything is created, as for a program that does not exist.
func CommandContext(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	if err := Check(path); err != nil {
		cmd.Err = err
	}
	return cmd
}
