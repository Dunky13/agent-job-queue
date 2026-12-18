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
	if data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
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
	info.mode |= permissions(dacl, me, info.mode.IsDir(), err == nil)
	return info, nil
}

// permissions maps a DACL onto Unix mode bits: group and other bits carry what any
// principal besides the owner may do, except that SYSTEM and Administrators count only
// as readers, so a default inherited DACL is not private but is not writable by others.
func permissions(dacl *windows.ACL, me *windows.SID, directory, present bool) fs.FileMode {
	owner := fs.FileMode(0o600)
	if directory {
		owner = 0o700
	}
	if !present || dacl == nil {
		return owner | 0o077 // No DACL or a null DACL grants everyone access.
	}
	var wide fs.FileMode
	for index := uint16(0); index < dacl.AceCount; index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(index), &ace); err != nil {
			return owner | 0o077
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return owner | 0o077
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(me) {
			continue
		}
		const (
			read    = windows.FILE_READ_DATA | windows.GENERIC_READ | windows.GENERIC_ALL | windows.GENERIC_EXECUTE
			write   = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.GENERIC_WRITE | windows.GENERIC_ALL | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER
			execute = windows.FILE_EXECUTE | windows.GENERIC_EXECUTE | windows.GENERIC_ALL
		)
		trusted := sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
		mask := uint32(ace.Mask)
		if mask&(read|write|execute) == 0 {
			continue
		}
		wide |= 0o044
		if !trusted {
			if mask&write != 0 {
				wide |= 0o022
			}
			if mask&execute != 0 {
				wide |= 0o011
			}
		}
	}
	return owner | wide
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
		if attributes, err = privateAttributes(false); err != nil {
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

// CreateExclusive creates path as a new file with an owner-only DACL and closes it.
func CreateExclusive(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "create", Path: path, Err: err}
	}
	attributes, err := privateAttributes(false)
	if err != nil {
		return &fs.PathError{Op: "create", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &fs.PathError{Op: "create", Path: path, Err: err}
	}
	return windows.CloseHandle(handle)
}

// descriptor is an owner-only security descriptor: the current user owns the object and
// holds its only allowed ACE, and the DACL is protected from inheritance. Directories
// pass inherit so children created inside get the same owner-only DACL.
func descriptor(inherit bool) (*windows.SECURITY_DESCRIPTOR, error) {
	me, err := CurrentSID()
	if err != nil {
		return nil, err
	}
	flags := ""
	if inherit {
		flags = "OICI"
	}
	return windows.SecurityDescriptorFromString("O:" + me.String() + "D:P(A;" + flags + ";FA;;;" + me.String() + ")")
}

func privateAttributes(inherit bool) (*windows.SecurityAttributes, error) {
	sd, err := descriptor(inherit)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

// ProtectDirectory replaces the DACL of a directory the user owns with an inheritable
// owner-only one. It is the umask equivalent: new children inherit it.
func ProtectDirectory(path string) error {
	sd, err := descriptor(true)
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
// another holder, in this process or another.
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

// Environment is the allowlisted environment helpers and queue jobs need to run: the
// folders come from known folders and the system directory, not the inherited environment.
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
	temp := os.TempDir()
	pathext := os.Getenv("PATHEXT") // No API reports PATHEXT; it is a per-machine setting.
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
	sd, err := descriptor(false)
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

// ProtectFile replaces the DACL of a file the user owns with a protected owner-only one.
func ProtectFile(path string) error {
	sd, err := descriptor(false)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
