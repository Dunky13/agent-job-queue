//go:build windows

package wintest

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// lockedBuffer is a writer a test can read while a pipe copy still writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestInstalledAppJobsFollowAJunctionTheUserMade asks whether RedirectionGuard, which Inno Setup 6.6 and later turns on for the installer,
// reaches what the installer starts. A standard user's junction (mklink /J) is untrusted to a process that enforces it, and following one fails with
// error 448; pnpm's node_modules, among other tools, are made of such junctions. The app the installer launches runs the queue's daemon, which
// starts every job, so a policy that is inherited all the way down would break those jobs until the app is restarted by hand.
//
// The same job (cmd /c type <junction>\probe.txt) runs through the queue of an app that the installer launched after an install, of one
// started by hand, of one the installer launched after an update over a running app, and of one it started again after it closed the app
// and then stopped. scripts/test-windows-installer.ps1 names the installer; an ordinary test run skips.
func TestInstalledAppJobsFollowAJunctionTheUserMade(t *testing.T) {
	installer, logs := os.Getenv("AGENT_QUEUE_INSTALLER_3"), os.Getenv("AGENT_QUEUE_INSTALLER_LOGS")
	if installer == "" || logs == "" {
		t.Skip("set by scripts/test-windows-installer.ps1")
	}
	directory := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Agent Queue")
	heavy, app := filepath.Join(directory, "agent-heavy.exe"), filepath.Join(directory, "AgentQueue.exe")
	work := filepath.Join(os.Getenv("LOCALAPPDATA"), "aq-redirection-test")
	_ = os.RemoveAll(work)
	if err := os.MkdirAll(filepath.Join(work, "target"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(work) })

	// A queue of its own, in a folder this user owns: the standard-user daemon must be able to prepare it.
	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "AGENT_HEAVY_") && !strings.HasPrefix(entry, "PUEUE_") {
			env = append(env, entry)
		}
	}
	env = append(env, "AGENT_HEAVY_STATE="+filepath.Join(work, "queue"), "AGENT_HEAVY_CONFIG="+filepath.Join(work, "config.yml"), "AGENT_HEAVY_LEGACY_SLOT="+filepath.Join(work, "slot"))

	// run starts exe as a standard user and waits for it, returning its status and what it printed. The output is read for a moment
	// after the exit only: a program it started (the app, after an install) holds the pipe's write end open.
	run := func(exe string, args []string, seconds int) (uint32, string) {
		t.Helper()
		child, err := Start(exe, args, env, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer child.Close()
		var out lockedBuffer
		done := make(chan struct{})
		go func() { _, _ = io.Copy(&out, child.Stdout); close(done) }()
		if event, err := windows.WaitForSingleObject(child.Process, uint32(seconds)*1000); err != nil || event != windows.WAIT_OBJECT_0 {
			_ = windows.TerminateProcess(child.Process, 1)
			t.Fatalf("%s %v did not finish in %d s: %v, %d\n%s", filepath.Base(exe), args, seconds, err, event, out.String())
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		var code uint32
		if err := windows.GetExitCodeProcess(child.Process, &code); err != nil {
			t.Fatal(err)
		}
		return code, out.String()
	}
	install := func(name string, extra ...string) uint32 {
		t.Helper()
		code, _ := run(installer, append([]string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=" + filepath.Join(logs, name+".log")}, extra...), 240)
		return code
	}
	// The app is up when its helpers answer.
	helpersUp := func(when string) {
		t.Helper()
		deadline := time.Now().Add(150 * time.Second)
		for {
			if code, _ := run(heavy, []string{"status", "--json"}, 60); code == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the app's helpers never answered", when)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	link := filepath.Join(work, "link")
	// The junction a user makes, made by a process without administrator rights.
	if err := os.WriteFile(filepath.Join(work, "target", "probe.txt"), []byte("read through the junction"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := run(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), []string{"/c", "mklink", "/J", link, filepath.Join(work, "target")}, 60); code != 0 {
		t.Fatalf("mklink /J failed with %d: %s", code, out)
	}
	// What a program of this user does with it, here and now: the control that says the junction itself works.
	if data, err := os.ReadFile(filepath.Join(link, "probe.txt")); err != nil || string(data) != "read through the junction" {
		t.Logf("the test process itself reads the junction as: %q, %v", data, err)
	}
	failed := false
	job := func(when string) {
		t.Helper()
		code, out := run(heavy, []string{"run", "--", filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "type", filepath.Join(link, "probe.txt")}, 120)
		if code != 0 || !strings.Contains(out, "read through the junction") {
			failed = true
			t.Errorf("%s: a job could not read through the user's junction (exit %d): %s", when, code, out)
			return
		}
		t.Logf("%s: a job read through the user's junction", when)
	}
	quit := func() {
		t.Helper()
		if code, out := run(app, []string{"--quit", "--wait-seconds", "60"}, 120); code != 0 {
			t.Fatalf("the app did not quit (%d): %s", code, out)
		}
	}

	// 1. The app the installer launches after an install.
	if code := install("junction-install"); code != 0 {
		t.Fatalf("the install exited with %d", code)
	}
	helpersUp("after the install")
	job("an app launched by the installer after an install")
	quit()

	// 2. The same job, an app started by hand (not by the installer): what must hold everywhere.
	hand, err := Start(app, nil, env, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hand.Close()
	helpersUp("by hand")
	job("an app started by hand")

	// 3. An update over that running app: the installer quits it, replaces it and launches the new one.
	if code := install("junction-update"); code != 0 {
		t.Fatalf("the update exited with %d", code)
	}
	helpersUp("after the update")
	job("an app launched by the installer after an update")

	// 4. The app the installer starts again after it closed it and then stopped (a file of the app stays in use).
	held, err := os.Open(filepath.Join(directory, "AgentQueue.runtimeconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := install("junction-put-back", "/WaitSeconds=30")
	_ = held.Close()
	if code == 0 {
		t.Fatal("the update exited with 0 although a file of the app stayed in use")
	}
	helpersUp("after the app was started again")
	job("an app the installer started again")
	quit()

	if failed {
		t.Log("an app started by the installer does not follow a junction the user made: it inherits RedirectionGuard")
	}

	// 5. The install folder turned into a junction after the install (made by this user, so untrusted to a process that enforces the guard):
	// the uninstaller either works through it or stops with a failure; it must never report success with the product's files left.
	// A successful uninstall hands over to a copy of itself (_unins.tmp) and the first process ends while the copy still works, so nothing is
	// read or started before that copy has exited.
	remove := func(name string) uint32 {
		t.Helper()
		code, out := run(filepath.Join(directory, "unins000.exe"), []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=" + filepath.Join(logs, name+".log")}, 240)
		t.Logf("%s: exit %d %s", name, code, out)
		query := "@(Get-CimInstance Win32_Process -Filter \"Name = '_unins.tmp'\" | Where-Object { $_.CommandLine -like '*" + strings.ReplaceAll(directory, "'", "''") + "*' }).Count"
		for deadline := time.Now().Add(120 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			count, err := exec.Command("powershell.exe", "-NoProfile", "-Command", query).Output()
			if err == nil && strings.TrimSpace(string(count)) == "0" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the uninstaller's copy never exited: %v %s", name, err, count)
			}
		}
		return code
	}
	moved := directory + "-moved"
	if err := os.Rename(directory, moved); err != nil {
		t.Fatal(err)
	}
	if code, out := run(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), []string{"/c", "mklink", "/J", directory, moved}, 60); code != 0 {
		_ = os.Rename(moved, directory)
		t.Fatalf("mklink /J of the install folder failed with %d: %s", code, out)
	}
	code = remove("junction-folder-uninstall")
	leftBehind := func() []string {
		var found []string
		for _, name := range []string{"AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe", "AgentQueue.dll"} {
			if _, err := os.Stat(filepath.Join(moved, name)); err == nil {
				found = append(found, name)
			}
		}
		return found
	}
	if left := leftBehind(); code == 0 && len(left) > 0 {
		t.Errorf("the uninstall of an install folder that became a junction exited with 0 and left %v", left)
	}
	// Put things back as they were, and finish the uninstall properly.
	// Through the junction the uninstaller may have removed the folder, the junction with it.
	if err := os.Remove(directory); err != nil && !os.IsNotExist(err) {
		t.Fatalf("the junction could not be removed: %v", err)
	}
	if _, err := os.Stat(moved); err == nil {
		if err := os.Rename(moved, directory); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(directory, "unins000.dat")); err == nil {
		if code := remove("junction-uninstall"); code != 0 {
			t.Fatalf("the uninstall exited with %d", code)
		}
	} else {
		// The uninstall went through the junction and finished; what it could not delete through it (its own program) is the test's to clear.
		_ = os.RemoveAll(directory)
	}
	for deadline := time.Now().Add(120 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if _, err := os.Stat(directory); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the uninstall left its folder")
		}
	}
}
