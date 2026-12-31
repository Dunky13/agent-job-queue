//go:build windows

package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func windowsSetupJSON(t *testing.T, result setupNextResult) string {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The answer for each state Windows has. Every shell reads these words and acts on them; none decides.
func TestWindowsSetupNextDecides(t *testing.T) {
	issue := installPreflightReport{SchemaVersion: 1, Issues: []installPreflightIssue{{ID: "app-file", Title: "Agent Queue has a file that cannot be verified", Detail: "agent-heavy.exe: gone", Actions: []installRecoveryAction{{ID: "download-release", Title: "Download current release"}}}}}
	var empty installPreflightReport
	for _, c := range []struct {
		name  string
		facts windowsSetupFacts
		want  string
	}{
		{"a sound installation with nothing running", windowsSetupFacts{report: empty}, `{"schemaVersion":1,"action":"none"}`},
		{"an owned holder is not listed, so it is a sound installation", windowsSetupFacts{report: empty, locks: nil}, `{"schemaVersion":1,"action":"none"}`},
		{"an installer inside", windowsSetupFacts{installer: true, report: issue}, `{"schemaVersion":1,"action":"wait","reason":"The Agent Queue installer is still running…"}`},
		{"a holder still exiting", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", exiting: true}}}, `{"schemaVersion":1,"action":"wait","reason":"The previous version of Agent Queue is still exiting…"}`},
		{"an issue with the installation", windowsSetupFacts{report: issue}, `{"schemaVersion":1,"action":"ask","reason":"Agent Queue has a file that cannot be verified","issues":[{"id":"app-file","title":"Agent Queue has a file that cannot be verified","detail":"agent-heavy.exe: gone","actions":[{"id":"download-release","title":"Download current release","destructive":false}]}]}`},
		{"an issue and an exiting holder", windowsSetupFacts{report: issue, locks: []setupLock{{name: "queue-daemon.lock", exiting: true}}}, `{"schemaVersion":1,"action":"ask","reason":"Agent Queue has a file that cannot be verified","issues":[{"id":"app-file","title":"Agent Queue has a file that cannot be verified","detail":"agent-heavy.exe: gone","actions":[{"id":"download-release","title":"Download current release","destructive":false}]}]}`},
		{"a holder that is refused", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", refusal: errors.New("An unowned queue process holds queue-daemon.lock; setup refused: holder 7 runs C:\\x.exe")}}},
			`{"schemaVersion":1,"action":"ask","reason":"An unowned queue process holds queue-daemon.lock; setup refused: holder 7 runs C:\\x.exe Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"An unowned queue process holds queue-daemon.lock; setup refused: holder 7 runs C:\\x.exe Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","actions":[]}]}`},
		{"a refusal outranks an exiting holder", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", exiting: true}, {name: "remote\\supervisor.lock", refusal: errors.New("nope")}}},
			`{"schemaVersion":1,"action":"ask","reason":"nope Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"nope Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","actions":[]}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := windowsSetupJSON(t, decideSetupNextWindows(c.facts)); got != c.want {
				t.Errorf("answer\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

func windowsSetupNextMain(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	directory := t.TempDir()
	out, err := os.Create(filepath.Join(directory, "out"))
	if err != nil {
		t.Fatal(err)
	}
	errs, err := os.Create(filepath.Join(directory, "err"))
	if err != nil {
		t.Fatal(err)
	}
	before := [2]*os.File{os.Stdout, os.Stderr}
	os.Stdout, os.Stderr = out, errs
	code = setupNext(args)
	os.Stdout, os.Stderr = before[0], before[1]
	for _, file := range []*os.File{out, errs} {
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return code, read("out"), read("err")
}

func TestWindowsSetupNextCommandLine(t *testing.T) {
	for _, args := range [][]string{nil, {"next"}, {"next", "--json", "--app-bundle", "x"}, {"now", "--json"}, {"next", "--text"}} {
		code, stdout, stderr := windowsSetupNextMain(t, args...)
		if code != exitUsage || stdout != "" || !strings.Contains(stderr, "Usage: agent-heavy setup next --json") {
			t.Errorf("setupNext(%q) = %d, %q, %q", args, code, stdout, stderr)
		}
	}
}

// The running image is the test binary, which is not in the installer's folder, so the real command answers with the issue
// the installation check gives for that, in the macOS schema, and exits 0 as the check does.
func TestWindowsSetupNextAsksWhereTheRunningImageIsNotInstalled(t *testing.T) {
	windowsInstallSetup(t)
	code, stdout, stderr := windowsSetupNextMain(t, "next", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("setupNext = %d, %q", code, stderr)
	}
	var answer setupNextResult
	decoder := json.NewDecoder(strings.NewReader(stdout))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&answer); err != nil {
		t.Fatalf("%v: %q", err, stdout)
	}
	if answer.SchemaVersion != 1 || answer.Action != setupAsk || len(answer.Issues) != 1 || answer.Issues[0].ID != "app-location" || len(answer.Issues[0].Actions) != 1 || answer.Issues[0].Actions[0].ID != "download-release" {
		t.Fatalf("answer = %+v", answer)
	}
	if answer.Reason != answer.Issues[0].Title {
		t.Errorf("reason %q is not the issue's title %q", answer.Reason, answer.Issues[0].Title)
	}
}

func TestWindowsSetupAnswerForASoundInstallationIsNone(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallPrograms(t, f.app)
	state := t.TempDir()
	if got := windowsSetupJSON(t, windowsSetupAnswer(f.app, state)); got != `{"schemaVersion":1,"action":"none"}` {
		t.Fatalf("a sound installation with free locks answers %s", got)
	}
	// An unsound one is asked about, and nothing about its holders is read.
	if err := os.Remove(filepath.Join(f.app, "agent-remote.exe")); err != nil {
		t.Fatal(err)
	}
	holders := lockHolders
	lockHolders = func(string) ([]int, error) {
		t.Error("the holders of an installation that is already refused were read")
		return nil, nil
	}
	t.Cleanup(func() { lockHolders = holders })
	answer := windowsSetupAnswer(f.app, state)
	if answer.Action != setupAsk || len(answer.Issues) != 1 || answer.Issues[0].ID != "app-file" {
		t.Fatalf("a missing program answers %+v", answer)
	}
}

func TestWindowsInstallerRunningFollowsItsMutex(t *testing.T) {
	name, err := windows.UTF16PtrFromString(installerMutex)
	if err != nil {
		t.Fatal(err)
	}
	if installerRunning() {
		t.Skip("an installer of Agent Queue is running on this machine")
	}
	mutex, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		t.Fatal(err)
	}
	if !installerRunning() {
		t.Error("an open installer mutex is not an installer inside")
	}
	if err := windows.CloseHandle(mutex); err != nil {
		t.Fatal(err)
	}
	if installerRunning() {
		t.Error("a closed installer mutex is still an installer inside")
	}
}

// A lock nothing holds, and a lock file that is not there, are free. A held one is busy, and the probe leaves it as it was.
func TestWindowsSetupLockBusy(t *testing.T) {
	state := t.TempDir()
	path := filepath.Join(state, "queue-daemon.lock")
	if busy, err := setupLockBusy(path); busy || err != nil {
		t.Fatalf("a missing lock file is busy=%v, %v", busy, err)
	}
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		t.Fatal(err)
	}
	if busy, err := setupLockBusy(path); busy || err != nil {
		t.Fatalf("a lock file nobody holds is busy=%v, %v", busy, err)
	}
	unlock, busy, err := tryLock(file)
	if busy || err != nil {
		t.Fatalf("the probe left the lock held: %v, %v", busy, err)
	}
	if busy, err := setupLockBusy(path); !busy || err != nil {
		t.Fatalf("a held lock is busy=%v, %v", busy, err)
	}
	unlock()
	_ = file.Close()
}

// The lock holders as real processes: the Restart Manager names the process that holds the file, and the holder state
// classifies it against the installation (ADR 0015).
func TestWindowsSetupLocksFollowTheHolder(t *testing.T) {
	t.Run("a daemon still exiting from a renamed image is a wait", func(t *testing.T) {
		state := t.TempDir()
		t.Setenv(holderLockVariable, filepath.Join(state, "queue-daemon.lock"))
		directory, pid := oldDaemon(t, "spawner")
		if holders, err := lockHolders(filepath.Join(state, "queue-daemon.lock")); err != nil || len(holders) != 1 || holders[0] != pid {
			t.Fatalf("the Restart Manager names %v, %v; want only process %d", holders, err, pid)
		}
		// Before the rename it is an orphan of an app that is gone: not the chain, and not exiting.
		locks := windowsSetupLocks(directory, state)
		if len(locks) != 1 || locks[0].refusal == nil || locks[0].exiting || !strings.Contains(locks[0].refusal.Error(), "queue-daemon.lock") {
			t.Fatalf("an orphan holder gives %+v", locks)
		}
		renameLikeTheInstaller(t, directory, "agent-heavy")
		locks = windowsSetupLocks(directory, state)
		if len(locks) != 1 || locks[0].refusal != nil || !locks[0].exiting || locks[0].name != "queue-daemon.lock" {
			t.Fatalf("a renamed image whose app is gone gives %+v", locks)
		}
		answer := decideSetupNextWindows(windowsSetupFacts{locks: locks})
		if answer.Action != setupWait {
			t.Errorf("the answer is %+v, not a wait", answer)
		}
	})
	t.Run("the real chain is owned and says nothing", func(t *testing.T) {
		state := t.TempDir()
		if err := os.MkdirAll(filepath.Join(state, "remote"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(holderLockVariable, filepath.Join(state, "remote", "supervisor.lock"))
		directory, _ := oldDaemon(t, "app")
		if locks := windowsSetupLocks(directory, state); len(locks) != 0 {
			t.Fatalf("the app's own phone service gives %+v", locks)
		}
		// The same holder under another installation's recorded paths is not owned.
		if locks := windowsSetupLocks(t.TempDir(), state); len(locks) != 1 || locks[0].refusal == nil {
			t.Fatalf("a chain of another installation gives %+v", locks)
		}
	})
	t.Run("a renamed image under a running old app is refused", func(t *testing.T) {
		state := t.TempDir()
		if err := os.MkdirAll(filepath.Join(state, "remote"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(holderLockVariable, filepath.Join(state, "remote", "supervisor.lock"))
		directory, _ := oldDaemon(t, "app")
		renameLikeTheInstaller(t, directory, "agent-remote")
		locks := windowsSetupLocks(directory, state)
		if len(locks) != 1 || locks[0].refusal == nil || locks[0].exiting {
			t.Fatalf("a renamed helper under a live old app gives %+v", locks)
		}
	})
	t.Run("no holder, no word", func(t *testing.T) {
		state := t.TempDir()
		if locks := windowsSetupLocks(t.TempDir(), state); len(locks) != 0 {
			t.Fatalf("no lock files give %+v", locks)
		}
	})
}

// A lock that is held while the Restart Manager names nobody, or cannot answer, is refused: setup never reads silence as free.
func TestWindowsSetupLocksFailClosed(t *testing.T) {
	state := t.TempDir()
	path := filepath.Join(state, "queue-daemon.lock")
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	unlock, busy, err := tryLock(file)
	if busy || err != nil {
		t.Fatalf("%v, %v", busy, err)
	}
	t.Cleanup(unlock)
	holders := lockHolders
	t.Cleanup(func() { lockHolders = holders })
	for name, answer := range map[string]func(string) ([]int, error){
		"nobody named":      func(string) ([]int, error) { return nil, nil },
		"the list is wrong": func(string) ([]int, error) { return nil, errors.New("the Restart Manager could not start") },
	} {
		lockHolders = answer
		// The probe lock this test holds is on its own handle, so the probe sees it busy, as it would a daemon's.
		locks := windowsSetupLocks(t.TempDir(), state)
		if len(locks) != 1 || locks[0].refusal == nil || !strings.Contains(locks[0].refusal.Error(), "queue-daemon.lock") {
			t.Errorf("%s: %+v", name, locks)
		}
	}
}

// The two answers a shell is built against, written by this code and read by the Windows app's tests and launch check (native/tests/fixtures). The
// machine's temporary profile is replaced by a fixed account's before the comparison, in the form JSON writes it.
func TestWindowsSetupNextContractGolden(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallPrograms(t, f.app)
	state := t.TempDir()
	golden := func(name string, answer setupNextResult) {
		t.Helper()
		body, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		encoded := func(path string) []byte {
			quoted, err := json.Marshal(path)
			if err != nil {
				t.Fatal(err)
			}
			return quoted[1 : len(quoted)-1]
		}
		body = bytes.ReplaceAll(body, encoded(f.app), encoded(`C:\Users\queue-account\AppData\Local\Programs\Agent Queue`))
		var indented bytes.Buffer
		if err := json.Indent(&indented, body, "", "  "); err != nil {
			t.Fatal(err)
		}
		indented.WriteByte('\n')
		path := filepath.Join("../../native/tests/fixtures", name)
		if *updateStatusContract {
			if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
			t.Errorf("%s is stale (%v). Regenerate it on Windows with: go test -p 2 ./internal/backend -run '^%s$' -update%s", path, err, t.Name(), firstDifference(got, indented.Bytes()))
		}
	}
	golden("setup-next-windows-none.json", windowsSetupAnswer(f.app, state))
	// A program with a second name is unsound in a way whose words do not depend on the machine.
	if err := os.Link(filepath.Join(f.app, "agent-remote.exe"), filepath.Join(f.root, "second")); err != nil {
		t.Fatal(err)
	}
	golden("setup-next-windows-ask.json", windowsSetupAnswer(f.app, state))
}
