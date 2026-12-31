//go:build windows

package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
		{"a holder still exiting", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", exiting: true, who: "agent-heavy.exe (process 7)"}}}, `{"schemaVersion":1,"action":"wait","reason":"A queue process of the previous start is still exiting: agent-heavy.exe (process 7). If it does not end by itself, quit it in Task Manager."}`},
		{"an issue with the installation", windowsSetupFacts{report: issue}, `{"schemaVersion":1,"action":"ask","reason":"Agent Queue has a file that cannot be verified","issues":[{"id":"app-file","title":"Agent Queue has a file that cannot be verified","detail":"agent-heavy.exe: gone","actions":[{"id":"download-release","title":"Download current release","destructive":false}]}]}`},
		{"an issue and an exiting holder", windowsSetupFacts{report: issue, locks: []setupLock{{name: "queue-daemon.lock", exiting: true}}}, `{"schemaVersion":1,"action":"ask","reason":"Agent Queue has a file that cannot be verified","issues":[{"id":"app-file","title":"Agent Queue has a file that cannot be verified","detail":"agent-heavy.exe: gone","actions":[{"id":"download-release","title":"Download current release","destructive":false}]}]}`},
		{"a holder that is refused", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", refusal: errors.New("An unowned queue process holds queue-daemon.lock; setup refused: holder 7 runs C:\\x.exe")}}},
			`{"schemaVersion":1,"action":"ask","reason":"Review the running queue process","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"An unowned queue process holds queue-daemon.lock; setup refused: holder 7 runs C:\\x.exe Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","actions":[]}]}`},
		{"a refusal outranks an exiting holder", windowsSetupFacts{report: empty, locks: []setupLock{{name: "queue-daemon.lock", exiting: true}, {name: "remote\\supervisor.lock", refusal: errors.New("nope")}}},
			`{"schemaVersion":1,"action":"ask","reason":"Review the running queue process","issues":[{"id":"queue-holder","title":"Review the running queue process","detail":"nope Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again.","actions":[]}]}`},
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

// A lock nothing holds, and a lock file that is not there, are free. A held one is busy, and the probe leaves it as it was and never creates the file.
func TestWindowsSetupLockBusy(t *testing.T) {
	state := t.TempDir()
	path := filepath.Join(state, "queue-daemon.lock")
	if busy, err := setupLockBusy(path); busy || err != nil {
		t.Fatalf("a missing lock file is busy=%v, %v", busy, err)
	}
	if _, err := os.Lstat(path); err == nil {
		t.Fatal("the probe created the lock file")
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

// The tests run on a machine that may have a queue of its own: no daemon answers unless a test says so.
func windowsSetupHolderCommand(t *testing.T, command string) {
	t.Helper()
	windowsInstallHook(t, &readProcessArguments, func(int) ([]string, error) { return []string{"agent-heavy.exe", command}, nil })
}

func windowsSetupNoDaemon(t *testing.T) {
	t.Helper()
	windowsInstallHook(t, &daemonServes, func() bool { return false })
}

// The lock holders as real processes: the Restart Manager names the processes that have the file open, and the holder state
// classifies the queue programs among them against the installation (ADR 0015).
func TestWindowsSetupLocksFollowTheHolder(t *testing.T) {
	windowsSetupNoDaemon(t)
	t.Run("a daemon still exiting is a wait, renamed or not", func(t *testing.T) {
		state := t.TempDir()
		t.Setenv(holderLockVariable, filepath.Join(state, "queue-daemon.lock"))
		directory, pid := oldDaemon(t, "spawner")
		if holders, err := lockHolders(filepath.Join(state, "queue-daemon.lock")); err != nil || len(holders) != 1 || holders[0] != pid {
			t.Fatalf("the Restart Manager names %v, %v; want only process %d", holders, err, pid)
		}
		// Before the rename it is a helper of an app that is gone: never owned, and a wait while its parent is gone, as the helpers of a killed app are being ended.
		locks := windowsSetupLocks(directory, state)
		if len(locks) != 1 || locks[0].refusal != nil || !locks[0].exiting || locks[0].name != "queue-daemon.lock" {
			t.Fatalf("an orphan under its own name gives %+v", locks)
		}
		if !strings.Contains(locks[0].who, fmt.Sprintf("(process %d)", pid)) || !strings.HasPrefix(locks[0].who, "agent-heavy.exe") {
			t.Fatalf("the exiting holder is named %q, want agent-heavy.exe (process %d)", locks[0].who, pid)
		}
		if err := installAppOwnsHolder(directory, "agent-heavy", pid); err == nil {
			t.Fatal("an orphan is owned")
		}
		renameLikeTheInstaller(t, directory, "agent-heavy")
		locks = windowsSetupLocks(directory, state)
		if len(locks) != 1 || locks[0].refusal != nil || !locks[0].exiting {
			t.Fatalf("a renamed image whose app is gone gives %+v", locks)
		}
		if answer := decideSetupNextWindows(windowsSetupFacts{locks: locks}); answer.Action != setupWait {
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
		// The same holder under another installation's recorded paths is not owned, and with its app running it is no exit: a refusal, once it is still there on a second look.
		if locks := windowsSetupLocks(t.TempDir(), state); len(locks) != 1 || locks[0].refusal == nil || locks[0].exiting {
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
		if locks := windowsSetupLocks(t.TempDir(), t.TempDir()); len(locks) != 0 {
			t.Fatalf("no lock files give %+v", locks)
		}
	})
}

// A refusal needs proof, and clears by itself: a lock that is free on the second look is free, whoever was listed on the first; a listed process that
// is not a queue program, that is gone, or that goes while it is read, is no holder; a holder whose lock is not what is wrong says nothing.
func TestWindowsSetupLocksNeedProofForARefusal(t *testing.T) {
	windowsSetupNoDaemon(t)
	state := t.TempDir()
	path := filepath.Join(state, "queue-daemon.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	locks := func() []setupLock { return windowsSetupLocks(directory, state) }

	t.Run("freed after a stranger was listed", func(t *testing.T) {
		looks := 0
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { looks++; return looks == 1, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return []int{4242}, nil })
		windowsInstallHook(t, &readProcessExecutable, func(int) (string, error) { return filepath.Join(t.TempDir(), "agent-heavy.exe"), nil })
		windowsInstallHook(t, &readProcessStart, func(int) (string, error) { return "then", nil })
		windowsInstallHook(t, &readProcessParent, func(int) (int, error) { return 1, nil })
		windowsSetupHolderCommand(t, "daemon")
		if got := locks(); len(got) != 0 || looks != 2 {
			t.Fatalf("a lock freed on the second look gives %+v after %d looks", got, looks)
		}
	})
	t.Run("freed between the probe and the list", func(t *testing.T) {
		looks := 0
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { looks++; return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return nil, nil })
		if got := locks(); len(got) != 0 {
			t.Fatalf("a lock whose holder left before it was listed gives %+v", got)
		}
	})
	t.Run("nobody is a queue program", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return []int{os.Getpid(), 4242}, nil }) // this process, and one that is not there
		if got := locks(); len(got) != 0 {
			t.Fatalf("openers that are no queue program give %+v", got)
		}
	})
	t.Run("the Restart Manager cannot answer", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return nil, errors.New("the Restart Manager could not start") })
		if got := locks(); len(got) != 0 {
			t.Fatalf("a Restart Manager that cannot answer gives %+v", got)
		}
	})
	t.Run("a lock file that cannot be tried", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return false, errors.New("access denied") })
		if got := locks(); len(got) != 0 {
			t.Fatalf("a lock that cannot be tried gives %+v", got)
		}
	})
	t.Run("a holder that ends while it is walked", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return []int{4242}, nil })
		windowsInstallHook(t, &readProcessExecutable, func(int) (string, error) { return filepath.Join(directory, "agent-heavy.exe"), nil })
		windowsSetupHolderCommand(t, "daemon")
		reads := 0
		windowsInstallHook(t, &readProcessStart, func(int) (string, error) {
			reads++
			if reads > 1 {
				return "", errors.New("the process has exited")
			}
			return "then", nil
		})
		if got := locks(); len(got) != 0 {
			t.Fatalf("a holder that exits while it is read gives %+v", got)
		}
	})
	t.Run("a daemon that answers is adopted, not judged", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &daemonServes, func() bool { return true })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { t.Error("the holders of an adoptable daemon were read"); return nil, nil })
		if got := locks(); len(got) != 0 {
			t.Fatalf("a daemon that answers gives %+v", got)
		}
	})
	t.Run("holders that keep changing prove nothing", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		next := 100
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { next++; return []int{next}, nil })
		windowsInstallHook(t, &readProcessExecutable, func(int) (string, error) { return filepath.Join(t.TempDir(), "agent-heavy.exe"), nil })
		windowsInstallHook(t, &readProcessStart, func(pid int) (string, error) { return fmt.Sprint("start ", pid), nil })
		windowsInstallHook(t, &readProcessParent, func(int) (int, error) { return 1, nil })
		windowsSetupHolderCommand(t, "daemon")
		if got := locks(); len(got) != 0 {
			t.Fatalf("a different stranger on every look gives %+v", got)
		}
	})
	t.Run("a queue command that merely has the file open is no holder", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return []int{4242}, nil })
		windowsInstallHook(t, &readProcessExecutable, func(int) (string, error) { return filepath.Join(t.TempDir(), "agent-heavy.exe"), nil })
		windowsInstallHook(t, &readProcessStart, func(int) (string, error) { return "then", nil })
		windowsInstallHook(t, &readProcessParent, func(int) (int, error) { return 1, nil })
		for name, arguments := range map[string]func(int) ([]string, error){
			"status":                                func(int) ([]string, error) { return []string{"agent-heavy.exe", "status"}, nil },
			"update-gate":                           func(int) ([]string, error) { return []string{"agent-heavy.exe", "update-gate", "run"}, nil },
			"the scheduler under the daemon's lock": func(int) ([]string, error) { return []string{"agent-heavy.exe", "scheduler"}, nil },
			"no arguments":                          func(int) ([]string, error) { return []string{"agent-heavy.exe"}, nil },
			"unreadable":                            func(int) ([]string, error) { return nil, errors.New("access denied") },
		} {
			windowsInstallHook(t, &readProcessArguments, arguments)
			if got := locks(); len(got) != 0 {
				t.Errorf("%s: %+v", name, got)
			}
		}
	})
	t.Run("a stranger that stays is refused", func(t *testing.T) {
		windowsInstallHook(t, &lockBusy, func(string) (bool, error) { return true, nil })
		windowsInstallHook(t, &lockHolders, func(string) ([]int, error) { return []int{4242}, nil })
		windowsInstallHook(t, &readProcessExecutable, func(int) (string, error) { return filepath.Join(t.TempDir(), "agent-heavy.exe"), nil })
		windowsInstallHook(t, &readProcessStart, func(int) (string, error) { return "then", nil })
		windowsInstallHook(t, &readProcessParent, func(int) (int, error) { return 1, nil })
		windowsSetupHolderCommand(t, "daemon")
		got := locks()
		if len(got) != 1 || got[0].refusal == nil || !strings.Contains(got[0].refusal.Error(), "queue-daemon.lock") {
			t.Fatalf("a stranger that stays gives %+v", got)
		}
	})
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
