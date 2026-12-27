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
	trustedOwner       bool // the owner is the current user, SYSTEM, Administrators or TrustedInstaller
	writable           bool // winsec's reading: another principal may change it (the Unix group/world-writable bits)
	foreignWrite       bool // the access list gives another principal a write, add, delete or rewrite-access right here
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

// integrationWriteRights are the rights that let a principal change what a directory holds or the directory itself.
const integrationWriteRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | 0x40 /* FILE_DELETE_CHILD */ | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

// integrationTrustedSID is the current user and the accounts that already control every file here: SYSTEM,
// Administrators and TrustedInstaller. CREATOR OWNER names whoever owns what inherits it.
func integrationTrustedSID(sid *windows.SID, me *windows.SID) bool {
	return sid != nil && (sid.Equals(me) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.IsWellKnown(windows.WinCreatorOwnerSid) || sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
}

// integrationForeignWrite reports whether an access list gives a write-class right to anyone but the trusted accounts.
// Inherit-only entries do not apply to the object, a deny entry is not counted, and an entry of a kind it does not
// read counts as a grant, so the answer fails closed.
func integrationForeignWrite(dacl *windows.ACL, me *windows.SID) (bool, error) {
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
		if sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)); !integrationTrustedSID(sid, me) && uint32(ace.Mask)&integrationWriteRights != 0 {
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
		return integrationIdentity{}, fmt.Errorf("file identity: %w", err)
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
	foreign, err := integrationForeignWrite(dacl, me)
	if err != nil {
		return integrationIdentity{}, err
	}
	return integrationIdentity{
		regular: info.Mode().IsRegular(), directory: info.IsDir(), owned: inspected.Owned, trustedOwner: integrationTrustedSID(owner, me),
		writable: info.Mode().Perm()&0o022 != 0, foreignWrite: foreign, links: inspected.Links, size: info.Size(),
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
// nobody else can write it; here a parent below the trust anchor may be owned by the current user, SYSTEM,
// Administrators or TrustedInstaller when its access list gives no other principal a write, add, delete or
// rewrite-access right. The directory that holds the file must be owned by the current user and not changeable by
// others. Directories above the anchor are only required to be directories, because the drive root grants
// Authenticated Users the right to add folders by default.
func integrationDirectorySafe(directory integrationIdentity, strict, final bool) error {
	if !directory.directory || (strict && !final && !directory.trustedOwner) {
		return errors.New("Instructions have a non-owned or non-directory parent")
	}
	if strict && !final && directory.foreignWrite {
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

// integrationDirectory is the pinned directory that holds the instructions, with every directory above it. Each
// handle has list access and does not share delete, so no directory of the path can be renamed or replaced while the
// value is open. It shares write, because the rename of a file into the directory opens it for writing and a handle
// that withheld that would refuse our own replacement. The files in it are opened by their full path, not relative to
// the handle; see ADR 0015.
type integrationDirectory struct {
	path       string
	chain      []*os.File
	identities []integrationIdentity
	identity   integrationIdentity // of the last directory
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

// stillDirectory says the pinned directory is not a reparse point. Another handle may write to it, so an empty
// directory can be turned into a junction after it was checked; the handle answers for the object it holds.
func (directory *integrationDirectory) stillDirectory() error {
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(directory.chain[len(directory.chain)-1].Fd()), &data); err != nil {
		return err
	}
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errIntegrationReparse
	}
	return nil
}

const (
	integrationStatAccess = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	integrationShareAll   = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
)

// integrationOpenDirectory opens a directory without following a reparse point and refuses any reparse point. The
// kernel ignores the sharing mode of a handle that only reads attributes or the security descriptor, so a pin asks for
// list access: the missing delete sharing is what stops a rename.
func integrationOpenDirectory(path string, access, share uint32) (*os.File, integrationIdentity, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, integrationIdentity{}, err
	}
	handle, err := windows.CreateFile(name, access|integrationStatAccess, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, integrationIdentity{}, errIntegrationBusy
		}
		return nil, integrationIdentity{}, err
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

// integrationParent walks the path from the drive root, pinning each directory, and returns the one that holds the
// file. The trust anchor is the user's profile directory (a known folder, never
// an environment variable) when the path is under it, or else the path's first directory owned by the current user.
// From the anchor down every directory must satisfy integrationDirectorySafe; above it each must still be a real
// directory. With create, missing directories below the anchor are made owner-only, and any made here are removed
// again when the walk refuses.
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
	probe, homeIdentity, err := integrationOpenDirectory(home, 0, integrationShareAll)
	if err != nil {
		return nil, fmt.Errorf("Cannot inspect the home directory: %w", err)
	}
	_ = probe.Close()
	parent := &integrationDirectory{path: volume + `\` + strings.Join(parts, `\`)}
	var created []string
	fail := func(err error) (*integrationDirectory, error) {
		_ = parent.Close()
		for index := len(created) - 1; index >= 0; index-- {
			_ = os.Remove(created[index]) // Only a directory made here, and only while empty.
		}
		return nil, err
	}
	// A textual prefix only picks the rule: a path that reaches the profile another way meets no identical directory
	// and is refused below, and a profile spelled differently is just anchored by the second rule.
	underHome := len(parent.path) > len(home) && strings.EqualFold(parent.path[:len(home)], home) && parent.path[len(home)] == '\\'
	current, anchored := volume+`\`, false
	for index := -1; index < len(parts); index++ {
		if index >= 0 {
			current = filepath.Join(current, parts[index])
		}
		final := index == len(parts)-1
		const access, share = windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
		file, identity, openErr := integrationOpenDirectory(current, access, share)
		if errors.Is(openErr, fs.ErrNotExist) && create && anchored {
			if err := winsec.CreateDirectory(current); err != nil && !errors.Is(err, fs.ErrExist) {
				return fail(err)
			} else if err == nil {
				created = append(created, current)
			}
			file, identity, openErr = integrationOpenDirectory(current, access, share)
		}
		if openErr != nil {
			return fail(openErr)
		}
		parent.chain = append(parent.chain, file)
		parent.identities = append(parent.identities, identity)
		isHome := identity.volume == homeIdentity.volume && identity.id == homeIdentity.id
		anchored = anchored || isHome || (!underHome && identity.owned)
		if err := integrationDirectorySafe(identity, anchored, final); err != nil {
			return fail(err)
		}
		parent.identity = identity
	}
	return parent, nil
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
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return errors.New("Instructions are in use by another program; try again when it finishes")
	}
	return err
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
	path := filepath.Join(parent.path, name)
	source, err := openPrivate(path, openReadNoFollow)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, integrationOpenError(path, err)
	}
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

// integrationPrivateWrite creates a new owner-only file, which fails if the name exists, even as a link, writes and
// flushes it, and returns it still open with the access to delete it and rewrite its access list.
func integrationPrivateWrite(parent *integrationDirectory, name string, data []byte) (*os.File, error) {
	path := filepath.Join(parent.path, name)
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	attributes, err := winsec.PrivateAttributes("FA")
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(pointer, windows.GENERIC_WRITE|windows.DELETE|windows.WRITE_DAC|integrationStatAccess, integrationShareAll, attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), path)
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// integrationApplyAccess gives the new file the owner's access list of the file it replaces, through the new file's own
// handle, the counterpart of the Unix mode copy before the rename: a file shared on purpose stays shared, and one made
// private stays private. The list was read through the handle that was verified, and the new file is private until it
// is applied.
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
// directory and returns it open; pinned runs once the directory is pinned and replaced after the replacement, once the
// new file's handle is closed.
type integrationHooks struct {
	write    func(*integrationDirectory, string, []byte) (*os.File, error)
	pinned   func() // after the walk, before anything is created
	replaced func()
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
	if hooks.pinned != nil {
		hooks.pinned()
	}
	lockPath := filepath.Join(parent.path, ".agent-job-queue.lock")
	_, statErr := lstat(lockPath)
	fresh := errors.Is(statErr, fs.ErrNotExist)
	lock, err := openPrivate(lockPath, openLockFile)
	if err != nil {
		return err
	}
	defer lock.Close()
	// A directory turned into a junction after it was checked would have taken the lock file into the link's target.
	if err := parent.stillDirectory(); err != nil {
		if fresh {
			_ = lock.Close()
			_ = os.Remove(lockPath)
		}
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
	temporary := filepath.Join(parent.path, ".agent-job-queue-"+token+".tmp")
	defer os.Remove(temporary)
	if err := integrationSameFile(parent, path, data, before); err != nil {
		return err
	}
	if before != nil {
		backup, err := hooks.write(parent, filepath.Base(path)+".agent-job-queue-backup-"+token, data)
		if err != nil {
			return err
		}
		if err := backup.Close(); err != nil {
			return err
		}
		if err := syncDirectory(parent.path); err != nil {
			return err
		}
	}
	file, err := hooks.write(parent, filepath.Base(temporary), replacement)
	if err != nil {
		return err
	}
	defer file.Close()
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
	if err := winsec.ReplaceHandle(windows.Handle(file.Fd()), temporary, path); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if hooks.replaced != nil {
		hooks.replaced()
	}
	return syncDirectory(parent.path)
}
