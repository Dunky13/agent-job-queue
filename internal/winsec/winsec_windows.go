//go:build windows

package winsec

import (
	"errors"
	"fmt"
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

var (
	errReparse      = errors.New("reparse points are not allowed")
	errForeignOwner = errors.New("owned by another principal")
	errHardLinked   = errors.New("has another hard link")
	errNotDirectory = errors.New("not a directory")
)

// fullAccess is FILE_ALL_ACCESS, the rights of the finished owner ACE. pendingRights is the same
// minus FILE_DELETE_CHILD: the owner ACE an unfinished walk leaves on the root. It still inherits,
// so children keep their access (setting a DACL propagates to inheriting children), but it is not
// the finished shape, so the next call walks again.
const (
	fullAccess    = 0x1F01FF
	pendingRights = "0x1F01BF"
)

// errChanged says a name stopped being the object the walk opened.
var errChanged = errors.New("changed while being protected")

// beforeOpen and beforePin are test hooks: before the walk opens an entry, and between opening a
// directory and pinning it.
var beforeOpen, beforePin func(path string)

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
	// Protected is true when the DACL does not take ACEs from its parent.
	Protected bool
}

func (i *Info) Name() string       { return i.name }
func (i *Info) Size() int64        { return i.size }
func (i *Info) Mode() fs.FileMode  { return i.mode }
func (i *Info) ModTime() time.Time { return i.mtime }
func (i *Info) IsDir() bool        { return i.mode.IsDir() }
func (i *Info) Sys() any           { return i }

// isNameSurrogate reports the reparse tag bit that marks a point which stands for another name:
// IO_REPARSE_TAG_SYMLINK, IO_REPARSE_TAG_MOUNT_POINT and their kin.
func isNameSurrogate(tag uint32) bool { return tag&0x20000000 != 0 }

// Lstat inspects path without following a final reparse point.
func Lstat(path string) (os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: refine(path, err)}
	}
	defer windows.CloseHandle(handle)
	info, err := inspect(handle, filepath.Base(path))
	if err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	return info, nil
}

// refine turns the access denied that Windows reports for a file whose deletion is pending
// into file not found. DeleteFile with the legacy disposition on a file with open handles
// only marks it, and until the last handle closes every new open fails with
// STATUS_DELETE_PENDING, which Win32 reports as plain access denied; SQLite journals retire
// this way. Only that exact status, or a name that vanished since, reads as missing: asking
// the kernel again with NtCreateFile tells it apart from a genuine denial.
func refine(path string, err error) error {
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return err
	}
	absolute, absErr := filepath.Abs(path)
	if absErr != nil {
		return err
	}
	name, nameErr := windows.NewNTUnicodeString(`\??\` + absolute)
	if nameErr != nil {
		return err
	}
	attributes := &windows.OBJECT_ATTRIBUTES{ObjectName: name}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	ntErr := windows.NtCreateFile(&handle, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, attributes, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if ntErr == nil {
		windows.CloseHandle(handle)
		return err
	}
	if code, ok := ntErr.(windows.NTStatus); ok {
		switch code {
		case windows.STATUS_DELETE_PENDING, windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
			return windows.ERROR_FILE_NOT_FOUND
		}
	}
	return err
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
		return nil, fmt.Errorf("file information: %w", err)
	}
	info := &Info{name: name, size: int64(data.FileSizeHigh)<<32 | int64(data.FileSizeLow), mtime: time.Unix(0, data.LastWriteTime.Nanoseconds()), Links: data.NumberOfLinks, Volume: data.VolumeSerialNumber, Index: uint64(data.FileIndexHigh)<<32 | uint64(data.FileIndexLow)}
	// A name surrogate (symlink, junction, mount point) is a link, not what it points at, as os.Lstat
	// reports it on Unix. Other reparse points (compression, deduplication, cloud placeholders) are
	// ordinary files and directories whose data sits elsewhere, so they keep their kind.
	surrogate, afUnix := false, false
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tag struct{ Attributes, ReparseTag uint32 }
		if err := windows.GetFileInformationByHandleEx(handle, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
			return nil, err
		}
		surrogate, afUnix = isNameSurrogate(tag.ReparseTag), tag.ReparseTag == reparseAFUnix
	}
	switch {
	case afUnix:
		info.mode |= fs.ModeSocket
	case surrogate:
		info.mode |= fs.ModeSymlink
	case data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		info.mode |= fs.ModeDir
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("security descriptor: %w", err)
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
	if control, _, err := sd.Control(); err == nil {
		info.Protected = control&windows.SE_DACL_PROTECTED != 0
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
		mask := uint32(ace.Mask)
		// CREATOR OWNER names the owner of whatever inherits it, so it is the owner, not a foreigner.
		if sid.Equals(me) || sid.IsWellKnown(windows.WinCreatorOwnerSid) {
			// Only the finished shape counts: full access, passed to files and directories. The
			// pending shape of an unfinished walk (pendingRights) is deliberately not it.
			inherits = inherits || flags&(windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE|windows.INHERIT_ONLY_ACE|windows.NO_PROPAGATE_INHERIT_ACE) == windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE && mask == fullAccess
			continue
		}
		// What a directory's foreign ACE passes to new children counts as access even when it is
		// inherit-only, because files created without an explicit descriptor inherit it.
		inheritable := directory && flags&(windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE) != 0
		if flags&windows.INHERIT_ONLY_ACE != 0 && !inheritable {
			continue
		}
		trusted := sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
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
		if !create {
			err = refine(path, err)
		}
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

// CreateDirectory creates one directory with the owner-only inheritable DACL ProtectDirectory gives, in one step, so it is
// never visible with the parent's wider access. It fails if the path exists.
func CreateDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	attributes, err := privateAttributes(true, "FA")
	if err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if err = windows.CreateDirectory(name, attributes); err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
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

// protectAccess is what the walk needs from a handle: the descriptor, and the right to rewrite its DACL.
const protectAccess = windows.READ_CONTROL | windows.WRITE_DAC | windows.FILE_READ_ATTRIBUTES

// ProtectDirectory gives a directory the user owns an inheritable owner-only DACL, the umask
// equivalent: new children inherit it. A directory that is already private, protected and
// inheriting is left alone, so the calls on every start are cheap.
//
// Otherwise it makes the whole tree owner-only. Every DACL here is set with
// SetKernelObjectSecurity, which does not propagate: SetSecurityInfo on a directory handle
// rewrites everything that inherits from it, including a hard link's other name outside the
// tree (CI showed that), so the walk does the work explicitly instead. It visits every
// existing descendant, files, sockets and subdirectories, setting the same protected
// owner-only DACL this package gives what it creates, including children with a DACL of
// their own. Each entry is opened once without following a reparse point and a directory is
// pinned (data access, no delete sharing) while it is listed, and its name is compared with the
// pinned object, so a name swapped for a link between open and pin is refused, not followed. It refuses a name surrogate (symlink or junction), a file with
// a second link, and anything not owned by the user, because the owner of a foreign entry keeps
// the right to widen it again.
//
// One refused entry stops the walk and fails every later call until a person removes or re-owns
// it: the error names the path. The queue cannot guess whether such an entry is safe to touch.
//
// The root is written in two steps so a failed walk is retried rather than skipped: first an
// owner-only DACL whose ACE inherits but lacks FILE_DELETE_CHILD (the pending shape, so files
// created meanwhile are usable), then the walk, then the finished one. After a failure the
// root is owner-only, its tree partly done, and the next call walks again. Nothing propagates,
// so entries a refused walk never reached keep whatever access they had, wide ones included,
// until a later call walks the whole tree successfully.
func ProtectDirectory(path string) error {
	handle, err := openForProtect(path, true)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	inspected, err := inspect(handle, filepath.Base(path))
	if err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	if err = checkProtectable(path, inspected, true); err != nil {
		return err
	}
	if inspected.Protected && inspected.mode.Perm()&0o077 == 0 && inspected.Inherits {
		return nil
	}
	if err = setOwnerOnly(handle, path, true, pendingRights); err != nil {
		return err
	}
	// Listing needs a right the owner may have lost, so the pin comes after the first write.
	pinned, err := pinDirectory(handle, path)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pinned)
	if err = protectChildren(path); err != nil {
		return err
	}
	return setOwnerOnly(handle, path, true, "FA")
}

// pinDirectory reopens the same directory with data access and no delete sharing, which is
// what stops it being renamed or removed: share modes bind only handles with data access. The
// reopen is relative to the handle with an empty name, so it lands on the object that was
// checked and repaired. The walk lists by name, so the name is then compared with the pinned
// object: a directory renamed away and replaced by a junction between open and pin shows as a
// different object and is refused instead of followed.
func pinDirectory(handle windows.Handle, path string) (windows.Handle, error) {
	if beforePin != nil {
		beforePin(path)
	}
	empty := &windows.NTUnicodeString{}
	attributes := &windows.OBJECT_ATTRIBUTES{RootDirectory: handle, ObjectName: empty}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	var pinned windows.Handle
	var status windows.IO_STATUS_BLOCK
	err := windows.NtCreateFile(&pinned, windows.FILE_LIST_DIRECTORY|windows.SYNCHRONIZE, attributes, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return 0, &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	if err = sameObject(handle, path); err != nil { // The pin itself holds no attribute access.
		windows.CloseHandle(pinned)
		return 0, err
	}
	return pinned, nil
}

// sameObject checks that path, opened afresh without following a reparse point, is the object
// handle refers to.
func sameObject(handle windows.Handle, path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	byName, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	defer windows.CloseHandle(byName)
	var pinned, named windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &pinned); err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	if err = windows.GetFileInformationByHandle(byName, &named); err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	if pinned.VolumeSerialNumber != named.VolumeSerialNumber || pinned.FileIndexHigh != named.FileIndexHigh || pinned.FileIndexLow != named.FileIndexLow {
		return &fs.PathError{Op: "protect", Path: path, Err: errChanged}
	}
	return nil
}

// vanished reports that a directory was deleted, or its deletion is pending, which the kernel
// reports as an NT status that Win32 never sees.
func vanished(err error) bool {
	var status windows.NTStatus
	if errors.As(err, &status) {
		switch status {
		case windows.STATUS_DELETE_PENDING, windows.STATUS_FILE_DELETED, windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
			return true
		}
	}
	return errors.Is(err, os.ErrNotExist)
}

// openForProtect opens an entry for the walk without following a reparse point, asking only for
// what the owner always holds (the descriptor, rewriting the DACL, attributes). A file allows
// delete sharing, so a daemon that removes or replaces it is not blocked; a directory is pinned
// separately, once its DACL is repaired.
func openForProtect(path string, directory bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if !directory {
		share |= windows.FILE_SHARE_DELETE
	}
	handle, err := windows.CreateFile(name, protectAccess, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	return handle, nil
}

// checkProtectable refuses what the walk must not rewrite. The error says how to clear it, since
// the refusal repeats until someone does.
func checkProtectable(path string, info *Info, root bool) error {
	refuse := func(reason error, remedy string) error {
		return &fs.PathError{Op: "protect", Path: path, Err: fmt.Errorf("%w; %s", reason, remedy)}
	}
	switch {
	case info.mode&fs.ModeSymlink != 0:
		return refuse(errReparse, "remove it")
	case root && !info.mode.IsDir():
		return refuse(errNotDirectory, "remove it")
	case !info.Owned:
		return refuse(errForeignOwner, "remove or re-own it")
	case !info.mode.IsDir() && info.Links != 1:
		return refuse(errHardLinked, "remove or re-own it")
	}
	return nil
}

// setOwnerOnly replaces the DACL through the handle with the protected owner-only one;
// inheriting is for directories whose children should take it.
func setOwnerOnly(handle windows.Handle, path string, inheriting bool, rights string) error {
	sd, err := descriptor(inheriting, rights)
	if err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	// SetKernelObjectSecurity, unlike SetSecurityInfo, does not propagate to what inherits.
	if err = windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, sd); err != nil {
		return &fs.PathError{Op: "protect", Path: path, Err: err}
	}
	return nil
}

// protectChildren makes every descendant of directory owner-only. The caller holds directory's
// handle open, so the name stays the directory while it is listed.
func protectChildren(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return &fs.PathError{Op: "protect", Path: directory, Err: err}
	}
	for _, entry := range entries {
		if err = protectChild(filepath.Join(directory, entry.Name()), entry.IsDir()); err != nil {
			return err
		}
	}
	return nil
}

// protectChild makes one entry owner-only. An entry that vanished since the listing, or whose
// deletion is pending, is skipped: a daemon removing its own files is not a reason to stop.
// isDirectory is the listing's guess, which only picks the share mode; the handle decides.
func protectChild(path string, isDirectory bool) error {
	for attempt := 0; ; attempt++ {
		if beforeOpen != nil {
			beforeOpen(path)
		}
		handle, err := openForProtect(path, isDirectory)
		if errors.Is(refined(path, err), os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		inspected, err := inspect(handle, filepath.Base(path))
		if err != nil {
			windows.CloseHandle(handle)
			return &fs.PathError{Op: "protect", Path: path, Err: err}
		}
		if inspected.mode.IsDir() != isDirectory {
			// Replaced by the other kind since the listing: reopen with the right sharing, once.
			windows.CloseHandle(handle)
			if attempt > 0 {
				return &fs.PathError{Op: "protect", Path: path, Err: errChanged}
			}
			isDirectory = !isDirectory
			continue
		}
		err = protectOpened(handle, path, inspected, isDirectory)
		if err == nil && isDirectory {
			err = protectPinned(handle, path)
		}
		windows.CloseHandle(handle)
		return err
	}
}

// protectPinned walks a directory whose DACL was just repaired, holding it pinned meanwhile.
func protectPinned(handle windows.Handle, path string) error {
	pinned, err := pinDirectory(handle, path)
	if vanished(err) {
		return nil // A daemon removed the directory since it was opened.
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pinned)
	return protectChildren(path)
}

func protectOpened(handle windows.Handle, path string, inspected *Info, isDirectory bool) error {
	if err := checkProtectable(path, inspected, false); err != nil {
		return err
	}
	// A socket is a file with a reparse point of its own kind: owner-only, but never inheriting.
	return setOwnerOnly(handle, path, isDirectory, "FA")
}

// refined reads a failed open as missing when the file is delete-pending or gone.
func refined(path string, err error) error {
	if err == nil {
		return nil
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return refine(path, pathErr.Err)
	}
	return err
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

// Lock takes the same exclusive lock as TryLock, waiting for its holder instead of failing at once.
func Lock(f *os.File) (unlock func(), err error) {
	handle := windows.Handle(f.Fd())
	region := func() *windows.Overlapped { return &windows.Overlapped{OffsetHigh: lockOffset} }
	if err = windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, region()); err != nil {
		return nil, err
	}
	return func() { _ = windows.UnlockFileEx(handle, 0, 1, 0, region()) }, nil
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

// renameInfoEx is FILE_RENAME_INFO with the extended flags FileRenameInfoEx takes.
type renameInfoEx struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// Replace moves from onto to, replacing to even while readers hold it open. os.Rename is
// MoveFileEx, which fails with access denied when the target has an open handle; a
// rename by handle with POSIX semantics unlinks the old file by name and lets those
// handles keep reading it. Every handle on the target must allow FILE_SHARE_DELETE, as
// Open does. A brief sharing violation, or an access denied while the target's own deletion is
// still pending (a scanner or indexer holding the old file), is retried, because both clear
// once that handle closes; any other error ends the attempt.
func Replace(from, to string) error {
	if _, err := windows.UTF16FromString(to); err != nil {
		return &fs.PathError{Op: "rename", Path: to, Err: err}
	}
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: from, Err: err}
	}
	var handle windows.Handle
	for attempt := 0; ; attempt++ {
		handle, err = windows.CreateFile(source, windows.DELETE|windows.SYNCHRONIZE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err == nil {
			break
		}
		// A scanner that has just opened the new file without FILE_SHARE_DELETE blocks the open for DELETE.
		if attempt == replaceAttempts || !retryable(err) {
			return &fs.PathError{Op: "rename", Path: from, Err: err}
		}
		pause()
	}
	defer windows.CloseHandle(handle)
	return ReplaceHandle(handle, from, to)
}

// ReplaceHandle is Replace for a caller that already holds the source open with DELETE access, so it can set
// security on that same handle first and no name is resolved between the checks and the rename. from only
// names the file for the fallback and for errors.
func ReplaceHandle(handle windows.Handle, from, to string) error {
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: to, Err: err}
	}
	// The name is part of the structure: allocate header plus the UTF-16 name without its terminator.
	size := int(unsafe.Offsetof(renameInfoEx{}.FileName)) + len(name)*2
	buffer := make([]byte, size)
	info := (*renameInfoEx)(unsafe.Pointer(&buffer[0]))
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.FileNameLength = uint32((len(name) - 1) * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buffer[unsafe.Offsetof(renameInfoEx{}.FileName)])), len(name)), name)
	for attempt := 0; ; attempt++ {
		err = windows.SetFileInformationByHandle(handle, windows.FileRenameInfoEx, &buffer[0], uint32(size))
		if err == nil {
			return nil
		}
		if needsLegacyRename(err) {
			return legacyReplace(from, to)
		}
		if attempt == replaceAttempts || !retryable(err) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
		pause()
	}
}

// replaceAttempts bounds Replace's retries: about two seconds at pause's default.
const replaceAttempts = 40

// retryable says a sharing violation or an access denied, which clear once the other handle closes.
func retryable(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// pause is the wait between Replace attempts; tests replace it.
var pause = func() { time.Sleep(50 * time.Millisecond) }

// SyncDirectory flushes a directory handle. FlushFileBuffers documents files and volumes, not
// directories, so this relies on observed NTFS behavior: the call succeeds on a handle with
// write access and backup semantics (os.Open asks for neither), and the rename it follows
// is journaled by NTFS regardless. Where the call fails the caller sees the error.
func SyncDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &fs.PathError{Op: "sync", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &fs.PathError{Op: "sync", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	if err = windows.FlushFileBuffers(handle); err != nil {
		return &fs.PathError{Op: "sync", Path: path, Err: err}
	}
	return nil
}

// SQLitePath is the path part of a SQLite file URI. SQLite takes a drive letter only after a
// slash, and a relative, UNC, extended-length or drive-relative path has no safe URI form.
func SQLitePath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	volume := filepath.VolumeName(absolute)
	if len(volume) != 2 || volume[1] != ':' || len(absolute) < 3 || absolute[2] != '\\' {
		return "", errors.New("The queue database must be on a drive-letter path, not a UNC or extended-length path: " + path)
	}
	return "/" + filepath.ToSlash(absolute), nil
}

// needsLegacyRename reports that the volume cannot rename by handle with POSIX semantics, as
// FAT, exFAT and some network shares cannot, so the plain replace must be used instead.
func needsLegacyRename(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}

// legacyReplace is MoveFileEx with replace and write-through, which any volume supports but
// which fails while a reader holds the target open.
func legacyReplace(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: from, Err: err}
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: to, Err: err}
	}
	if err = windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
