//go:build windows

package remote

import (
	"os"
	"os/exec"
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

func TestWindowsPrepareRefusesJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	linked := remotePaths{state: junction, config: filepath.Join(junction, "config.json"), children: filepath.Join(junction, "children")}
	if err := linked.prepare(); err == nil {
		t.Fatal("a junction must not pass as a private remote state directory")
	}
	if info, err := lstat(target); err != nil || info.Mode().Perm()&0o077 == 0 {
		t.Fatalf("the junction target must not be re-protected: %v %v", info, err)
	}
	real := filepath.Join(root, "state")
	ok := remotePaths{state: real, config: filepath.Join(real, "config.json"), children: filepath.Join(real, "children")}
	if err := ok.prepare(); err != nil {
		t.Fatalf("a real directory must pass: %v", err)
	}
	info, err := lstat(real)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("prepared directory is not private: %v %v", info, err)
	}
}

func TestWindowsWritePrivateWhileReaderHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := writePrivate(path, map[string]string{"value": "first"}); err != nil {
		t.Fatal(err)
	}
	reader, err := openPrivate(path, openRead)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err = writePrivate(path, map[string]string{"value": "second"}); err != nil {
		t.Fatalf("overwriting while a reader holds the file: %v", err)
	}
	var read map[string]string
	if err = readPrivate(path, &read); err != nil || read["value"] != "second" {
		t.Fatalf("read back %v %v", read, err)
	}
}
