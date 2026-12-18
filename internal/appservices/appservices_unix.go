//go:build unix

package appservices

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func readFile(boundary, filename string, limit int64, bundle, executable bool) ([]byte, error) {
	boundary, filename = systemPath(boundary), systemPath(filename)
	if limit < 0 || limit > 512*1024*1024 {
		return nil, errors.New("invalid service metadata size limit")
	}
	if !filepath.IsAbs(boundary) || filepath.Clean(boundary) != boundary || !strings.HasPrefix(filename, boundary+"/") || filepath.Clean(filename) != filename {
		return nil, errors.New("invalid service metadata boundary")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	current := ""
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(filename), "/"), "/") {
		current += "/" + part
		child, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if openErr != nil {
			return nil, openErr
		}
		fd = child
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil {
			unix.Close(fd)
			return nil, err
		}
		if !serviceParentSafe(current, boundary, bundle, executable, &st) {
			unix.Close(fd)
			if executable {
				return nil, errors.New("executable location permits replacement by another account; use the explicit installer in a protected folder and install in your account's Applications directory")
			}
			return nil, errors.New("unsafe service metadata parent")
		}
	}
	defer unix.Close(fd)
	fileFD, err := unix.Openat(fd, filepath.Base(filename), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fileFD), filename)
	defer f.Close()
	var before, after unix.Stat_t
	if err := unix.Fstat(fileFD, &before); err != nil {
		return nil, err
	}
	if uint32(before.Mode)&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1 || uint32(before.Mode)&0022 != 0 || before.Uid != uint32(os.Getuid()) && !(bundle && before.Uid == 0) {
		return nil, errors.New("unsafe service metadata file")
	}
	if before.Size > limit {
		return nil, errors.New("service metadata exceeds size limit")
	}
	if executable {
		if uint32(before.Mode)&0111 == 0 {
			return nil, errors.New("managed helper is not executable")
		}
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("service metadata exceeds size limit")
	}
	if err := unix.Fstat(fileFD, &after); err != nil {
		return nil, err
	}
	if before.Dev != after.Dev || before.Ino != after.Ino || before.Size != after.Size || before.Mode != after.Mode || before.Uid != after.Uid || before.Nlink != after.Nlink || before.Mtim != after.Mtim || before.Ctim != after.Ctim {
		return nil, errors.New("service metadata changed during inspection")
	}
	return raw, nil
}

func serviceParentSafe(current, boundary string, bundle, executable bool, st *unix.Stat_t) bool {
	inside := current == boundary || strings.HasPrefix(current, boundary+"/")
	owner := st.Uid == uint32(os.Getuid()) || st.Uid == 0 && (!inside || bundle)
	// Shared Applications remains readable as package data. Executable paths
	// inherit that exception only from the stock admin-group directory.
	shared := !inside && st.Uid == 0 && (uint32(st.Mode)&unix.S_ISVTX != 0 ||
		current == "/Applications" && uint32(st.Mode)&0002 == 0 && (!executable || StockApplications(st)))
	return owner && (uint32(st.Mode)&0022 == 0 || shared)
}

// AdminGroup is the macOS admin group that owns the stock /Applications.
const AdminGroup = 80

// StockApplications reports whether st describes the stock /Applications
// directory: owned by root and writable by no one beyond root and the admin
// group. Administrators can already replace any code on this Mac, so Finder
// drag-and-drop installation there retains executable custody.
func StockApplications(st *unix.Stat_t) bool {
	return uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR && st.Uid == 0 && st.Gid == AdminGroup && uint32(st.Mode)&0002 == 0
}

// Resolve only macOS's fixed, root-owned aliases above a private boundary.
// Symlinks within homes, installation roots and bundles are always rejected.
func systemPath(path string) string {
	for _, alias := range []string{"/var", "/tmp"} {
		if path != alias && !strings.HasPrefix(path, alias+"/") {
			continue
		}
		var st unix.Stat_t
		if err := unix.Lstat(alias, &st); err != nil || uint32(st.Mode)&unix.S_IFMT != unix.S_IFLNK || st.Uid != 0 {
			continue
		}
		target, err := os.Readlink(alias)
		if err == nil && (target == "private"+alias || target == "/private"+alias) {
			return "/private" + path
		}
	}
	return path
}
