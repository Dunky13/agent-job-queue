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
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
)

// integrationIdentity is what the safety checks and the change detection read from one open file or directory, all
// through its handle. It is comparable, so a changed file, a swapped one (another file ID), a changed access list or
// a changed change time all differ. The checks take it as plain values so a test can state a file owned by another
// account.
type integrationIdentity struct {
	regular, directory bool
	owned              bool // the owner is the current user
	installOwner       bool // the owner is the current user, Administrators or SYSTEM (installOwnerSID)
	trustedOwner       bool // the owner is the current user, SYSTEM, Administrators or TrustedInstaller
	writable           bool // winsec's reading: another principal may change it (the Unix group/world-writable bits)
	foreignWrite       bool // the access list gives another principal a write, add, delete or rewrite-access right here
	foreignReplace     bool // ... or a right to delete, re-permission or take over this directory or its children
	links              uint32
	size               int64
	modified, changed  int64
	volume             uint64
	id                 [16]byte
	access             string // the owner and access list in SDDL, which the new file receives
}

// fileIDInfo and fileBasicInfo are FILE_ID_INFO and FILE_BASIC_INFO, which x/sys names only by class.
type fileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

// The rights that let a principal change what a directory holds or the directory itself, and the narrower set that lets
// one replace or re-permission what already exists (adding a name is not in it: the next component of a path is there).
const (
	integrationDeleteChild   = 0x40
	integrationReplaceRights = integrationDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL
	integrationWriteRights   = integrationReplaceRights | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.GENERIC_WRITE
)

// integrationTrustedSID is the current user and the accounts that already control every file here: SYSTEM,
// Administrators and TrustedInstaller. CREATOR OWNER names whoever owns what inherits it.
func integrationTrustedSID(sid *windows.SID, me *windows.SID) bool {
	return sid != nil && (sid.Equals(me) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.IsWellKnown(windows.WinCreatorOwnerSid) || sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
}

// integrationForeignRights reports whether an access list gives any of the rights to anyone but the trusted accounts.
// Inherit-only entries do not apply to the object, a deny entry is not counted, and an entry of a kind it does not
// read counts as a grant, so the answer fails closed.
func integrationForeignRights(dacl *windows.ACL, me *windows.SID, rights uint32) (bool, error) {
	if dacl == nil {
		return true, nil // No DACL grants everyone access.
	}
	for index := uint16(0); index < dacl.AceCount; index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(index), &ace); err != nil {
			return false, err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return true, nil
		}
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !integrationTrustedSID(sid, me) && uint32(ace.Mask)&rights != 0 {
			return true, nil
		}
	}
	return false, nil
}

// integrationInspect reads the identity of an open file or directory through its handle, which needs READ_CONTROL and
// FILE_READ_ATTRIBUTES.
func integrationInspect(file *os.File) (integrationIdentity, error) {
	info, err := fstat(file)
	if err != nil {
		return integrationIdentity{}, err
	}
	inspected, ok := info.(*winsec.Info)
	if !ok {
		return integrationIdentity{}, errors.New("Instructions could not be inspected")
	}
	handle := windows.Handle(file.Fd())
	var id fileIDInfo
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return integrationIdentity{}, errors.New("Instructions must be on an NTFS or ReFS volume")
	}
	var basic fileBasicInfo
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return integrationIdentity{}, fmt.Errorf("file times: %w", err)
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return integrationIdentity{}, fmt.Errorf("security descriptor: %w", err)
	}
	me, err := winsec.CurrentSID()
	if err != nil {
		return integrationIdentity{}, err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return integrationIdentity{}, err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return integrationIdentity{}, err
	}
	foreign, err := integrationForeignRights(dacl, me, integrationWriteRights)
	if err != nil {
		return integrationIdentity{}, err
	}
	replace, err := integrationForeignRights(dacl, me, integrationReplaceRights)
	if err != nil {
		return integrationIdentity{}, err
	}
	return integrationIdentity{
		regular: info.Mode().IsRegular(), directory: info.IsDir(), owned: inspected.Owned, trustedOwner: integrationTrustedSID(owner, me), installOwner: installOwnerSID(owner, me),
		writable: info.Mode().Perm()&0o022 != 0, foreignWrite: foreign, foreignReplace: replace, links: inspected.Links, size: info.Size(),
		modified: info.ModTime().UnixNano(), changed: basic.ChangeTime, volume: id.VolumeSerialNumber, id: id.FileID, access: descriptor.String(),
	}, nil
}

var (
	errIntegrationReparse = errors.New(integrationReparseMessage)
	errIntegrationText    = errors.New(integrationNotTextMessage)
	errIntegrationBusy    = errors.New("Instructions directory is in use by another program; try again when it finishes")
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

// integrationDirectorySafe is the Unix rule for one directory of the path. Unix accepts a parent owned by root when
// nobody else can write it, and a sticky shared one such as /tmp; here every directory except the last must be owned by
// the current user, SYSTEM, Administrators or TrustedInstaller. Below the trust anchor (the profile) its access list must
// give no other principal a write, add, delete or rewrite-access right. Above it, no other principal may hold a right to
// delete, re-permission or take over what exists, which the default drive root and C:\Users satisfy: they let
// Authenticated Users add folders, and an added name cannot replace one that exists. The directory that holds the file
// must be owned by the current user and not changeable by others.
func integrationDirectorySafe(directory integrationIdentity, strict, final bool) error {
	if !directory.directory || (!final && !directory.trustedOwner) {
		return errors.New("Instructions have a non-owned or non-directory parent")
	}
	if !final && ((strict && directory.foreignWrite) || directory.foreignReplace) {
		return errors.New("Instructions have a group/world-writable parent")
	}
	if final && (!strict || !directory.owned || directory.writable || directory.foreignWrite) {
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

// integrationChildBudget is the longest name added to the directory (a backup copy's), and so how much of MAX_PATH the
// path must leave. The Win32 calls here take no extended-length prefix, and a path past the limit would otherwise read
// as a file that does not exist.
const integrationChildBudget = 60

// integrationDirectory is the pinned directory that holds the instructions, with every directory above it. Each handle
// has list access and does not share delete, so no directory of the path can be renamed or replaced while the value is
// open, and every child (the next directory, the file, the lock, the backup, the temporary) is created or opened
// relative to its parent's handle by the kernel, never by a path, so no name is looked up twice. The pins share write,
// because the rename of a file into the directory opens it for writing, so an empty directory can still be turned into
// a junction; the handle answers for the object it holds, and stillDirectory asks it again.
type integrationDirectory struct {
	path       string
	chain      []*os.File
	made       []bool // the walk created this directory
	names      []string
	identities []integrationIdentity
	identity   integrationIdentity // of the last directory
}

func (directory *integrationDirectory) handle() windows.Handle {
	return windows.Handle(directory.chain[len(directory.chain)-1].Fd())
}

func (directory *integrationDirectory) Close() error {
	var first error
	for index := len(directory.chain) - 1; index >= 0; index-- {
		if err := directory.chain[index].Close(); err != nil && first == nil {
			first = err
		}
	}
	directory.chain = nil
	return first
}

// stillDirectory says no pinned directory is a reparse point. Another handle may write to a pin, so an empty directory,
// such as one just made here, can be turned into a junction after it was checked; each handle answers for the object
// it holds.
func (directory *integrationDirectory) stillDirectory() error {
	for _, file := range directory.chain {
		var data windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &data); err != nil {
			return err
		}
		if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errIntegrationReparse
		}
	}
	return nil
}

// integrationFileID reads the volume serial and 128-bit file ID of an open object.
func integrationFileID(handle windows.Handle) (fileIDInfo, error) {
	var id fileIDInfo
	err := windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
	return id, err
}

// removeCreated deletes the directories the walk created, deepest first. Each pin is closed, then the name is opened
// again relative to its parent's pin, checked to be the directory that was made (the volume serial and file ID), and
// deleted through that handle; a name that no longer is that directory is left and reported.
func (directory *integrationDirectory) removeCreated() error {
	var first error
	for index := len(directory.chain) - 1; index > 0; index-- {
		if !directory.made[index] {
			continue
		}
		directory.made[index] = false
		_ = directory.chain[index].Close()
		want := directory.identities[index]
		err := winsec.DeleteChildAt(windows.Handle(directory.chain[index-1].Fd()), directory.names[index], func(handle windows.Handle) error {
			id, err := integrationFileID(handle)
			if err != nil {
				return err
			}
			if id.VolumeSerialNumber != want.volume || id.FileID != want.id {
				return errors.New("the name no longer holds the directory this update made")
			}
			return nil
		})
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

// sync flushes the directory, through a second handle on the same object that has write access.
func (directory *integrationDirectory) sync() error {
	handle, _, err := winsec.OpenAt(directory.handle(), "", windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN, windows.FILE_LIST_DIRECTORY|windows.FILE_WRITE_DATA, integrationShareWrite)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.FlushFileBuffers(handle)
}

const (
	integrationStatAccess = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	integrationShareAll   = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	integrationShareWrite = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
)

// integrationOpenFailure words what the kernel's refusals to open a child mean here.
func integrationOpenFailure(err error) error {
	switch {
	case errors.Is(err, winsec.ErrReparse), errors.Is(err, windows.ERROR_CANT_RESOLVE_FILENAME):
		// The second is what the kernel answers to a create under a held directory that has become a junction.
		return errIntegrationReparse
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return errIntegrationBusy
	}
	return err
}

// integrationOpenDirectory opens a directory by its path without following a reparse point and refuses any reparse
// point. Only the drive root and the profile probe are opened this way; everything below the root is relative. The
// kernel ignores the sharing mode of a handle that only reads attributes or the security descriptor, so a pin asks for
// list access: the missing delete sharing is what stops a rename.
func integrationOpenDirectory(path string, access, share uint32) (*os.File, integrationIdentity, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, integrationIdentity{}, err
	}
	handle, err := windows.CreateFile(name, access|integrationStatAccess, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, integrationIdentity{}, integrationOpenFailure(err)
	}
	file := os.NewFile(uintptr(handle), path)
	var data windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &data); err == nil && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = errIntegrationReparse
	}
	var identity integrationIdentity
	if err == nil {
		identity, err = integrationInspect(file)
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
	if len(path)+integrationChildBudget >= windows.MAX_PATH {
		return "", nil, fmt.Errorf("Instruction paths must be shorter than %d characters", windows.MAX_PATH-integrationChildBudget)
	}
	parts := strings.Split(path[3:], `\`)
	for _, part := range parts {
		if !integrationNameSafe(part) {
			return "", nil, fmt.Errorf("Instruction path component %q is not a plain file or directory name", part)
		}
	}
	return volume, parts, nil
}

// integrationParent walks the path for reading, and with create makes the missing directories (the Unix signature).
func integrationParent(path string, create bool) (*integrationDirectory, error) {
	return integrationWalk(path, create, integrationHooks{})
}

// integrationWalk walks the path from the drive root, pinning each directory, and returns the one that holds the file.
// Every directory below the root is opened or created relative to its parent's handle. The trust anchor is the user's
// profile directory (a known folder, never an environment variable) when the path is under it, or else the path's first
// directory owned by the current user. Each directory must satisfy integrationDirectorySafe, strictly from the anchor
// down. With create, missing directories below the anchor are made owner-only, and any made here are deleted again, by
// handle, when the walk refuses. hooks.created runs after each directory is made, before it is checked, and hooks.settled
// once it is checked, before the next is opened (test seams).
func integrationWalk(path string, create bool, hooks integrationHooks) (*integrationDirectory, error) {
	volume, parts, err := integrationPathParts(path)
	if err != nil {
		return nil, err
	}
	parts = parts[:len(parts)-1]
	home, err := homeDirectory()
	if err != nil {
		return nil, err
	}
	probe, homeIdentity, err := integrationOpenDirectory(home, 0, integrationShareAll)
	if err != nil {
		return nil, fmt.Errorf("Cannot inspect the home directory: %w", err)
	}
	_ = probe.Close()
	parent := &integrationDirectory{path: volume + `\` + strings.Join(parts, `\`)}
	fail := func(err error) (*integrationDirectory, error) {
		if removeErr := parent.removeCreated(); removeErr != nil {
			err = fmt.Errorf("%w (and a directory it made could not be removed: %v)", err, removeErr)
		}
		_ = parent.Close()
		return nil, err
	}
	// A textual prefix only picks the rule: a path that reaches the profile another way meets no identical directory
	// and is refused below, and a profile spelled differently is just anchored by the second rule.
	underHome := len(parent.path) > len(home) && strings.EqualFold(parent.path[:len(home)], home) && parent.path[len(home)] == '\\'
	anchored := false
	var made bool
	// check records one pinned directory, which is already in the chain, and applies the rules to it.
	check := func(file *os.File, current string, final bool) error {
		identity, err := integrationInspect(file)
		if err != nil {
			return err
		}
		parent.identities[len(parent.identities)-1] = identity
		isHome := identity.volume == homeIdentity.volume && identity.id == homeIdentity.id
		anchored = anchored || isHome || (!underHome && identity.owned)
		if err := integrationDirectorySafe(identity, anchored, final); err != nil {
			return err
		}
		parent.identity = identity
		return nil
	}
	root, _, err := integrationOpenDirectory(volume+`\`, windows.FILE_LIST_DIRECTORY, integrationShareWrite)
	if err != nil {
		return nil, err
	}
	parent.chain, parent.made, parent.identities, parent.names = append(parent.chain, root), append(parent.made, false), append(parent.identities, integrationIdentity{}), append(parent.names, "")
	if err := check(root, volume+`\`, len(parts) == 0); err != nil {
		return fail(err)
	}
	current := volume + `\`
	for index, part := range parts {
		current = filepath.Join(current, part)
		var handle windows.Handle
		handle, made, err = winsec.OpenAt(parent.handle(), part, windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN, windows.FILE_LIST_DIRECTORY|integrationStatAccess, integrationShareWrite)
		if errors.Is(err, fs.ErrNotExist) && create && anchored {
			handle, made, err = winsec.OpenAt(parent.handle(), part, windows.FILE_DIRECTORY_FILE, windows.FILE_CREATE, windows.FILE_LIST_DIRECTORY|integrationStatAccess, integrationShareWrite)
			if errors.Is(err, fs.ErrExist) { // Another process made it first.
				handle, made, err = winsec.OpenAt(parent.handle(), part, windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN, windows.FILE_LIST_DIRECTORY|integrationStatAccess, integrationShareWrite)
			}
		}
		if err != nil {
			return fail(integrationOpenFailure(err))
		}
		file := os.NewFile(uintptr(handle), current)
		// What was made is recorded by its ID at once, before anything can refuse, so that it can be found again to remove.
		recorded := integrationIdentity{}
		if made {
			id, err := integrationFileID(handle)
			if err != nil {
				_ = file.Close()
				return fail(errors.New("Instructions must be on an NTFS or ReFS volume"))
			}
			recorded.volume, recorded.id = id.VolumeSerialNumber, id.FileID
		}
		parent.chain, parent.made, parent.identities, parent.names = append(parent.chain, file), append(parent.made, made), append(parent.identities, recorded), append(parent.names, part)
		if made && hooks.created != nil {
			hooks.created(current)
		}
		if err := parent.stillDirectory(); err != nil {
			return fail(err)
		}
		if err := check(file, current, index == len(parts)-1); err != nil {
			return fail(err)
		}
		if hooks.settled != nil {
			hooks.settled(current)
		}
	}
	return parent, nil
}

// integrationText refuses what is not UTF-8 text: a UTF-16 file (the PowerShell 5 redirection default), a binary file
// or an ANSI file would be corrupted by the UTF-8 section, and Go would read a UTF-16 file as unmarked.
func integrationText(data []byte) error {
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return errIntegrationText
	}
	return nil
}

func integrationRead(parent *integrationDirectory, name string) ([]byte, *integrationIdentity, error) {
	handle, _, err := winsec.OpenAt(parent.handle(), name, 0, windows.FILE_OPEN, windows.FILE_GENERIC_READ, integrationShareAll)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, integrationOpenFailure(err)
	}
	source := os.NewFile(uintptr(handle), name)
	defer source.Close()
	before, err := integrationInspect(source)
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
	after, err := integrationInspect(source)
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
	if err := parent.stillDirectory(); err != nil {
		return err
	}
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
	if reopened.identity.volume != parent.identity.volume || reopened.identity.id != parent.identity.id {
		return errors.New("Instructions directory changed concurrently; no replacement was made")
	}
	return nil
}

// integrationPrivateWrite creates a new owner-only file in the directory, which fails if the name exists, even as a
// link, writes and flushes it, and returns it still open with the access to delete it and rewrite its access list.
func integrationPrivateWrite(parent *integrationDirectory, name string, data []byte) (*os.File, error) {
	handle, _, err := winsec.OpenAt(parent.handle(), name, 0, windows.FILE_CREATE, windows.FILE_GENERIC_WRITE|windows.DELETE|windows.WRITE_DAC|integrationStatAccess, integrationShareAll)
	if err != nil {
		return nil, integrationOpenFailure(err)
	}
	file := os.NewFile(uintptr(handle), name)
	if _, err := file.Write(data); err != nil {
		_ = winsec.DeleteHandle(handle)
		_ = file.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = winsec.DeleteHandle(handle)
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// integrationApplyAccess gives the new file the owner's access list of the file it replaces, through the new file's own
// handle, the counterpart of the Unix mode copy before the rename: a file shared on purpose stays shared, and one made
// private stays private. The list was read through the handle that was verified, and the new file is private until it
// is applied. Entries the original inherited are derived again from the directory, as for any file saved there.
func integrationApplyAccess(file *os.File, access string) error {
	descriptor, err := windows.SecurityDescriptorFromString(access)
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	var flags windows.SECURITY_INFORMATION = windows.DACL_SECURITY_INFORMATION | windows.SECURITY_INFORMATION(windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags = windows.DACL_SECURITY_INFORMATION | windows.SECURITY_INFORMATION(windows.PROTECTED_DACL_SECURITY_INFORMATION)
	}
	defer runtime.KeepAlive(descriptor)
	return windows.SetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil)
}

// Hooks belong to the operation, so concurrency tests need no global mutable state. write creates a file in the
// directory and returns it open. The others are seams for a test, named for the moment they run: checked is after the
// first comparison with the file, and replaced after the replacement, once the new file's handle is closed.
type integrationHooks struct {
	write      func(*integrationDirectory, string, []byte) (*os.File, error)
	created    func(string) // the walk made a directory, before it is checked
	settled    func(string) // the walk checked a directory, before it opens the next
	pinned     func()       // the walk is done, before the directory is checked again
	beforeLock func()       // the directory was checked again, before the lock is opened
	locked     func()       // the lock is open, before the directory is checked again
	checked    func()
	replaced   func()
}

func IntegrationChange(runner, action string) error {
	return integrationChange(runner, action, integrationHooks{write: integrationPrivateWrite})
}

func integrationChange(runner, action string, hooks integrationHooks) (result error) {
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
	parent, err := integrationWalk(path, action == "install", hooks)
	if err != nil {
		return err
	}
	defer parent.Close()
	// What a refusal must undo, by handle: the lock file and the temporary if this call made them, and the directories the
	// walk made. Deleting works through the handles already held, so nothing is looked up by name.
	var lock, file *os.File
	freshLock, replaced := false, false
	defer func() {
		if result != nil && !replaced {
			// Each handle is closed right after it deletes its file: the name stays in its directory, delete-pending,
			// until the handle closes, and the directories made here can only go once they are empty.
			if file != nil {
				if err := winsec.DeleteHandle(windows.Handle(file.Fd())); err != nil {
					result = fmt.Errorf("%w (and its temporary file could not be removed: %v)", result, err)
				}
				_ = file.Close()
				file = nil
			}
			if lock != nil && freshLock {
				if err := winsec.DeleteHandle(windows.Handle(lock.Fd())); err != nil {
					result = fmt.Errorf("%w (and the lock file it made could not be removed: %v)", result, err)
				}
				_ = lock.Close()
			}
			if err := parent.removeCreated(); err != nil {
				result = fmt.Errorf("%w (and a directory it made could not be removed: %v)", result, err)
			}
		}
		if file != nil {
			_ = file.Close()
		}
		if lock != nil {
			_ = lock.Close()
		}
	}()
	if hooks.pinned != nil {
		hooks.pinned()
	}
	if err := parent.stillDirectory(); err != nil {
		return err
	}
	if hooks.beforeLock != nil {
		hooks.beforeLock()
	}
	// The lock is held without delete sharing, so once it exists nobody can empty the directory under it.
	handle, made, err := winsec.OpenAt(parent.handle(), ".agent-job-queue.lock", 0, windows.FILE_OPEN_IF, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE|integrationStatAccess, integrationShareWrite)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return errors.New("Unsafe agent integration lock")
	}
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, winsec.ErrDeletePending) {
		return errors.New("Another agent integration update is running; try again when it finishes")
	}
	if err != nil {
		return integrationOpenFailure(err)
	}
	lock, freshLock = os.NewFile(uintptr(handle), "agent integration lock"), made
	if hooks.locked != nil {
		hooks.locked()
	}
	if err := parent.stillDirectory(); err != nil {
		return err
	}
	held, err := integrationInspect(lock)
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
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	if hooks.checked != nil {
		hooks.checked()
	}
	if before != nil {
		backup, err := hooks.write(parent, filepath.Base(path)+".agent-job-queue-backup-"+token, data)
		if err != nil {
			return err
		}
		if err := backup.Close(); err != nil {
			return err
		}
		if err := parent.sync(); err != nil {
			return err
		}
	}
	if file, err = hooks.write(parent, temporary, replacement); err != nil {
		return err
	}
	if before != nil {
		if err := integrationApplyAccess(file, before.access); err != nil {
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
	if err := winsec.ReplaceAt(windows.Handle(file.Fd()), parent.handle(), filepath.Base(path)); err != nil {
		return err
	}
	replaced = true
	if err := file.Close(); err != nil {
		return err
	}
	if hooks.replaced != nil {
		hooks.replaced()
	}
	return parent.sync()
}
