//go:build windows

package backend

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// An elevated administrator would otherwise own new test files as the Administrators group.
func init() { setPrivateUmask() }

func privateTestFile(t *testing.T) (string, os.FileInfo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private")
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := fstat(file)
	if err != nil {
		t.Fatal(err)
	}
	return path, info
}

func TestWindowsCreatedFilesAreOwnerOnly(t *testing.T) {
	_, info := privateTestFile(t)
	if !fileOwned(info, true) || linkCount(info) != 1 || info.Mode().Perm() != 0o600 {
		t.Fatalf("created file is not private: owned=%v links=%d mode=%v", ownedByCurrentUser(info), linkCount(info), info.Mode())
	}
	// A file made without an explicit descriptor inherits the profile's DACL, which names other principals.
	loose := filepath.Join(t.TempDir(), "loose")
	if err := os.WriteFile(loose, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if fileOwned(mustLstat(t, loose), true) {
		t.Fatal("a file that inherits other principals' access must not be private")
	}
}

func mustLstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestWindowsRefusesForeignOwner(t *testing.T) {
	// The system image belongs to TrustedInstaller, never the current user.
	info := mustLstat(t, filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"))
	if ownedByCurrentUser(info) || fileOwned(info, false) {
		t.Fatal("a file owned by another principal must be refused")
	}
}

func TestWindowsRefusesWideDACL(t *testing.T) {
	path, _ := privateTestFile(t)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if fileOwned(mustLstat(t, path), true) {
		t.Fatal("a file readable by Everyone must not be private")
	}
}

func TestWindowsRefusesReparsePoint(t *testing.T) {
	path, _ := privateTestFile(t)
	link := path + ".link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatalf("symbolic links are unavailable: %v", err)
	}
	if file, err := openPrivate(link, openReadNoFollow); err == nil {
		file.Close()
		t.Fatal("a reparse point must not open")
	}
	if info := mustLstat(t, link); info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("a reparse point must report as a link: %v", info.Mode())
	}
}

func TestWindowsRefusesTwoLinks(t *testing.T) {
	path, _ := privateTestFile(t)
	if err := os.Link(path, path+".second"); err != nil {
		t.Fatal(err)
	}
	if linkCount(mustLstat(t, path)) != 2 {
		t.Fatal("a second link must show in the link count")
	}
}

func TestWindowsLockRefusesSecondHolder(t *testing.T) {
	path, _ := privateTestFile(t)
	first, err := openPrivate(path, openLockFile)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	unlock, busy, err := tryLock(first)
	if err != nil || busy {
		t.Fatalf("first holder: busy=%v err=%v", busy, err)
	}
	second, err := openPrivate(path, openLockFile)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, busy, err = tryLock(second); err == nil || !busy {
		t.Fatalf("second holder must be refused as busy: busy=%v err=%v", busy, err)
	}
	unlock()
	again, busy, err := tryLock(second)
	if err != nil || busy {
		t.Fatalf("lock after release: busy=%v err=%v", busy, err)
	}
	again()
}

func TestWindowsQueueSocketInPrivateDirectory(t *testing.T) {
	// A socket path holds at most 108 bytes, so avoid the long per-test directory name.
	root, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	state := filepath.Join(root, "state")
	if err = privateDirectory(filepath.Join(state, "run")); err != nil {
		t.Fatal(err)
	}
	if err := privateDirectory(state); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "run", "queue.sock")
	listener, err := listenQueueSocket(path)
	if err != nil {
		t.Fatalf("AF_UNIX listen: %v", err)
	}
	defer listener.Close()
	if err = safeQueueSocket(path); err != nil {
		t.Fatalf("socket in a private directory must pass: %v", err)
	}
	accepted := make(chan error, 1)
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			conn.Close()
		}
		accepted <- e
	}()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err = <-accepted; err != nil {
		t.Fatal(err)
	}
}

func TestWindowsFoldersComeFromKnownFolders(t *testing.T) {
	t.Setenv("LOCALAPPDATA", `C:\wrong\local`)
	home, err := homeDirectory()
	if err != nil {
		t.Fatalf("home must not come from the environment: %q %v", home, err)
	}
	state, err := defaultStateDirectory(home)
	if err != nil || filepath.VolumeName(state) == "" || state == `C:\wrong\local\agent-heavy\state` {
		t.Fatalf("state must come from the known folder: %q %v", state, err)
	}
	environment, err := platformEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "PATHEXT", "ComSpec"} {
		if environment[name] == "" {
			t.Errorf("helper environment lacks %s", name)
		}
	}
	if environment["USERPROFILE"] != home {
		t.Errorf("USERPROFILE %q must be the known folder %q", environment["USERPROFILE"], home)
	}
	if _, err = windows.GetSystemDirectory(); err != nil {
		t.Fatal(err)
	}
}
