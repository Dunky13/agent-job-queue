//go:build windows

package remote

import (
	"os"
	"path/filepath"
	"testing"
)

// An elevated administrator would otherwise own new test files as the Administrators group.
func init() { _ = privateUmask() }

func TestWindowsPrivateFilesAndLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.lock")
	first, err := openPrivate(path, openLock)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	info, err := fstat(first)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 || linkCount(info) != 1 {
		t.Fatalf("created lock is not private: %v %v", info, err)
	}
	unlock, busy, err := tryLock(first)
	if err != nil || busy {
		t.Fatalf("first holder: busy=%v err=%v", busy, err)
	}
	defer unlock()
	second, err := openPrivate(path, openLock)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, busy, err = tryLock(second); err == nil || !busy {
		t.Fatalf("second holder must be refused as busy: busy=%v err=%v", busy, err)
	}
	if err = os.Link(path, path+".second"); err != nil {
		t.Fatal(err)
	}
	linked, err := lstat(path)
	if err != nil || linkCount(linked) != 2 {
		t.Fatalf("two links must show: %v %v", linked, err)
	}
}
