//go:build !linux && !windows

package selfexec

import (
	"os"
	"os/exec"
)

// Command is a command that runs this program's executable with args after argv[0].
// Other platforms replace binaries by their own rules (ADR 0014 decision 9 is Linux and Windows only).
func Command(args ...string) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.Command(executable, args...), nil
}
