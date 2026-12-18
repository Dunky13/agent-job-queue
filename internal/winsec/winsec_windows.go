//go:build windows

package winsec

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// reparseAFUnix is IO_REPARSE_TAG_AF_UNIX, the tag of an AF_UNIX socket file.
const reparseAFUnix = 0x80000023

var errReparse = errors.New("reparse points are not allowed")

var (
	sidOnce sync.Once
	sidUser *windows.SID
	sidErr  error
)

// CurrentSID is the user SID of the process token, never a group such as Administrators.
func CurrentSID() (*windows.SID, error) {
	sidOnce.Do(func() {
		var user *windows.Tokenuser
		if user, sidErr = windows.GetCurrentProcessToken().GetTokenUser(); sidErr == nil {
			sidUser = user.User.Sid
		}
	})
	return sidUser, sidErr
}

// Info is a handle-based os.FileInfo. Mode reports 0600 (files) or 0700 (directories)
// only for an owner-only DACL, so the existing mode checks refuse anything wider.
type Info struct {
	name   string
	size   int64
	mtime  time.Time
	mode   fs.FileMode
	Owned  bool
	Links  uint32
	Volume uint32
	Index  uint64
	// Inherits is true when the owner's ACE passes to new children, as ProtectDirectory sets it.
	Inherits bool
}

func (i *Info) Name() string       { return i.name }
func (i *Info) Size() int64        { return i.size }
func (i *Info) Mode() fs.FileMode  { return i.mode }
func (i *Info) ModTime() time.Time { return i.mtime }
func (i *Info) IsDir() bool        { return i.mode.IsDir() }
func (i *Info) Sys() any           { return i }

// Lstat inspects path without following a final reparse point.
func Lstat(path string) (os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	info, err := inspect(handle, filepath.Base(path))
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	return info, nil
}

// Stat inspects an open file through its handle, which must carry READ_CONTROL (Open does).
func Stat(f *os.File) (os.FileInfo, error) {
	info, err := inspect(windows.Handle(f.Fd()), filepath.Base(f.Name()))
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: f.Name(), Err: err}
	}
	return info, nil
}

func inspect(handle windows.Handle, name string) (*Info, error) {
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &data); err != nil {
		return nil, err
	}
	info := &Info{name: name, size: int64(data.FileSizeHigh)<<32 | int64(data.FileSizeLow), mtime: time.Unix(0, data.LastWriteTime.Nanoseconds()), Links: data.NumberOfLinks, Volume: data.VolumeSerialNumber, Index: uint64(data.FileIndexHigh)<<32 | uint64(data.FileIndexLow)}
	// A directory symlink or junction is a link, not a directory, as os.Lstat reports it on Unix.
	if data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		info.mode |= fs.ModeDir
	}
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tag struct{ Attributes, ReparseTag uint32 }
		if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
			return nil, err
		}
		if tag.ReparseTag == reparseAFUnix {
			info.mode |= fs.ModeSocket
		} else {
			info.mode |= fs.ModeSymlink
		}
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	me, err := CurrentSID()
	if err != nil {
		return nil, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, err
	}
	info.Owned = owner != nil && owner.Equals(me)
	dacl, _, err := sd.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return nil, err
	}
	var perm fs.FileMode
	perm, info.Inherits = permissions(dacl, me, info.mode.IsDir(), err == nil)
	info.mode |= perm
	return info, nil
}

// permissions maps a DACL onto Unix mode bits: group and other bits carry what any
// principal besides the owner may do, except that SYSTEM and Administrators count only
// as readers, so a default inherited DACL is not private but is not writable by others.
// Any right outside plain reads and execute, such as FILE_DELETE_CHILD, counts as write.
// Inherit-only ACEs do not apply to the object itself. inherits reports whether the
// owner's ACE passes to new files and subdirectories.
func permissions(dacl *windows.ACL, me *windows.SID, directory, present bool) (mode fs.FileMode, inherits bool) {
	owner := fs.FileMode(0o600)
	if directory {
		owner = 0o700
	}
	if !present || dacl == nil {
		return owner | 0o077, false // No DACL or a null DACL grants everyone access.
	}
	const (
		read   = windows.FILE_READ_DATA | windows.FILE_READ_EA | windows.GENERIC_READ
		exec   = windows.FILE_EXECUTE | windows.GENERIC_EXECUTE
		benign = read | exec | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	)
	var wide fs.FileMode
	for index := uint16(0); index < dacl.AceCount; index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(index), &ace); err != nil {
			return owner | 0o077, false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return owner | 0o077, false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		flags := ace.Header.AceFlags
		if sid.Equals(me) {
			inherits = inherits || flags&windows.OBJECT_INHERIT_ACE != 0 && flags&windows.CONTAINER_INHERIT_ACE != 0
			continue
		}
		if flags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		trusted := sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
		mask := uint32(ace.Mask)
		if mask&^uint32(windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.SYNCHRONIZE) == 0 {
			continue
		}
		wide |= 0o044
		if !trusted {
			if mask&^benign != 0 {
				wide |= 0o022
			}
			if mask&exec != 0 {
				wide |= 0o011
			}
		}
	}
	return owner | wide, inherits
}

// Open opens an existing file, or creates it with an owner-only DACL, without following
// a reparse point. access is a file access mask such as windows.GENERIC_READ.
func Open(path string, access uint32, create bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	var attributes *windows.SecurityAttributes
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		if attributes, err = privateAttributes(false, "FA"); err != nil {
			return nil, &fs.PathError{Op: "open", Path: path, Err: err}
		}
		disposition = windows.OPEN_ALWAYS
	}
	handle, err := windows.CreateFile(name, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, attributes, disposition, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	var data windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &data); err == nil && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = errReparse
	}
	if err != nil {
		windows.CloseHandle(handle)
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// CreateNew creates path as a new file with an owner-only DACL in one step and opens it
// for writing; it fails if the path exists, even as a link.
func CreateNew(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	attributes, err := privateAttributes(false, "FA")
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// CreateExclusive creates path as a new private file and closes it again.
func CreateExclusive(path string) error {
	file, err := CreateNew(path)
	if err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return &fs.PathError{Op: "close", Path: path, Err: err}
	}
	return nil
}

// descriptor is an owner-only security descriptor: the current user owns the object and
// holds its only allowed ACE, and the DACL is protected from inheritance. Directories
// pass inherit so children created inside get the same owner-only DACL.
func descriptor(inherit bool, rights string) (*windows.SECURITY_DESCRIPTOR, error) {
	me, err := CurrentSID()
	if err != nil {
		return nil, err
	}
	flags := ""
	if inherit {
		flags = "OICI"
	}
	return windows.SecurityDescriptorFromString("O:" + me.String() + "D:P(A;" + flags + ";" + rights + ";;;" + me.String() + ")")
}

func privateAttributes(inherit bool, rights string) (*windows.SecurityAttributes, error) {
	sd, err := descriptor(inherit, rights)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

// ProtectDirectory gives a directory the user owns an inheritable owner-only DACL, the
// umask equivalent: new children inherit it. SetNamedSecurityInfo rewrites every child,
// so a directory that is already private and inheriting is left alone.
func ProtectDirectory(path string) error {
	if info, err := Lstat(path); err == nil {
		if inspected := info.(*Info); inspected.Owned && inspected.mode.IsDir() && inspected.mode.Perm()&0o077 == 0 && inspected.Inherits {
			return nil
		}
	}
	sd, err := descriptor(true, "FA")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// lockOffset puts the lock far beyond any real end of file, so a holder never blocks
// another process from reading the file: LockFileEx is mandatory, unlike flock.
const lockOffset = 0x7fffffff

// TryLock takes a non-blocking exclusive lock for the life of the handle. busy reports
// another holder, in this process or another. After a crash Windows releases the lock when
// it closes the dead process's handles, which can take a moment, so a caller that does not
// wait may briefly see busy.
func TryLock(f *os.File) (unlock func(), busy bool, err error) {
	handle := windows.Handle(f.Fd())
	region := func() *windows.Overlapped { return &windows.Overlapped{OffsetHigh: lockOffset} }
	err = windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, region())
	if err != nil {
		return nil, errors.Is(err, windows.ERROR_LOCK_VIOLATION), err
	}
	return func() { _ = windows.UnlockFileEx(handle, 0, 1, 0, region()) }, false, nil
}

// KnownFolder resolves a folder through SHGetKnownFolderPath, never an environment variable.
func KnownFolder(id *windows.KNOWNFOLDERID) (string, error) {
	return windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT)
}

// Home is the user's profile folder.
func Home() (string, error) { return KnownFolder(windows.FOLDERID_Profile) }

// LocalAppData is the per-machine application data folder of the user.
func LocalAppData() (string, error) { return KnownFolder(windows.FOLDERID_LocalAppData) }

// Environment is the allowlisted environment helpers and queue jobs need to run. Folders
// come from known folders and the system directories, never the inherited environment;
// PATHEXT alone is inherited (with a system default), because it is a setting, not a path.
func Environment() (map[string]string, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}
	local, err := LocalAppData()
	if err != nil {
		return nil, err
	}
	roaming, err := KnownFolder(windows.FOLDERID_RoamingAppData)
	if err != nil {
		return nil, err
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	temp := filepath.Join(local, "Temp") // The per-user default of TEMP and TMP.
	// PATHEXT is the one inherited value: it is a per-machine setting, not a path, and no API reports it.
	pathext := os.Getenv("PATHEXT")
	if pathext == "" {
		pathext = ".COM;.EXE;.BAT;.CMD"
	}
	return map[string]string{
		"SystemRoot": root, "USERPROFILE": home, "HOME": home, "LOCALAPPDATA": local, "APPDATA": roaming,
		"TEMP": temp, "TMP": temp, "PATHEXT": pathext, "ComSpec": filepath.Join(system, "cmd.exe"),
	}, nil
}

// PrivateDefaults is the umask equivalent: it makes the current user the default owner
// of new objects (an elevated administrator's default is the Administrators group) and
// gives them an owner-only default DACL. Child processes inherit both.
func PrivateDefaults() error {
	me, err := CurrentSID()
	if err != nil {
		return err
	}
	// Generic all, because the default also covers process, thread and job objects.
	sd, err := descriptor(false, "GA")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	var token windows.Token
	if err = windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	owner := struct{ Owner *windows.SID }{me}
	if err = windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner))); err != nil {
		return err
	}
	defaults := struct{ DefaultDacl *windows.ACL }{dacl}
	err = windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&defaults)), uint32(unsafe.Sizeof(defaults)))
	runtime.KeepAlive(sd)
	return err
}
