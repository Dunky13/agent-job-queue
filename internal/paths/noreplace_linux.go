//go:build linux

package paths

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves from to to only if to does not exist, atomically and
// leaving one name (renameat2(2) RENAME_NOREPLACE, Linux 3.15). errNoRename
// means the kernel or filesystem lacks it (EINVAL, ENOSYS).
func renameNoReplace(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST):
		return os.ErrExist
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS):
		return errNoRename
	}
	return err
}
