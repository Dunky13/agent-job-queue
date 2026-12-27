// Package trustedexec starts external programs by absolute path, and on Windows only from a location a standard user
// cannot write to.
//
// The tools the controllers run are Unix and macOS programs named by a rooted path such as /bin/launchctl or /usr/bin/git.
// On Windows Go resolves a rooted path without a drive against the current drive's root, so /bin/launchctl would run
// C:\bin\launchctl.exe, a folder any local user can create. Check and CommandContext refuse such a path, and any other
// path outside the Windows and Program Files folders, with an error that names it.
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
