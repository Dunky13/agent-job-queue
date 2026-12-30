//go:build windows

package wintest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestInstallerAsAStandardUser installs, updates and uninstalls the Windows installer in a process that has no
// administrator rights: the child's token is the runner's own with the Administrators group deny-only and the privileges
// removed (Start), which is what a standard user's process holds. scripts/test-windows-installer.ps1 builds the two
// installers and names them; an ordinary test run skips.
func TestInstallerAsAStandardUser(t *testing.T) {
	older, newer, logs := os.Getenv("AGENT_QUEUE_INSTALLER_1"), os.Getenv("AGENT_QUEUE_INSTALLER_2"), os.Getenv("AGENT_QUEUE_INSTALLER_LOGS")
	if older == "" || newer == "" || logs == "" {
		t.Skip("set by scripts/test-windows-installer.ps1")
	}
	directory := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Agent Queue")
	heavy := filepath.Join(directory, "agent-heavy.exe")

	run := func(name, exe string) uint32 {
		t.Helper()
		child, err := Start(exe, []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NoLaunch", "/LOG=" + filepath.Join(logs, name+".log")}, os.Environ(), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer child.Close()
		// The installer runs with what a standard user's process holds: no administrator rights, Medium integrity.
		var token windows.Token
		if err := windows.OpenProcessToken(child.Process, windows.TOKEN_QUERY, &token); err != nil {
			t.Fatal(err)
		}
		defer token.Close()
		if err := checkStandard(token); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := checkMedium(token); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if event, err := windows.WaitForSingleObject(child.Process, 240_000); err != nil || event != windows.WAIT_OBJECT_0 {
			child.Kill()
			t.Fatalf("%s did not finish: %v, %d", name, err, event)
		}
		var code uint32
		if err := windows.GetExitCodeProcess(child.Process, &code); err != nil {
			t.Fatal(err)
		}
		return code
	}
	build := func() string {
		t.Helper()
		out, err := exec.Command(heavy, "version", "--build").Output()
		if err != nil {
			t.Fatalf("the installed agent-heavy does not run: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	// Go's installation check on the real installed files must find nothing wrong. It runs here, where the installer holds what
	// a standard user's process holds: a per-user install is never elevated, and an elevated one leaves its folders owned by
	// Administrators, which the check refuses by design (ADR 0015).
	preflight := func(when string) {
		t.Helper()
		out, err := exec.Command(heavy, "install", "--app-dir", directory, "--preflight", "--json").Output()
		var report struct {
			SchemaVersion int               `json:"schemaVersion"`
			Issues        []json.RawMessage `json:"issues"`
		}
		if err != nil || json.Unmarshal(out, &report) != nil || report.SchemaVersion != 1 || len(report.Issues) != 0 {
			access, _ := exec.Command("icacls", directory).CombinedOutput()
			t.Fatalf("the installation check %s: %v %s\n%s", when, err, out, access)
		}
	}
	oldImages := func() []string {
		matches, _ := filepath.Glob(filepath.Join(directory, "*.old-*.exe"))
		return matches
	}

	if code := run("standard-install", older); code != 0 {
		t.Fatalf("the install as a standard user exited with %d", code)
	}
	if got := build(); got != "1" {
		t.Fatalf("installed build %s, want 1", got)
	}
	preflight("after the install")
	if code := run("standard-update", newer); code != 0 {
		t.Fatalf("the update as a standard user exited with %d", code)
	}
	if got := build(); got != "2" {
		t.Fatalf("updated build %s, want 2", got)
	}
	preflight("after the update")
	if images := oldImages(); len(images) != 2 {
		t.Fatalf("the update left %d renamed images, want 2: %v", len(images), images)
	}
	remover := filepath.Join(directory, "unins000.exe")
	if code := run("standard-uninstall", remover); code != 0 {
		t.Fatalf("the uninstall as a standard user exited with %d", code)
	}
	// The uninstaller hands over to a copy of itself and ends, so the work is done when its file is gone.
	for deadline := time.Now().Add(120 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(remover); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the uninstaller never finished")
		}
	}
	if images := oldImages(); len(images) != 0 {
		t.Fatalf("uninstall left renamed images: %v", images)
	}
	if _, err := os.Stat(heavy); !os.IsNotExist(err) {
		t.Fatalf("uninstall left agent-heavy.exe: %v", err)
	}
}
