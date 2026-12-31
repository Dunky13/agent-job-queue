//go:build windows

package wintest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A holder that lets go within the window, as a scanner does, no longer fails the rename.
func TestWindowsRenameImageWaitsOutATransientHolder(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "old.exe"), filepath.Join(dir, "new.exe")
	if err := os.WriteFile(from, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(from)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(from, to); err == nil {
		t.Fatal("the fixture holder did not block a plain rename")
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = windows.CloseHandle(holder) })
	if err = RenameImage(from, to); err != nil {
		t.Fatalf("the rename was not retried until the holder closed: %v", err)
	}
}

// Any other failure is returned at once, not retried.
func TestWindowsRenameImageFailsAtOnceOnAnotherError(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	err := RenameImage(filepath.Join(dir, "missing.exe"), filepath.Join(dir, "new.exe"))
	if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || time.Since(start) > renameWindow/2 {
		t.Fatalf("a missing source returned %v after %v, want ERROR_FILE_NOT_FOUND at once", err, time.Since(start))
	}
}
