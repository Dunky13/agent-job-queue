//go:build windows

package winsec

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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

	// Delete goes through the handle; the name is gone once the handle closes.
	doomed := create("c.txt")
	if err := DeleteHandle(windows.Handle(doomed.Fd())); err != nil {
		t.Fatal(err)
	}
	doomed.Close()
	if _, err := os.Stat(filepath.Join(root, "c.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the deleted file is still named: %v", err)
	}
}
