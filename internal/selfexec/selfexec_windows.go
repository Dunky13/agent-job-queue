//go:build windows

package selfexec

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
)

// Command is a command that runs this process's own image with args after argv[0] (ADR 0015).
//
// The installer renames a running agent-heavy.exe to agent-heavy.old-<UTC stamp><digits>.exe and writes the new build under the
// original name. os.Executable reads the path the loader recorded at launch, which still names the original file, so it
// would start the new build from an old process. The system keeps the running image's file object, and its current
// path follows the rename, so asking the system for it names the file this process really runs.
func Command(args ...string) (*exec.Cmd, error) {
	image, err := ImagePath()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(image, args...)
	if len(os.Args) > 0 {
		cmd.Args[0] = os.Args[0]
	}
	return cmd, nil
}

// ImagePath is the path of the file this process runs now, which differs from os.Executable after a rename.
func ImagePath() (string, error) {
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(windows.CurrentProcess(), 0, &buffer[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buffer[:size]), nil
}
