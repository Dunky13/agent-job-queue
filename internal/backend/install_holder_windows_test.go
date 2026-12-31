//go:build windows

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for the app, supervise and a helper: it is copied to the three recorded names and each
// copy takes its role from the environment, so the chain is made of real processes with the real image paths.
const chainRoleVariable = "AGENT_QUEUE_TEST_CHAIN_ROLE"

// holderLockVariable names a lifetime lock file that the helper role takes before it reports its process id, so the process
// is the lock's holder the way a daemon is. The file is kept in holderLock: a collected handle would release the lock.
const holderLockVariable = "AGENT_QUEUE_TEST_HOLDER_LOCK"

var holderLock *os.File

func init() {
	role := os.Getenv(chainRoleVariable)
	if role == "" {
		return
	}
	directory := filepath.Dir(os.Args[0])
	stop := filepath.Join(directory, "stop")
	waitForStop := func() {
		for {
			if _, err := os.Stat(stop); err == nil {
				os.Exit(0)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	switch role {
	case "app":
		child := exec.Command(filepath.Join(directory, "agent-heavy.exe"), "supervise")
		child.Env = append(os.Environ(), chainRoleVariable+"=supervise")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		waitForStop()
	case "app-ends":
		// The old app quits first; its supervise is still ending when the installer renames the images.
		child := exec.Command(filepath.Join(directory, "agent-heavy.exe"), "supervise")
		child.Env = append(os.Environ(), chainRoleVariable+"=supervise")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "spawner":
		// The old app: it starts the daemon's image and ends, which is what the daemon's parent has done by the time
		// the installer renames the image.
		child := exec.Command(filepath.Join(directory, "agent-heavy.exe"), "daemon")
		child.Env = append(os.Environ(), chainRoleVariable+"=helper")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "supervise":
		child := exec.Command(filepath.Join(directory, "agent-remote.exe"), "serve")
		child.Env = append(os.Environ(), chainRoleVariable+"=helper")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		waitForStop()
	case "helper":
		if path := os.Getenv(holderLockVariable); path != "" {
			file, err := openPrivate(path, openLockFile)
			if err != nil {
				os.Exit(3)
			}
			if _, busy, err := tryLock(file); err != nil || busy {
				os.Exit(3)
			}
			holderLock = file
		}
		_ = os.WriteFile(filepath.Join(directory, "helper.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		waitForStop()
	}
}

func TestWindowsProcessReadersDescribeThisProcess(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := installProcessExecutable(os.Getpid())
	if err != nil || !samePath(executable, self) {
		t.Fatalf("executable %q, %v; want %q", executable, err, self)
	}
	if parent, err := installProcessParent(os.Getpid()); err != nil || parent != os.Getppid() {
		t.Fatalf("parent %d, %v; want %d", parent, err, os.Getppid())
	}
	arguments, err := installProcessArguments(os.Getpid())
	if err != nil || len(arguments) != len(os.Args) || !samePath(arguments[0], os.Args[0]) {
		t.Fatalf("arguments %q, %v; want %q", arguments, err, os.Args)
	}
	if start, err := installProcessStart(os.Getpid()); err != nil || start == "" {
		t.Fatalf("start %q, %v", start, err)
	}
}

func TestWindowsHolderChainFollowsAppSuperviseHelper(t *testing.T) {
	// Not t.TempDir: the three images stay locked until their processes see the stop file, so removal is retried.
	directory, err := os.MkdirTemp("", "agent-queue-chain")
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
	app := exec.Command(filepath.Join(directory, "AgentQueue.exe"))
	app.Env = append(os.Environ(), chainRoleVariable+"=app")
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(directory, "stop"), nil, 0o600)
		_ = app.Wait()
		// The stop file stays until every image is free: removing it early would leave a process that has not looked yet.
		for _, name := range []string{"AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe"} {
			image := filepath.Join(directory, name)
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
	var pid int
	deadline := time.Now().Add(30 * time.Second)
	for pid == 0 {
		if data, err := os.ReadFile(filepath.Join(directory, "helper.pid")); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if pid == 0 && time.Now().After(deadline) {
			t.Fatal("the helper of the chain never started")
		}
		if pid == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if err := installAppOwnsHolder(directory, "agent-remote", pid); err != nil {
		t.Fatalf("the real chain is refused: %v", err)
	}
	// A parent id that was reused (its owner started after its child) is refused by the walk itself.
	original := parentIsOlder
	parentIsOlder = func(string, string) bool { return false }
	err = installAppOwnsHolder(directory, "agent-remote", pid)
	parentIsOlder = original
	if err == nil || !strings.Contains(err.Error(), "reused") {
		t.Errorf("a reused parent id is accepted by the walk: %v", err)
	}
	// The same helper under another installation's recorded paths is not owned.
	if err := installAppOwnsHolder(t.TempDir(), "agent-remote", pid); err == nil {
		t.Error("a chain from another directory is accepted")
	}
	// A helper whose program is not the recorded one is not owned: this holder runs agent-remote, not agent-heavy.
	if err := installAppOwnsHolder(directory, "agent-heavy", pid); err == nil {
		t.Error("a holder is accepted as the wrong program")
	}
	// A process outside the chain is not owned.
	if err := installAppOwnsHolder(directory, "agent-heavy", os.Getpid()); err == nil {
		t.Error("this test process is accepted as a helper")
	}
}

// TestRealAppChain is the acceptance check of "setup accepts the real app, supervise, helper chain as the lock holder":
// scripts/test-windows-app-supervise.ps1 starts the real published app, which starts the real `agent-heavy supervise`,
// and names the installation directory and the daemon's process id here. Without them (an ordinary test run) it skips.
func TestRealAppChain(t *testing.T) {
	directory, pid := os.Getenv("AGENT_QUEUE_REAL_APP_DIR"), os.Getenv("AGENT_QUEUE_REAL_HOLDER_PID")
	if directory == "" || pid == "" {
		t.Skip("set by scripts/test-windows-app-supervise.ps1 against the running app")
	}
	holder, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := installAppOwnsHolder(directory, "agent-heavy", holder); err != nil {
		t.Fatalf("the real app, supervise and daemon chain is refused: %v", err)
	}
	// The same process is not owned under another installation's paths, or as the other helper.
	if err := installAppOwnsHolder(t.TempDir(), "agent-heavy", holder); err == nil {
		t.Error("the real daemon is accepted under another installation directory")
	}
	if err := installAppOwnsHolder(directory, "agent-remote", holder); err == nil {
		t.Error("the real daemon is accepted as the phone service")
	}
}

func TestWindowsParentMustNotBeYoungerThanItsChild(t *testing.T) {
	self, err := installProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if !parentIsOlder(self, self) {
		t.Error("a process is not younger than itself")
	}
	if parentIsOlder("Fri Jan 1 00:00:00.0000000 2999", self) || !parentIsOlder(self, "Fri Jan 1 00:00:00.0000000 2999") {
		t.Error("the start times are not compared")
	}
	if parentIsOlder("not a time", self) {
		t.Error("an unreadable start time is accepted")
	}
}
