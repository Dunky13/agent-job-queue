//go:build windows

package winsec

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func TestWindowsOpenAtNeverFollowsAndReplaceAtStaysInTheDirectory(t *testing.T) {
	root := t.TempDir()
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(directory)
	create := func(file string) *os.File {
		t.Helper()
		handle, created, err := OpenAt(directory, file, 0, windows.FILE_CREATE, windows.FILE_GENERIC_WRITE|windows.DELETE, shareAll)
		if err != nil || !created {
			t.Fatalf("create %s: created %v, %v", file, created, err)
		}
		return os.NewFile(uintptr(handle), file)
	}

	old := create("a.txt")
	if _, err := old.WriteString("old"); err != nil {
		t.Fatal(err)
	}
	old.Close()
	if _, _, err := OpenAt(directory, "a.txt", 0, windows.FILE_CREATE, windows.FILE_GENERIC_WRITE, shareAll); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("a second create = %v, want an existing file", err)
	}
	if handle, created, err := OpenAt(directory, "a.txt", 0, windows.FILE_OPEN, windows.FILE_GENERIC_READ, shareAll); err != nil || created {
		t.Fatalf("open: created %v, %v", created, err)
	} else {
		windows.CloseHandle(handle)
	}
	if _, _, err := OpenAt(directory, "missing.txt", 0, windows.FILE_OPEN, windows.FILE_GENERIC_READ, shareAll); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing file = %v", err)
	}
	for _, bad := range []string{`a\b`, "a/b", "a:b"} {
		if _, _, err := OpenAt(directory, bad, 0, windows.FILE_OPEN, windows.FILE_GENERIC_READ, shareAll); err == nil {
			t.Fatalf("%q was opened", bad)
		}
	}

	// A junction is opened as itself and refused, never followed.
	if err := os.Mkdir(filepath.Join(root, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "link"), filepath.Join(root, "real")).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, output)
	}
	if _, _, err := OpenAt(directory, "link", windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN, windows.FILE_LIST_DIRECTORY, shareAll); !errors.Is(err, ErrReparse) {
		t.Fatalf("a junction = %v, want ErrReparse", err)
	}

	// The replacement is resolved inside the directory and replaces the old file by handle.
	replacement := create("b.txt")
	if _, err := replacement.WriteString("new"); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceAt(windows.Handle(replacement.Fd()), directory, "a.txt"); err != nil {
		t.Fatal(err)
	}
	replacement.Close()
	if got, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(got) != "new" {
		t.Fatalf("a.txt = %q (%v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the replacement kept its name: %v", err)
	}
	if err := ReplaceAt(windows.Handle(0), directory, `x\y`); err == nil {
		t.Fatal("a name with a separator was accepted")
	}

	// Delete goes through the handle; the name is gone once the handle closes, and until then it is delete-pending.
	doomed := create("c.txt")
	if err := DeleteHandle(windows.Handle(doomed.Fd())); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenAt(directory, "c.txt", 0, windows.FILE_OPEN_IF, windows.FILE_GENERIC_READ, shareAll); !errors.Is(err, ErrDeletePending) {
		t.Fatalf("a name whose deletion is pending = %v, want ErrDeletePending", err)
	}
	doomed.Close()
	if _, err := os.Stat(filepath.Join(root, "c.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the deleted file is still named: %v", err)
	}
}

// junction turns an empty directory into a junction to target, through a second handle with write access.
func junction(t *testing.T, directory, target string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	substitute, printed := utf16.Encode([]rune(`\??\`+target)), utf16.Encode([]rune(target))
	buffer := make([]byte, 16+(len(substitute)+1)*2+(len(printed)+1)*2)
	binary.LittleEndian.PutUint32(buffer[0:], 0xA0000003) // IO_REPARSE_TAG_MOUNT_POINT
	binary.LittleEndian.PutUint16(buffer[4:], uint16(len(buffer)-8))
	binary.LittleEndian.PutUint16(buffer[10:], uint16(len(substitute)*2))
	binary.LittleEndian.PutUint16(buffer[12:], uint16((len(substitute)+1)*2))
	binary.LittleEndian.PutUint16(buffer[14:], uint16(len(printed)*2))
	for index, unit := range append(append(substitute, 0), append(printed, 0)...) {
		binary.LittleEndian.PutUint16(buffer[16+index*2:], unit)
	}
	var returned uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &buffer[0], uint32(len(buffer)), nil, 0, &returned, nil); err != nil {
		t.Fatalf("this account cannot turn a directory into a junction: %v", err)
	}
}

// The core claim of the handle-relative design, on the kernel: a child made under a held directory handle whose directory
// has since become a junction must never appear in the junction's target. The kernel may put it in the directory the handle
// holds or refuse; on the CI images (Windows Server 2022 and 2025) it refuses with ERROR_CANT_RESOLVE_FILENAME. The test
// pins that observed outcome, so a different kernel behaviour shows as a failure to read, while the property (nothing in
// the target) is asserted whichever it is.
func TestWindowsOpenAtUnderAHeldDirectoryThatBecameAJunctionNeverReachesItsTarget(t *testing.T) {
	root := t.TempDir()
	held, target := filepath.Join(root, "held"), filepath.Join(root, "target")
	for _, directory := range []string{held, target} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name, err := windows.UTF16PtrFromString(held)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(directory)
	junction(t, held, target)
	for _, child := range []struct {
		name    string
		options uint32
	}{{"made-directory", windows.FILE_DIRECTORY_FILE}, {"made-file", 0}} {
		handle, _, err := OpenAt(directory, child.name, child.options, windows.FILE_CREATE, windows.FILE_GENERIC_READ, shareAll)
		switch {
		case err == nil:
			windows.CloseHandle(handle)
			t.Errorf("%s was made under the held directory: the kernel no longer refuses it, so check that it landed in that directory and update the design notes", child.name)
		case errors.Is(err, windows.ERROR_CANT_RESOLVE_FILENAME):
			t.Logf("%s: refused as expected: %v", child.name, err)
		default:
			t.Errorf("%s: refused with %v, not ERROR_CANT_RESOLVE_FILENAME as observed before", child.name, err)
		}
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the junction's target holds %v (%v)", entries, err)
	}
}
