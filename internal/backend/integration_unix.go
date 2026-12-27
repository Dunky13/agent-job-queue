//go:build unix

package backend

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type integrationIdentity struct {
	device   uint64
	inode    uint64
	mode     uint32
	owner    uint32
	links    uint64
	size     int64
	modified unix.Timespec
	changed  unix.Timespec
}

func integrationStatIdentity(info *unix.Stat_t) integrationIdentity {
	return integrationIdentity{uint64(info.Dev), info.Ino, uint32(info.Mode), info.Uid, uint64(info.Nlink), info.Size, info.Mtim, info.Ctim}
}

func integrationDirectorySafe(descriptor int, final bool) error {
	var info unix.Stat_t
	if err := unix.Fstat(descriptor, &info); err != nil {
		return err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFDIR || (info.Uid != 0 && info.Uid != uint32(os.Getuid())) {
		return errors.New("Instructions have a non-owned or non-directory parent")
	}
	writable := uint32(info.Mode)&0022 != 0
	sharedTemporary := info.Uid == 0 && uint32(info.Mode)&unix.S_ISVTX != 0
	if writable && !sharedTemporary {
		return errors.New("Instructions have a group/world-writable parent")
	}
	if final && (info.Uid != uint32(os.Getuid()) || writable) {
		return errors.New("Instructions directory must be owned by you and not group/world-writable")
	}
	return nil
}

func integrationParent(path string, create bool) (*os.File, error) {
	if !integrationValidPath(path) {
		return nil, errors.New("Instruction paths must be absolute and must not contain '..'")
	}
	descriptor, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	closeOnError := func(err error) (*os.File, error) { _ = unix.Close(descriptor); return nil, err }
	if err = integrationDirectorySafe(descriptor, false); err != nil {
		return closeOnError(err)
	}
	parts := strings.FieldsFunc(filepath.Dir(path), func(r rune) bool { return r == '/' })
	for index, part := range parts {
		child, openErr := unix.Openat(descriptor, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(openErr, unix.ENOENT) && create {
			if err := unix.Mkdirat(descriptor, part, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
				return closeOnError(err)
			}
			child, openErr = unix.Openat(descriptor, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if openErr != nil {
			return closeOnError(openErr)
		}
		if err := integrationDirectorySafe(child, index == len(parts)-1); err != nil {
			_ = unix.Close(child)
			return closeOnError(err)
		}
		_ = unix.Close(descriptor)
		descriptor = child
	}
	if len(parts) == 0 {
		if err := integrationDirectorySafe(descriptor, true); err != nil {
			return closeOnError(err)
		}
	}
	return os.NewFile(uintptr(descriptor), filepath.Dir(path)), nil
}

func integrationRead(parent *os.File, name string) ([]byte, *integrationIdentity, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	source := os.NewFile(uintptr(fd), name)
	defer source.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, nil, err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 {
		return nil, nil, errors.New("Instructions must be a regular, single-link file owned by you")
	}
	if uint32(info.Mode)&0022 != 0 {
		return nil, nil, errors.New("Instructions must not be group/world-writable")
	}
	if info.Size > integrationMaxBytes {
		return nil, nil, errors.New("Instructions exceed the 1 MiB safety limit")
	}
	before := integrationStatIdentity(&info)
	data, err := io.ReadAll(io.LimitReader(source, integrationMaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > integrationMaxBytes {
		return nil, nil, errors.New("Instructions exceed the 1 MiB safety limit")
	}
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, nil, err
	}
	if before != integrationStatIdentity(&info) {
		return nil, nil, errors.New("Instructions changed during inspection; retry after the other editor finishes")
	}
	return data, &before, nil
}

func integrationReadPath(path string) ([]byte, *integrationIdentity, error) {
	parent, err := integrationParent(path, false)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()
	return integrationRead(parent, filepath.Base(path))
}

func integrationSameFile(parent *os.File, path string, data []byte, before *integrationIdentity) error {
	actual, current, err := integrationRead(parent, filepath.Base(path))
	if err != nil {
		return err
	}
	if (current == nil) != (before == nil) || (current != nil && *current != *before) || !bytes.Equal(actual, data) {
		return errors.New("Instructions changed concurrently; no replacement was made")
	}
	reopened, err := integrationParent(path, false)
	if err != nil {
		return err
	}
	defer reopened.Close()
	var first, second unix.Stat_t
	if err := unix.Fstat(int(parent.Fd()), &first); err != nil {
		return err
	}
	if err := unix.Fstat(int(reopened.Fd()), &second); err != nil {
		return err
	}
	if first.Dev != second.Dev || first.Ino != second.Ino {
		return errors.New("Instructions directory changed concurrently; no replacement was made")
	}
	return nil
}

func integrationPrivateWrite(parent *os.File, name string, data []byte) error {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

// Hooks belong to the operation, so concurrency tests need no global mutable state.
type integrationHooks struct {
	write func(*os.File, string, []byte) error
}

func IntegrationChange(runner, action string) error {
	return integrationChange(runner, action, integrationHooks{write: integrationPrivateWrite})
}

func integrationChange(runner, action string, hooks integrationHooks) error {
	if action != "install" && action != "remove" {
		return errors.New("Unknown integration action")
	}
	spec, err := integrationLookup(runner)
	if err != nil {
		return err
	}
	path, err := spec.target()
	if err != nil {
		return err
	}
	if action == "remove" {
		data, _, err := integrationReadPath(path)
		if err != nil {
			return err
		}
		_, _, managed, err := integrationManaged(data)
		if err != nil {
			return err
		}
		if !managed {
			return nil
		}
	}
	parent, err := integrationParent(path, action == "install")
	if err != nil {
		return err
	}
	defer parent.Close()
	lockFD, err := unix.Openat(int(parent.Fd()), ".agent-job-queue.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	lock := os.NewFile(uintptr(lockFD), "agent integration lock")
	defer lock.Close()
	var info unix.Stat_t
	if err := unix.Fstat(lockFD, &info); err != nil {
		return err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 || uint32(info.Mode)&0077 != 0 {
		return errors.New("Unsafe agent integration lock")
	}
	if err := unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return errors.New("Another agent integration update is running; try again when it finishes")
		}
		return err
	}
	data, before, err := integrationRead(parent, filepath.Base(path))
	if err != nil {
		return err
	}
	replacement, err := integrationReplacement(spec, action, data)
	if err != nil || replacement == nil {
		return err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	token := hex.EncodeToString(random)
	temporary := ".agent-job-queue-" + token + ".tmp"
	defer unix.Unlinkat(int(parent.Fd()), temporary, 0)
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	if before != nil {
		if err := hooks.write(parent, filepath.Base(path)+".agent-job-queue-backup-"+token, data); err != nil {
			return err
		}
		if err := parent.Sync(); err != nil {
			return err
		}
	}
	if err := hooks.write(parent, temporary, replacement); err != nil {
		return err
	}
	if before != nil {
		if err := unix.Fchmodat(int(parent.Fd()), temporary, before.mode&07777, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
	}
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	currentTarget, err := spec.target()
	if err != nil {
		return err
	}
	if currentTarget != path {
		return errors.New("Agent instruction precedence changed concurrently; retry")
	}
	if err := unix.Renameat(int(parent.Fd()), temporary, int(parent.Fd()), filepath.Base(path)); err != nil {
		return err
	}
	return parent.Sync()
}
