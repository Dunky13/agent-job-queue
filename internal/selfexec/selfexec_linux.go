//go:build linux

package selfexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Image is the path that opens the running executable even after its file was replaced.
const Image = "/proc/self/exe"

// commNameLimit is TASK_COMM_LEN minus the terminating NUL.
const commNameLimit = 15

// Command is a command that runs this process's own image with args after argv[0].
func Command(args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(Image, args...)
	cmd.Args[0] = os.Args[0]
	return cmd, nil
}

// init names the process after its argv[0], because the kernel names a process
// after the file it executed ("exe" for /proc/self/exe, a descriptor number for a
// re-executed image). Package initialization runs on the program's first thread,
// the one /proc/<pid>/comm and ps report.
func init() {
	if len(os.Args) == 0 {
		return
	}
	name := []byte(filepath.Base(os.Args[0]))
	if len(name) > commNameLimit {
		name = name[:commNameLimit]
	}
	name = append(name, 0)
	// Best effort: a failure only leaves the kernel's name.
	_ = unix.Prctl(unix.PR_SET_NAME, uintptr(unsafe.Pointer(&name[0])), 0, 0, 0)
	runtime.KeepAlive(name)
}
