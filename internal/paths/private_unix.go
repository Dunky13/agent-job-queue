//go:build unix

package paths

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ReadPrivateFile is the one private-file reader: it refuses a symlink, anything
// but a regular file, a file another user owns, one readable or writable by
// group or others, one with more than one link, and one larger than limit. The
// backend's ReadPrivate, the remote service's settings and the paths record all
// read through it.
func ReadPrivateFile(path string, limit int64) ([]byte, error) {
	return readPrivate(path, os.Getuid(), limit)
}

func readPrivate(path string, uid int, limit int64) ([]byte, error) {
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
		return nil, ErrUnsafe
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

var errNoRename = errors.New("no-replace rename is unsupported")

// writeExclusive publishes the record whole or not at all: it writes and syncs a
// private temporary file, then moves it into place without replacing anything,
// so the record never has two names. A crash before the move leaves no record.
func writeExclusive(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	temporary := filepath.Join(directory, "."+filepath.Base(path)+"."+hex.EncodeToString(suffix)+".tmp")
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	err = renameNoReplace(temporary, path)
	if errors.Is(err, errNoRename) {
		// Without it, link the name in and drop the temporary name before the
		// directory sync, so the window with two links is as short as it can be.
		if err = os.Link(temporary, path); err == nil {
			// A concurrent setup's repair may already have removed the name.
			if err = os.Remove(temporary); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// repairRecordDirectory is first setup's cleanup after a crash. A crash between
// a link and its removal leaves the record with a second name, a temporary
// sibling with the same inode, which the one-link rule would refuse forever; that
// sibling is removed. Other temporary files older than a minute are removed too.
func repairRecordDirectory(path string) {
	record, err := os.Lstat(path)
	directory := filepath.Dir(path)
	siblings, globErr := filepath.Glob(filepath.Join(directory, "."+filepath.Base(path)+".*.tmp"))
	if globErr != nil {
		return
	}
	for _, sibling := range siblings {
		info, statErr := os.Lstat(sibling)
		if statErr != nil {
			continue
		}
		if err == nil && os.SameFile(record, info) || time.Since(info.ModTime()) > time.Minute {
			os.Remove(sibling)
		}
	}
}
