//go:build windows

package backend

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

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
	g := &Gate{State: t.TempDir()}
	release, err := LockPrivate(g, "second.lock")
	if err != nil {
		t.Fatal(err)
	}
	release()
	path := filepath.Join(g.State, "second.lock")
	if err = os.Link(path, path+".other"); err != nil {
		t.Fatal(err)
	}
	if linkCount(mustLstat(t, path)) != 2 {
		t.Fatal("a second link must show in the link count")
	}
	if release, err = LockPrivate(g, "second.lock"); err == nil {
		release()
		t.Fatal("a lock file with two links must be refused")
	}
}

func TestWindowsWritePrivateOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.json")
	for _, value := range []string{"first", "second"} {
		if err := WritePrivate(path, Object{"value": value}); err != nil {
			t.Fatalf("writing %s: %v", value, err)
		}
	}
	read, err := ReadPrivate(path)
	if err != nil || read["value"] != "second" {
		t.Fatalf("read back %v %v", read, err)
	}
	if err = os.Link(path, path+".other"); err != nil {
		t.Fatal(err)
	}
	if WritePrivate(path, Object{"value": "third"}) == nil && linkCount(mustLstat(t, path)) != 1 {
		t.Log("an overwrite replaces the name, so the other link keeps the old file")
	}
	if file, err := createTemporary(path); err == nil {
		file.Close()
		t.Fatal("a temporary file must not replace an existing path")
	}
}

func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
}

func TestWindowsJunctionIsNotADirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := privateDirectory(target); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	makeJunction(t, junction, target)
	info := mustLstat(t, junction)
	if info.IsDir() || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("a junction must report as a link, not a directory: %v", info.Mode())
	}
	if err := privateDirectory(junction); err == nil {
		t.Fatal("a junction must not pass as a private directory")
	}
	directorySymlink := filepath.Join(root, "symlink")
	if err := os.Symlink(target, directorySymlink); err != nil {
		t.Fatalf("symbolic links are unavailable: %v", err)
	}
	if info = mustLstat(t, directorySymlink); info.IsDir() {
		t.Fatal("a directory symlink must not report as a directory")
	}
	if err := privateDirectory(directorySymlink); err == nil {
		t.Fatal("a directory symlink must not pass as a private directory")
	}
}

func TestWindowsRestartAfterCrash(t *testing.T) {
	root, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err = privateDirectory(filepath.Join(root, "run")); err != nil {
		t.Fatal(err)
	}
	if err = privateDirectory(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "run", "queue.sock")
	crashed, err := listenQueueSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	crashed.Close() // The socket file stays, as after a crash.
	if err = safeQueueSocket(path); err != nil {
		t.Fatalf("a stale socket in a private directory must pass: %v", err)
	}
	_, err = net.DialTimeout("unix", path, 100*time.Millisecond)
	if err == nil || !connectionRefused(err) {
		t.Fatalf("a stale socket must read as refused so the daemon can replace it: %v", err)
	}
	if !errors.Is(queueTransportError(err), errQueueTransportUnavailable) {
		t.Fatal("a refused connection must read as the daemon being unavailable")
	}
	restarted, err := listenQueueSocket(path)
	if err != nil {
		t.Fatalf("restart over a stale socket: %v", err)
	}
	restarted.Close()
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
	home, err := homeDirectory()
	if err != nil {
		t.Fatal(err)
	}
	state, err := defaultStateDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("profile ignores USERPROFILE", func(t *testing.T) {
		t.Setenv("USERPROFILE", `C:\wrong`)
		if got, err := homeDirectory(); err != nil || got != home {
			t.Fatalf("home %q %v, want %q", got, err, home)
		}
	})
	t.Run("local app data ignores LOCALAPPDATA", func(t *testing.T) {
		t.Setenv("LOCALAPPDATA", `C:\wrong\local`)
		if got, err := defaultStateDirectory(home); err != nil || got != state {
			t.Fatalf("state %q %v, want %q", got, err, state)
		}
	})
	environment, err := platformEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "PATHEXT", "ComSpec"} {
		if environment[name] == "" {
			t.Errorf("helper environment lacks %s", name)
		}
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if environment["USERPROFILE"] != home || environment["ComSpec"] != filepath.Join(system, "cmd.exe") {
		t.Errorf("USERPROFILE %q and ComSpec %q must come from the known folder and the system directory", environment["USERPROFILE"], environment["ComSpec"])
	}
}

func TestWindowsWritePrivateWhileReaderHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.json")
	if err := WritePrivate(path, Object{"value": "first"}); err != nil {
		t.Fatal(err)
	}
	reader, err := openPrivate(path, openReadNoFollow)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, value := range []string{"second", "third"} {
		if err = WritePrivate(path, Object{"value": value}); err != nil {
			t.Fatalf("overwriting while a reader holds the file: %v", err)
		}
	}
	if read, err := ReadPrivate(path); err != nil || read["value"] != "third" {
		t.Fatalf("read back %v %v", read, err)
	}
	if info, err := fstat(reader); err != nil || !fileOwned(info, true) {
		t.Fatalf("the reader's file must stay private: %v %v", info, err)
	}
}

func TestWindowsQueueDatabasePathMustBeADriveLetterPath(t *testing.T) {
	state := t.TempDir()
	if _, err := sqlitePath(`\\server\share\queue.sqlite3`); err == nil {
		t.Fatal("a UNC database path must be refused")
	}
	if _, err := sqlitePath(`\\?\` + filepath.Join(state, "queue.sqlite3")); err == nil {
		t.Fatal("an extended-length database path must be refused")
	}
	g := &Gate{State: state}
	if err := g.Prepare(); err != nil {
		t.Fatal(err)
	}
	store, err := openQueueStore(state, true)
	if err != nil {
		t.Fatalf("a drive-letter state directory must open: %v", err)
	}
	store.close()
}
