//go:build windows

package backend

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
)

// integrationIdentity is what the safety checks and the change detection read from one file or directory, taken from
// an open handle. It is comparable, so a changed file, or a swapped one (another file index), differs. The checks take
// it as plain values so a test can state a file owned by another account.
type integrationIdentity struct {
	regular, directory bool
	owned              bool
	writable           bool // another principal may change it: the Unix group/world-writable bits
	links              uint32
	size               int64
	modified           int64
	volume             uint32
	index              uint64
}

func integrationIdentityOf(info os.FileInfo) (integrationIdentity, error) {
	inspected, ok := info.(*winsec.Info)
	if !ok {
		return integrationIdentity{}, errors.New("Instructions could not be inspected")
	}
	return integrationIdentity{
		regular: info.Mode().IsRegular(), directory: info.IsDir(), owned: inspected.Owned, writable: info.Mode().Perm()&0o022 != 0,
		links: inspected.Links, size: info.Size(), modified: info.ModTime().UnixNano(), volume: inspected.Volume, index: inspected.Index,
	}, nil
}

var (
	errIntegrationReparse = errors.New(integrationReparseMessage)
	errIntegrationText    = errors.New(integrationNotTextMessage)
)

// integrationFileSafe is the Unix rule for the file itself: regular, single-link, owned by the current user, and
// not changeable by anyone else (winsec reads SYSTEM and Administrators as readers only).
func integrationFileSafe(file integrationIdentity) error {
	if !file.regular || !file.owned || file.links != 1 {
		return errors.New("Instructions must be a regular, single-link file owned by you")
	}
	if file.writable {
		return errors.New("Instructions must not be group/world-writable")
	}
	if file.size > integrationMaxBytes {
		return errors.New("Instructions exceed the 1 MiB safety limit")
	}
	return nil
}

// integrationDirectorySafe is the Unix rule for one directory of the path. Directories from the trust anchor down are
// strict: owned by the current user and not changeable by anyone else. Those above it are only required to be
// directories, because the drive root and C:\Users carry rights for Authenticated Users by default.
func integrationDirectorySafe(directory integrationIdentity, strict, final bool) error {
	if !directory.directory || (strict && !final && !directory.owned) {
		return errors.New("Instructions have a non-owned or non-directory parent")
	}
	if strict && !final && directory.writable {
		return errors.New("Instructions have a group/world-writable parent")
	}
	if final && (!strict || !directory.owned || directory.writable) {
		return errors.New("Instructions directory must be owned by you and not group/world-writable")
	}
	return nil
}

var integrationReservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

// integrationNameSafe refuses what Windows reads as something other than the plain file or directory name: a stream
// (a colon), a device name, a wildcard, or a trailing dot or space that the Win32 path rules drop.
func integrationNameSafe(name string) bool {
	if name == "" || strings.ContainsAny(name, `<>:"|?*`) || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 }) >= 0 {
		return false
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	return !integrationReservedName.MatchString(strings.SplitN(name, ".", 2)[0])
}

// integrationDirectory is the pinned directory that holds the instructions, with every directory above it. Each
// handle allows sharing for read and write but not for delete, so no name of the path can be renamed or replaced while
// the value is open; that is what the Unix descriptor chain gives.
type integrationDirectory struct {
	path     string
	chain    []*os.File
	identity integrationIdentity
}

func (directory *integrationDirectory) Close() error {
	var first error
	for index := len(directory.chain) - 1; index >= 0; index-- {
		if err := directory.chain[index].Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// integrationOpenDirectory opens a directory without following a reparse point and refuses any reparse point. It asks
// for list access because the kernel ignores the sharing mode of a handle that only reads attributes or the security
// descriptor, and the missing delete sharing is what stops a rename.
func integrationOpenDirectory(path string) (*os.File, integrationIdentity, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, integrationIdentity{}, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, integrationIdentity{}, err
	}
	file := os.NewFile(uintptr(handle), path)
	var data windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &data); err == nil && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = errIntegrationReparse
	}
	var identity integrationIdentity
	if err == nil {
		var info os.FileInfo
		if info, err = winsec.Stat(file); err == nil {
			identity, err = integrationIdentityOf(info)
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, integrationIdentity{}, err
	}
	return file, identity, nil
}

// integrationPathParts checks a path and splits it into its drive and the names between.
func integrationPathParts(path string) (string, []string, error) {
	if !integrationValidPath(path) {
		return "", nil, errors.New("Instruction paths must be absolute and must not contain '..'")
	}
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || len(path) < 3 || path[2] != '\\' {
		return "", nil, errors.New("Instruction paths must start with a drive letter, not a network or extended-length path")
	}
	parts := strings.Split(path[3:], `\`)
	for _, part := range parts {
		if !integrationNameSafe(part) {
			return "", nil, fmt.Errorf("Instruction path component %q is not a plain file or directory name", part)
		}
	}
	return volume, parts, nil
}

// integrationParent walks the path from the drive root, pinning each directory, and returns the one that holds the file.
// The trust anchor is the user's profile directory (a known folder, never an environment variable) when the path is
// under it, or else the path's first directory owned by the current user. From the anchor down every directory must be a real
// directory owned by you and not changeable by others; above it each must still be a real directory.
func integrationParent(path string, create bool) (*integrationDirectory, error) {
	volume, parts, err := integrationPathParts(path)
	if err != nil {
		return nil, err
	}
	parts = parts[:len(parts)-1]
	home, err := homeDirectory()
	if err != nil {
		return nil, err
	}
	probe, homeIdentity, err := integrationOpenDirectory(home)
	if err != nil {
		return nil, fmt.Errorf("Cannot inspect the home directory: %w", err)
	}
	_ = probe.Close()
	parent := &integrationDirectory{path: volume + `\` + strings.Join(parts, `\`)}
	// A textual prefix only picks the rule: a path that reaches the profile another way meets no identical directory
	// and is refused below, and a profile spelled differently is just anchored by the second rule.
	underHome := len(parent.path) > len(home) && strings.EqualFold(parent.path[:len(home)], home) && parent.path[len(home)] == '\\'
	current, anchored := volume+`\`, false
	for index := -1; index < len(parts); index++ {
		if index >= 0 {
			current = filepath.Join(current, parts[index])
		}
		file, identity, openErr := integrationOpenDirectory(current)
		if errors.Is(openErr, fs.ErrNotExist) && create && anchored {
			if err := os.Mkdir(current, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				_ = parent.Close()
				return nil, err
			}
			file, identity, openErr = integrationOpenDirectory(current)
		}
		if openErr != nil {
			_ = parent.Close()
			return nil, openErr
		}
		parent.chain = append(parent.chain, file)
		isHome := identity.volume == homeIdentity.volume && identity.index == homeIdentity.index
		anchored = anchored || isHome || (!underHome && identity.owned)
		if err := integrationDirectorySafe(identity, anchored, index == len(parts)-1); err != nil {
			_ = parent.Close()
			return nil, err
		}
		parent.identity = identity
	}
	return parent, nil
}

// integrationStat reads the identity of an open file.
func integrationStat(file *os.File) (integrationIdentity, error) {
	info, err := fstat(file)
	if err != nil {
		return integrationIdentity{}, err
	}
	return integrationIdentityOf(info)
}

// integrationOpenError words a refusal to open the file itself: a link, a directory or another kind of object is
// told apart from a plain failure by asking the handle-based lstat.
func integrationOpenError(path string, err error) error {
	if info, statErr := lstat(path); statErr == nil {
		if info.Mode()&fs.ModeSymlink != 0 {
			return errIntegrationReparse
		}
		if !info.Mode().IsRegular() {
			return errors.New("Instructions must be a regular, single-link file owned by you")
		}
	}
	return err
}

// integrationText refuses what is not UTF-8 text. A UTF-16 file (the PowerShell 5 redirection default) would be
// corrupted by the UTF-8 section, and Go would read it as unmarked.
func integrationText(data []byte) error {
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) || bytes.IndexByte(data, 0) >= 0 {
		return errIntegrationText
	}
	return nil
}

func integrationRead(parent *integrationDirectory, name string) ([]byte, *integrationIdentity, error) {
	path := filepath.Join(parent.path, name)
	source, err := openPrivate(path, openReadNoFollow)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, integrationOpenError(path, err)
	}
	defer source.Close()
	before, err := integrationStat(source)
	if err != nil {
		return nil, nil, err
	}
	if err := integrationFileSafe(before); err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(source, integrationMaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > integrationMaxBytes {
		return nil, nil, errors.New("Instructions exceed the 1 MiB safety limit")
	}
	after, err := integrationStat(source)
	if err != nil {
		return nil, nil, err
	}
	if before != after {
		return nil, nil, errors.New("Instructions changed during inspection; retry after the other editor finishes")
	}
	if err := integrationText(data); err != nil {
		return nil, nil, err
	}
	return data, &before, nil
}

func integrationReadPath(path string) ([]byte, *integrationIdentity, error) {
	parent, err := integrationParent(path, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()
	return integrationRead(parent, filepath.Base(path))
}

func integrationSameFile(parent *integrationDirectory, path string, data []byte, before *integrationIdentity) error {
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
	if reopened.identity.volume != parent.identity.volume || reopened.identity.index != parent.identity.index {
		return errors.New("Instructions directory changed concurrently; no replacement was made")
	}
	return nil
}

// integrationPrivateWrite creates a new owner-only file, which fails if the name exists, even as a link.
func integrationPrivateWrite(parent *integrationDirectory, name string, data []byte) error {
	file, err := createTemporary(filepath.Join(parent.path, name))
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// integrationAccess is the access list of the file being replaced, read before the replacement and given to the new
// file after it: a file shared on purpose stays shared, and one made private stays private, as the Unix mode copy
// keeps. It is applied afterwards because the list can lack DELETE for the owner, which the rename needs on the new
// file, and until it is applied the new file is private to the current user, the narrower state.
type integrationAccess struct {
	descriptor *windows.SECURITY_DESCRIPTOR
	dacl       *windows.ACL
	flags      windows.SECURITY_INFORMATION
}

func integrationReadAccess(path string) (integrationAccess, error) {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return integrationAccess{}, err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return integrationAccess{}, err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return integrationAccess{}, err
	}
	flags := windows.DACL_SECURITY_INFORMATION | windows.SECURITY_INFORMATION(windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags = windows.DACL_SECURITY_INFORMATION | windows.SECURITY_INFORMATION(windows.PROTECTED_DACL_SECURITY_INFORMATION)
	}
	return integrationAccess{descriptor, dacl, flags}, nil
}

func (access integrationAccess) apply(path string) error {
	defer runtime.KeepAlive(access.descriptor)
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, access.flags, nil, nil, access.dacl, nil)
}

// Hooks belong to the operation, so concurrency tests need no global mutable state.
type integrationHooks struct {
	write func(*integrationDirectory, string, []byte) error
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
	lock, err := openPrivate(filepath.Join(parent.path, ".agent-job-queue.lock"), openLockFile)
	if err != nil {
		return err
	}
	defer lock.Close()
	held, err := integrationStat(lock)
	if err != nil {
		return err
	}
	if !held.regular || !held.owned || held.links != 1 || held.writable {
		return errors.New("Unsafe agent integration lock")
	}
	unlock, busy, err := tryLock(lock)
	if busy {
		return errors.New("Another agent integration update is running; try again when it finishes")
	}
	if err != nil {
		return err
	}
	defer unlock()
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
	defer os.Remove(filepath.Join(parent.path, temporary))
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	if before != nil {
		if err := hooks.write(parent, filepath.Base(path)+".agent-job-queue-backup-"+token, data); err != nil {
			return err
		}
		if err := syncDirectory(parent.path); err != nil {
			return err
		}
	}
	if err := hooks.write(parent, temporary, replacement); err != nil {
		return err
	}
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	var access integrationAccess
	if before != nil {
		if access, err = integrationReadAccess(path); err != nil {
			return err
		}
	}
	currentTarget, err := spec.target()
	if err != nil {
		return err
	}
	if currentTarget != path {
		return errors.New("Agent instruction precedence changed concurrently; retry")
	}
	if err := replaceFile(filepath.Join(parent.path, temporary), path); err != nil {
		return err
	}
	if before != nil {
		if err := access.apply(path); err != nil {
			return fmt.Errorf("The instructions were saved, but the file's access list could not be restored, so only you can reach it: %w", err)
		}
	}
	return syncDirectory(parent.path)
}
