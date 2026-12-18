//go:build unix

package paths

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// readPrivate applies the checks ReadPrivate in internal/backend applies: no
// symlink, a regular file owned by the user, no group or other access, and a
// size limit. It lives here because the backend, the remote service and the
// app registry all need the record and cannot import each other.
func readPrivate(path string, uid int) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || int(stat.Uid) != uid || info.Mode().Perm()&0o077 != 0 || stat.Nlink != 1 {
		return nil, fmt.Errorf("unsafe paths record: %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, recordLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > recordLimit {
		return nil, errors.New("paths record exceeds the size limit")
	}
	return data, nil
}

// writeExclusive creates the record without replacing anything: the state
// directory is made private first, and an existing name is never followed.
func writeExclusive(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return &os.PathError{Op: "create", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
