//go:build windows

package backend

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wintest"
)

// oldDaemon runs agent-heavy.exe from a copy of the test binary in a fresh installation directory, as a child of
// a process that has already ended (the old app), and returns the directory and the process id. The test then renames
// the image the way the installer does.
func oldDaemon(t *testing.T, parentRole string) (directory string, pid int) {
	t.Helper()
	// Not t.TempDir: the running image stays locked until the stop file is seen, so removal is retried.
	directory, err := os.MkdirTemp("", "agent-queue-old")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe"} {
		if err := os.WriteFile(filepath.Join(directory, name), image, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	parent := exec.Command(filepath.Join(directory, "AgentQueue.exe"))
	parent.Env = append(os.Environ(), chainRoleVariable+"="+parentRole)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	if parentRole == "spawner" || parentRole == "app-ends" {
		_ = parent.Wait() // the old app is gone before anything is asked
	}
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(directory, "stop"), nil, 0o600)
		if parentRole != "spawner" && parentRole != "app-ends" {
			_ = parent.Wait()
		}
		// The stop file stays until every image is free: removing it early would leave a process that has not looked yet.
		images, _ := filepath.Glob(filepath.Join(directory, "*.exe"))
		for _, image := range images {
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
				if err := os.Remove(image); err == nil || os.IsNotExist(err) {
					break
				} else if time.Now().After(deadline) {
					t.Errorf("%s was still in use after the stop file: %v", image, err)
					break
				}
			}
		}
		_ = os.RemoveAll(directory)
	})
	winUntilBackground(t, "the helper to start", func() bool {
		data, err := os.ReadFile(filepath.Join(directory, "helper.pid"))
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil && pid > 0
	})
	return directory, pid
}

func winUntilBackground(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// renameLikeTheInstaller renames name in directory to <stem>.old-<UTC stamp><digits>.exe while it runs, and writes a new file under
// the original name.
func renameLikeTheInstaller(t *testing.T, directory, stem string) string {
	t.Helper()
	renamed := filepath.Join(directory, stem+".old-7f3a9c21.exe")
	if err := wintest.RenameImage(filepath.Join(directory, stem+".exe"), renamed); err != nil {
		t.Fatalf("a running image must be renamable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, stem+".exe"), []byte("the new build"), 0o700); err != nil {
		t.Fatal(err)
	}
	return renamed
}

// Acceptance (spec WP6b and WP12): the holder check while the old daemon is still exiting from a renamed image.
func TestWindowsHolderRunningFromARenamedImageIsExitingNeverOwned(t *testing.T) {
	directory, pid := oldDaemon(t, "spawner")
	// Before the rename it is an orphan of an app that is gone, which is not the chain: refused, and not "exiting".
	if err := installWindowsHolderState(directory, "agent-heavy", pid); err == nil || errors.Is(err, errHolderExiting) {
		t.Fatalf("an orphan under its own name is %v", err)
	}
	renamed := renameLikeTheInstaller(t, directory, "agent-heavy")
	// The image path the check reads follows the rename.
	if executable, err := installProcessExecutable(pid); err != nil || !samePath(executable, renamed) {
		t.Fatalf("the holder's image is %q, %v; want %q", executable, err, renamed)
	}
	if err := installWindowsHolderState(directory, "agent-heavy", pid); !errors.Is(err, errHolderExiting) {
		t.Fatalf("a renamed image whose app is gone is not exiting: %v", err)
	}
	if err := installAppOwnsHolder(directory, "agent-heavy", pid); err == nil {
		t.Fatal("an exiting holder is accepted as the app's helper")
	}
	// Other programs and other directories are not the recorded program in the recorded directory.
	if err := installWindowsHolderState(directory, "agent-remote", pid); err == nil || errors.Is(err, errHolderExiting) {
		t.Errorf("a renamed agent-heavy is taken for agent-remote: %v", err)
	}
	if err := installWindowsHolderState(t.TempDir(), "agent-heavy", pid); err == nil || errors.Is(err, errHolderExiting) {
		t.Errorf("a renamed image in another installation is exiting: %v", err)
	}
}

// The installer waits for the app, so an old app that still runs means the rename is not this installer's: refused.
func TestWindowsHolderRenamedWhileItsOldAppRunsIsRefused(t *testing.T) {
	directory, pid := oldDaemon(t, "app")
	renameLikeTheInstaller(t, directory, "agent-remote")
	if err := installWindowsHolderState(directory, "agent-remote", pid); err == nil || errors.Is(err, errHolderExiting) {
		t.Fatalf("a renamed helper under a live old app is %v", err)
	}
}

// The old supervise ends a moment after its app: its renamed image and its helper's are both exiting.
func TestWindowsHolderUnderAnEndingSuperviseIsExiting(t *testing.T) {
	directory, pid := oldDaemon(t, "app-ends")
	renameLikeTheInstaller(t, directory, "agent-heavy")
	renameLikeTheInstaller(t, directory, "agent-remote")
	if err := installWindowsHolderState(directory, "agent-remote", pid); !errors.Is(err, errHolderExiting) {
		t.Fatalf("a helper of an ending supervise is not exiting: %v", err)
	}
}
