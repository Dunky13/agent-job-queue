//go:build windows

package winsec

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func dacl(t *testing.T, sddl string) *windows.ACL {
	t.Helper()
	me, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P" + sddl + "(A;;FA;;;" + me.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	return acl
}

func TestPermissionsOfOtherPrincipals(t *testing.T) {
	me, _ := CurrentSID()
	for name, test := range map[string]struct {
		sddl string
		want fs.FileMode
	}{
		"only the owner":                         {"", 0o600},
		"deny ACE is ignored":                    {"(D;;FA;;;WD)", 0o600},
		"read attributes only":                   {"(A;;0x80;;;WD)", 0o600},
		"everyone reads":                         {"(A;;FR;;;WD)", 0o644},
		"everyone writes":                        {"(A;;FW;;;WD)", 0o666},
		"delete child only":                      {"(A;;0x40;;;WD)", 0o666},
		"write attributes only":                  {"(A;;0x100;;;WD)", 0o666},
		"write extended attributes":              {"(A;;0x10;;;WD)", 0o666},
		"administrators write":                   {"(A;;FA;;;BA)", 0o644},
		"system full":                            {"(A;;FA;;;SY)", 0o644},
		"inherit only ACE is ignored for a file": {"(A;OICIIO;FA;;;WD)", 0o600},
		"object ACE fails closed":                {"(OA;;CC;bf967aba-0de6-11d0-a285-00aa00304900;;WD)", 0o677},
	} {
		got, _ := permissions(dacl(t, test.sddl), me, false, true)
		if got != test.want {
			t.Errorf("%s: mode %o, want %o", name, got, test.want)
		}
	}
	// A directory's inherit-only ACE still reaches every file created inside it.
	for name, test := range map[string]struct {
		sddl string
		want fs.FileMode
	}{
		"inherit only ACE counts for a directory": {"(A;OICIIO;FA;;;WD)", 0o777},
		"inheritable read counts as read":         {"(A;OICI;FR;;;WD)", 0o744},
		"container inherit counts":                {"(A;CIIO;FW;;;WD)", 0o766},
		"inheritable administrators stay readers": {"(A;OICI;FA;;;BA)", 0o744},
		"creator owner is the owner":              {"(A;OICIIO;FA;;;CO)", 0o700},
	} {
		if got, _ := permissions(dacl(t, test.sddl), me, true, true); got != test.want {
			t.Errorf("%s: mode %o, want %o", name, got, test.want)
		}
	}
	if got, _ := permissions(nil, me, false, true); got != 0o677 {
		t.Errorf("null DACL: mode %o, want 677", got)
	}
	if got, _ := permissions(nil, me, true, false); got != 0o777 {
		t.Errorf("missing DACL on a directory: mode %o, want 777", got)
	}
}

// changeTime is the directory's change time, which moves whenever its security descriptor does.
func changeTime(t *testing.T, path string) int64 {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	var basic struct {
		Creation, Access, Write, Change int64
		Attributes                      uint32
		_                               uint32
	}
	if err = windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		t.Fatal(err)
	}
	return basic.Change
}

func setDACL(t *testing.T, path, sddl string, protected bool) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	flags := uint32(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if protected {
		flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.SECURITY_INFORMATION(flags), nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProtectDirectoryRewritesOnlyWhatIsNotPrivate(t *testing.T) {
	me, _ := CurrentSID()
	directory := t.TempDir()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	info, err := Lstat(directory)
	if err != nil {
		t.Fatal(err)
	}
	if inspected := info.(*Info); !inspected.Inherits || !inspected.Protected || inspected.mode.Perm() != 0o700 {
		t.Fatalf("protected directory: %+v", inspected)
	}
	before := changeTime(t, directory)
	if err = ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if changeTime(t, directory) != before {
		t.Fatal("a private, protected, inheriting directory must not be rewritten")
	}
	// An inherit-only foreign ACE hands Everyone full control of new children, so it must be replaced.
	setDACL(t, directory, "D:P(A;OICI;FA;;;"+me.String()+")(A;OICIIO;FA;;;WD)", true)
	if info, err = Lstat(directory); err != nil || info.Mode().Perm()&0o077 == 0 {
		t.Fatalf("a foreign inheritable ACE must show as wide: %v %v", info, err)
	}
	if err = ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if info, err = Lstat(directory); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory is still wide after protecting it: %v %v", info, err)
	}
	child := directory + `\child`
	if err = os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err = Lstat(child); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("a child must inherit the owner-only DACL: %v %v", info, err)
	}
	// An unprotected DACL takes ACEs from its parent, so it is rewritten even when it looks private.
	setDACL(t, directory, "D:(A;OICI;FA;;;"+me.String()+")", false)
	if err = ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if info, err = Lstat(directory); err != nil || !info.(*Info).Protected {
		t.Fatalf("directory must be protected: %v %v", info, err)
	}
}

func TestProtectDirectoryRefusesLinks(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	before := changeTime(t, target)
	if err := ProtectDirectory(junction); err == nil {
		t.Fatal("a junction must not be protected through its target")
	}
	if changeTime(t, target) != before {
		t.Fatal("the junction target was rewritten")
	}
}

func TestReplaceWhileReaderHoldsTarget(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(target, windows.GENERIC_READ, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	next := filepath.Join(directory, "next")
	if err = os.WriteFile(next, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = Replace(next, target); err != nil {
		t.Fatalf("replacing a file a reader holds open: %v", err)
	}
	if err = SyncDirectory(directory); err != nil {
		t.Fatalf("flushing the directory: %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("target after replace: %q %v", data, err)
	}
	old := make([]byte, 3)
	if _, err = reader.Read(old); err != nil || string(old) != "old" {
		t.Fatalf("the reader must keep the old file: %q %v", old, err)
	}
}

// A scanner that has just opened the new file without FILE_SHARE_DELETE blocks the open for DELETE;
// Replace waits it out. The holder closes on Replace's first pause, so no real time passes.
func TestReplaceWaitsOutAHolderOfTheSource(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	next := filepath.Join(directory, "next")
	if err := os.WriteFile(next, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(next)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	waited := 0
	release := func() {
		if waited++; waited == 1 {
			_ = windows.CloseHandle(holder)
		}
	}
	defer func() {
		if waited == 0 {
			_ = windows.CloseHandle(holder)
		}
	}()
	old := pause
	pause = release
	defer func() { pause = old }()
	if err = Replace(next, target); err != nil {
		t.Fatalf("replacing a file a scanner holds without FILE_SHARE_DELETE: %v", err)
	}
	if waited != 1 {
		t.Fatalf("Replace waited %d times, want once", waited)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("target after replace: %q %v", data, err)
	}
}

func TestSQLitePath(t *testing.T) {
	for path, want := range map[string]string{`C:\state\queue.sqlite3`: "/C:/state/queue.sqlite3", `C:\a\..\queue.sqlite3`: "/C:/queue.sqlite3"} {
		if got, err := SQLitePath(path); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", path, got, err, want)
		}
	}
	relative, err := SQLitePath(`queue.sqlite3`)
	if err != nil || len(relative) < 4 || relative[0] != '/' || relative[2] != ':' {
		t.Errorf("a relative path must become absolute with a drive letter: %q %v", relative, err)
	}
	for _, path := range []string{`\\server\share\queue.sqlite3`, `\\?\C:\state\queue.sqlite3`, `\\.\C:\state\queue.sqlite3`} {
		if got, err := SQLitePath(path); err == nil {
			t.Errorf("%s must be refused, got %q", path, got)
		}
	}
}

func TestDeletePendingFileReadsAsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// Force the legacy deletion: the holder asks for DELETE and sets the disposition itself, so the
	// file stays on disk, marked, until the holder closes it. (os.Remove may use POSIX delete instead.)
	holder, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(holder)
	disposition := struct{ DeleteFile uint32 }{1}
	if err = windows.SetFileInformationByHandle(holder, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&disposition)), uint32(unsafe.Sizeof(disposition))); err != nil {
		t.Fatal(err)
	}
	// Precondition: Win32 itself reports the pending file as access denied, not as missing.
	raw, rawErr := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if rawErr == nil {
		windows.CloseHandle(raw)
	}
	if !errors.Is(rawErr, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("a delete-pending file must open with access denied, got %v", rawErr)
	}
	if _, err = Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a delete-pending file must read as missing, got %v", err)
	}
	if _, err = Open(path, windows.GENERIC_READ, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening a delete-pending file must read as missing, got %v", err)
	}
}

func TestUnreadableFileStaysDenied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// An empty DACL grants nothing. The owner keeps READ_CONTROL, so this runs as the owner and
	// checks that a plain denial is never mistaken for a pending deletion.
	setDACL(t, path, "D:P", true)
	if _, err := Open(path, windows.GENERIC_READ, false); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a denied file must stay denied, not read as missing: %v", err)
	}
	if _, err := Lstat(path); errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a denied file must not read as missing when inspected: %v", err)
	}
}

func TestLegacyRenameFallbackMapping(t *testing.T) {
	for err, want := range map[error]bool{
		windows.ERROR_INVALID_PARAMETER: true,
		windows.ERROR_NOT_SUPPORTED:     true,
		windows.ERROR_ACCESS_DENIED:     false,
		windows.ERROR_SHARING_VIOLATION: false,
		windows.ERROR_FILE_NOT_FOUND:    false,
		nil:                             false,
	} {
		if got := needsLegacyRename(err); got != want {
			t.Errorf("needsLegacyRename(%v) = %v, want %v", err, got, want)
		}
	}
}

func TestLegacyReplaceReplacesAnUnheldTarget(t *testing.T) {
	directory := t.TempDir()
	target, next := filepath.Join(directory, "target"), filepath.Join(directory, "next")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(next, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := legacyReplace(next, target); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("target after the legacy replace: %q %v", data, err)
	}
}

func TestProtectDirectoryMakesExistingDescendantsOwnerOnly(t *testing.T) {
	me, _ := CurrentSID()
	directory := t.TempDir()
	// Everyone gets inheritable full control, so everything created below inherits it.
	setDACL(t, directory, "D:P(A;OICI;FA;;;"+me.String()+")(A;OICI;FA;;;WD)", true)
	file := filepath.Join(directory, "file")
	subdirectory := filepath.Join(directory, "sub")
	nested := filepath.Join(subdirectory, "nested")
	if err := os.WriteFile(file, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(subdirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, subdirectory, nested} {
		if info, err := Lstat(path); err != nil || info.Mode().Perm()&0o077 == 0 {
			t.Fatalf("%s must start out readable by others: %v %v", path, info, err)
		}
	}
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{directory: 0o700, file: 0o600, subdirectory: 0o700, nested: 0o600} {
		info, err := Lstat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s is not owner-only after protecting: %v %v", path, info, err)
		}
	}
	// The protected subdirectory keeps passing the owner-only DACL to what is created later.
	later := filepath.Join(subdirectory, "later")
	if err := os.WriteFile(later, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := Lstat(later); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("a file created later must inherit owner-only: %v %v", info, err)
	}
	newDirectory := filepath.Join(directory, "newdir")
	if err := os.Mkdir(newDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(newDirectory, "inside")
	if err := os.WriteFile(newFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{newDirectory: 0o700, newFile: 0o600} {
		if info, err := Lstat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s created after protecting must inherit owner-only: %v %v", path, info, err)
		}
	}
}

func TestProtectDirectoryRefusesALinkInsideTheTree(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	directory := filepath.Join(root, "state")
	for _, path := range []string{outside, directory} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(directory, "link"), outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	before := changeTime(t, outside)
	if err := ProtectDirectory(directory); !errors.Is(err, errReparse) {
		t.Fatalf("a junction inside the tree must be refused as a reparse point, got %v", err)
	}
	if changeTime(t, outside) != before {
		t.Fatal("the junction target was rewritten")
	}
	// A refusal leaves the root owner-only but not yet inheriting, so the next call retries.
	info, err := Lstat(directory)
	if err != nil || info.(*Info).Inherits || info.Mode().Perm() != 0o700 {
		t.Fatalf("a refused walk must leave the root owner-only and not inheriting: %v %v", info, err)
	}
}

func wideDACL(t *testing.T, path string) {
	t.Helper()
	me, _ := CurrentSID()
	// Explicit and protected, so it never takes ACEs from the parent and only a walk can fix it.
	setDACL(t, path, "D:P(A;;FA;;;WD)(A;;FA;;;"+me.String()+")", true)
	if info, err := Lstat(path); err != nil || info.Mode().Perm()&0o077 == 0 {
		t.Fatalf("%s must be wide: %v %v", path, info, err)
	}
}

func TestProtectDirectoryRetriesAfterAPartialFailure(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	directory := filepath.Join(root, "state")
	for _, path := range []string{outside, directory, filepath.Join(directory, "sub")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file, nested := filepath.Join(directory, "a"), filepath.Join(directory, "sub", "b")
	for _, path := range []string{file, nested} {
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		wideDACL(t, path)
	}
	junction := filepath.Join(directory, "link")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := ProtectDirectory(directory); !errors.Is(err, errReparse) {
			t.Fatalf("attempt %d: the walk must still refuse the junction, not skip as already protected", attempt)
		}
	}
	if err := os.Remove(junction); err != nil {
		t.Fatal(err)
	}
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{directory: 0o700, file: 0o600, filepath.Join(directory, "sub"): 0o700, nested: 0o600} {
		if info, err := Lstat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s is not owner-only after the retry: %v %v", path, info, err)
		}
	}
	if info, err := Lstat(directory); err != nil || !info.(*Info).Inherits {
		t.Fatalf("a finished walk must leave the root inheriting: %v %v", info, err)
	}
}

func TestProtectDirectoryHandlesSocketsInTheTree(t *testing.T) {
	root, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err = os.Mkdir(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "run", "s.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	listener.Close() // The socket file outlives its listener, as the daemon's does.
	wideDACL(t, socket)
	if err = ProtectDirectory(root); err != nil {
		t.Fatalf("a socket file in the tree must be protected like a file: %v", err)
	}
	if info, err := Lstat(socket); err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("the socket must stay a socket and become owner-only: %v %v", info, err)
	}
}

func TestProtectDirectoryRefusesAHardLinkedFile(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "state")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(directory, "linked")); err != nil {
		t.Fatal(err)
	}
	before := daclText(t, outside)
	if err := ProtectDirectory(directory); !errors.Is(err, errHardLinked) {
		t.Fatalf("a file with a second link must be refused, not rewritten for the other name, got %v", err)
	}
	if after := daclText(t, outside); after != before {
		t.Fatalf("the hard link's other name, outside the tree, was rewritten:\nbefore %s\nafter  %s", before, after)
	}
}

func TestProtectDirectoryFixesChildrenWithAnExplicitDACL(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "child")
	if err := os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wideDACL(t, child)
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if info, err := Lstat(child); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("a child with its own wide DACL is only fixed by the walk: %v %v", info, err)
	}
}

func TestProtectDirectorySkipLeavesDescendantsAlone(t *testing.T) {
	directory := t.TempDir()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(directory, "child")
	if err := os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wideDACL(t, child)
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if info, err := Lstat(child); err != nil || info.Mode().Perm()&0o077 == 0 {
		t.Fatalf("the skip path must not walk the tree: %v %v", info, err)
	}
}

// enablePrivilege turns on a privilege the elevated hosted runner token holds disabled, and turns
// it off again when the test ends. The thread is locked so GetLastError belongs to this call.
func enablePrivilege(t *testing.T, name string) bool {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &luid); err != nil {
		t.Logf("looking up %s: %v", name, err)
		return false
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		t.Logf("opening the token: %v", err)
		return false
	}
	adjust := func(attributes uint32) error {
		privileges := windows.Tokenprivileges{PrivilegeCount: 1}
		privileges.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: attributes}
		if err := windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil); err != nil {
			return err
		}
		// The call succeeds even when the token does not hold the privilege.
		if last := windows.GetLastError(); last == windows.ERROR_NOT_ALL_ASSIGNED {
			return last
		}
		return nil
	}
	if err := adjust(windows.SE_PRIVILEGE_ENABLED); err != nil {
		token.Close()
		t.Logf("enabling %s: %v", name, err)
		return false
	}
	t.Cleanup(func() {
		_ = adjust(0)
		token.Close()
	})
	return true
}

func daclText(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func TestProtectDirectoryRefusesForeignOwners(t *testing.T) {
	if !enablePrivilege(t, "SeRestorePrivilege") {
		t.Skip("this token cannot assign another owner, so a foreign-owned entry cannot be made")
	}
	system, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	child := filepath.Join(directory, "child")
	if err = os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Protected, so setting the root's DACL cannot touch it: any change is the walk's doing.
	setDACL(t, child, "D:P(A;;FA;;;S-1-5-18)", true)
	if err = windows.SetNamedSecurityInfo(child, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, system, nil, nil, nil); err != nil {
		t.Skipf("this token cannot assign another owner: %v", err)
	}
	before := daclText(t, child)
	if err = ProtectDirectory(directory); !errors.Is(err, errForeignOwner) {
		t.Fatalf("an entry owned by another principal must be refused, not rewritten, got %v", err)
	}
	if after := daclText(t, child); after != before {
		t.Fatalf("the foreign-owned entry's DACL was rewritten:\nbefore %s\nafter  %s", before, after)
	}
}

// An elevated administrator would otherwise own new test files as the Administrators group.
func init() {
	if err := PrivateDefaults(); err != nil {
		panic(err)
	}
}

func TestNameSurrogateTags(t *testing.T) {
	for tag, want := range map[uint32]bool{
		0xA000000C: true,  // IO_REPARSE_TAG_SYMLINK
		0xA0000003: true,  // IO_REPARSE_TAG_MOUNT_POINT
		0x80000023: false, // IO_REPARSE_TAG_AF_UNIX, a socket file
		0x80000017: false, // IO_REPARSE_TAG_WOF, a compressed file
		0x80000013: false, // IO_REPARSE_TAG_DEDUP
		0x9000001A: false, // IO_REPARSE_TAG_CLOUD, a placeholder
	} {
		if got := isNameSurrogate(tag); got != want {
			t.Errorf("isNameSurrogate(%#x) = %v, want %v", tag, got, want)
		}
	}
}

// hasAllowACE reports whether path's DACL has an allow ACE for sid, inherited or not.
func hasAllowACE(t *testing.T, path string, sid *windows.SID) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return false
	}
	for index := uint16(0); index < dacl.AceCount; index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(dacl, uint32(index), &ace); err != nil {
			t.Fatal(err)
		}
		const needed = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.DELETE
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) && uint32(ace.Mask)&needed == needed {
			return true
		}
	}
	return false
}

// Nothing propagates (SetSecurityInfo would strip an inheriting child's access, and rewrite a hard
// link's other name outside the tree), so a child the refused walk never reached keeps exactly the
// access it had, wide or not, until a later call walks the whole tree. The test inspects the DACL:
// reading z proves nothing, because the hosted runner token holds the backup privilege.
func TestProtectDirectoryRefusedWalkLeavesUnreachedChildrenUntouched(t *testing.T) {
	me, _ := CurrentSID()
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	directory := filepath.Join(root, "state")
	for _, path := range []string{outside, directory} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	setDACL(t, directory, "D:(A;OICI;FA;;;"+me.String()+")(A;OICI;FA;;;WD)", false)
	// "a" sorts first, so the walk meets the junction before it reaches z.
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(directory, "a"), outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	z := filepath.Join(directory, "z")
	if err := os.WriteFile(z, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := Lstat(z); err != nil || info.(*Info).Protected || !hasAllowACE(t, z, me) {
		t.Fatalf("z must take an allow ACE for the user from the root: %v %v", info, err)
	}
	outsideBefore, zBefore := daclText(t, outside), daclText(t, z)
	if err := ProtectDirectory(directory); !errors.Is(err, errReparse) {
		t.Fatalf("the walk must be refused at the junction, got %v", err)
	}
	t.Logf("z DACL after the refused walk: %s", daclText(t, z))
	if after := daclText(t, outside); after != outsideBefore {
		t.Fatalf("the junction target, outside the tree, was rewritten:\nbefore %s\nafter  %s", outsideBefore, after)
	}
	if after := daclText(t, z); after != zBefore || !hasAllowACE(t, z, me) {
		t.Fatalf("a refused walk changed a child it never reached:\nbefore %s\nafter  %s", zBefore, after)
	}
	// The root must not look finished, so the next call walks again.
	if err := ProtectDirectory(directory); !errors.Is(err, errReparse) {
		t.Fatalf("the retry must walk again, got %v", err)
	}
}

func TestProtectDirectoryToleratesAnEntryThatVanishes(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(directory, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		wideDACL(t, filepath.Join(directory, name))
	}
	// A daemon removes b after the walk listed it and before the walk opens it.
	beforeOpen = func(path string) {
		if filepath.Base(path) == "b" {
			os.Remove(path)
		}
	}
	defer func() { beforeOpen = nil }()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatalf("a vanished entry must not stop the walk: %v", err)
	}
	for _, name := range []string{"a", "c"} {
		if info, err := Lstat(filepath.Join(directory, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s must still be protected: %v %v", name, info, err)
		}
	}
}

func TestProtectDirectoryDoesNotBlockADaemonRemovingAFile(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "journal")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wideDACL(t, file)
	// While the walk holds the file, the daemon must still be able to remove it: delete sharing.
	handle, err := openForProtect(file, false)
	if err != nil {
		t.Fatal(err)
	}
	removed := os.Remove(file)
	windows.CloseHandle(handle)
	if removed != nil {
		t.Fatalf("a file held by the walk must still be removable: %v", removed)
	}
	held, err := openForProtect(directory, true)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)
	pinned, err := pinDirectory(held, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pinned)
	if err = os.Remove(directory); err == nil {
		t.Fatal("a directory held by the walk must be pinned against removal")
	}
}

// withoutPrivileges runs the rest of the test on a locked thread that impersonates the process
// token with every privilege disabled, which is what an unprivileged daemon has. The hosted
// runner's token enables the backup privilege, which would list and rewrite anything.
func withoutPrivileges(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
	var process windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &process); err != nil {
		runtime.UnlockOSThread()
		t.Fatalf("opening the process token: %v", err)
	}
	defer process.Close()
	var impersonation windows.Token
	if err := windows.DuplicateTokenEx(process, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation); err != nil {
		runtime.UnlockOSThread()
		t.Fatalf("duplicating the token: %v", err)
	}
	if err := windows.AdjustTokenPrivileges(impersonation, true, nil, 0, nil, nil); err != nil {
		impersonation.Close()
		runtime.UnlockOSThread()
		t.Fatalf("disabling every privilege: %v", err)
	}
	if err := windows.SetThreadToken(nil, impersonation); err != nil {
		impersonation.Close()
		runtime.UnlockOSThread()
		t.Fatalf("impersonating the unprivileged token: %v", err)
	}
	t.Cleanup(func() {
		_ = windows.RevertToSelf()
		impersonation.Close()
		runtime.UnlockOSThread()
	})
}

// A directory whose DACL denies its owner the right to list it must still be repaired by an
// unprivileged daemon: the walk asks only for READ_CONTROL and WRITE_DAC, which an owner keeps.
func TestProtectDirectoryRepairsADirectoryTheOwnerCannotList(t *testing.T) {
	me, _ := CurrentSID()
	directory := t.TempDir()
	locked := filepath.Join(directory, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	// Every right except FILE_LIST_DIRECTORY (0x1).
	setDACL(t, locked, "D:P(A;;0x1F01FE;;;"+me.String()+")", true)
	withoutPrivileges(t)
	if _, err := os.ReadDir(locked); err == nil {
		t.Fatal("the unprivileged thread must not be able to list the locked directory; the privilege drop did not work")
	}
	if err := ProtectDirectory(directory); err != nil {
		t.Fatalf("an unlistable directory the user owns must be repaired: %v", err)
	}
	if _, err := os.ReadDir(locked); err != nil {
		t.Fatalf("the repaired directory must be listable again: %v", err)
	}
}

func TestProtectDirectoryToleratesADirectoryThatVanishesBeforeItIsPinned(t *testing.T) {
	directory := t.TempDir()
	vanishing := filepath.Join(directory, "d")
	if err := os.Mkdir(vanishing, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(directory, "keep")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wideDACL(t, keep)
	beforePin = func(path string) {
		if path == vanishing {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { beforePin = nil }()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatalf("a directory removed between open and pin must not stop the walk: %v", err)
	}
	if info, err := Lstat(keep); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the rest of the tree must still be protected: %v %v", info, err)
	}
}

func TestProtectDirectoryRefusesARootSwappedForAJunction(t *testing.T) {
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	root := filepath.Join(parent, "state")
	for _, path := range []string{outside, root} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wideDACL(t, victim)
	before := daclText(t, victim)
	// Between the first open and the pin, the root is renamed away and a junction to outside
	// takes its name: listing by name would walk outside.
	beforePin = func(path string) {
		if path != root {
			return
		}
		if err := os.Rename(root, root+".moved"); err != nil {
			t.Error(err)
			return
		}
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", root, outside).CombinedOutput(); err != nil {
			t.Errorf("mklink /J: %v %s", err, output)
		}
	}
	defer func() { beforePin = nil }()
	if err := ProtectDirectory(root); !errors.Is(err, errChanged) {
		t.Fatalf("a root swapped for a junction must be refused as changed, got %v", err)
	}
	if after := daclText(t, victim); after != before {
		t.Fatalf("the walk followed the junction and rewrote an entry outside:\nbefore %s\nafter  %s", before, after)
	}
}

func TestProtectDirectorySkipsAnEntryWithAPendingDeletion(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(directory, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		wideDACL(t, filepath.Join(directory, name))
	}
	var holder windows.Handle
	// A daemon deleted b with the legacy disposition and still holds it open: it cannot be opened.
	beforeOpen = func(path string) {
		if filepath.Base(path) != "b" || holder != 0 {
			return
		}
		name, _ := windows.UTF16PtrFromString(path)
		var err error
		holder, err = windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Error(err)
			return
		}
		disposition := struct{ DeleteFile uint32 }{1}
		if err = windows.SetFileInformationByHandle(holder, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&disposition)), uint32(unsafe.Sizeof(disposition))); err != nil {
			t.Error(err)
		}
	}
	defer func() {
		beforeOpen = nil
		if holder != 0 {
			windows.CloseHandle(holder)
		}
	}()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatalf("an entry with a pending deletion must not stop the walk: %v", err)
	}
	for _, name := range []string{"a", "c"} {
		if info, err := Lstat(filepath.Join(directory, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s must still be protected: %v %v", name, info, err)
		}
	}
}
