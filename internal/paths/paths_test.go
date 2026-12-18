//go:build unix

package paths

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func linuxEnvironment(t *testing.T, vars map[string]string) environment {
	t.Helper()
	return environment{goos: "linux", home: t.TempDir(), uid: os.Getuid(), getenv: func(name string) string { return vars[name] }}
}

func writeRecord(t *testing.T, e environment, content string, mode os.FileMode) string {
	t.Helper()
	path := RecordPath(e.home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

const validRecord = `{"version":1,"state":"/s/agent-heavy","data":"/d/agent-heavy","config":"/c/agent-heavy"}`

func TestRecordIsReadStrictly(t *testing.T) {
	e := linuxEnvironment(t, nil)
	writeRecord(t, e, validRecord, 0o600)
	p, err := e.load()
	if err != nil || p != (Paths{"/s/agent-heavy", "/d/agent-heavy", "/c/agent-heavy"}) {
		t.Fatalf("valid record: %v %v", p, err)
	}
	for name, content := range map[string]string{
		"unknown key":      `{"version":1,"state":"/s","data":"/d","config":"/c","extra":"/x"}`,
		"unknown version":  `{"version":2,"state":"/s","data":"/d","config":"/c"}`,
		"missing field":    `{"version":1,"state":"/s","data":"/d"}`,
		"relative path":    `{"version":1,"state":"s","data":"/d","config":"/c"}`,
		"unclean path":     `{"version":1,"state":"/s/../x","data":"/d","config":"/c"}`,
		"trailing data":    validRecord + `{}`,
		"duplicate key":    `{"version":1,"state":"/s","state":"/t","data":"/d","config":"/c"}`,
		"other spelling":   `{"version":1,"State":"/s","data":"/d","config":"/c"}`,
		"not an object":    `[]`,
		"malformed":        `{"version":1,`,
		"oversized record": `{"version":1,"state":"/` + strings.Repeat("a", recordLimit) + `","data":"/d","config":"/c"}`,
	} {
		e := linuxEnvironment(t, nil)
		writeRecord(t, e, content, 0o600)
		if _, err := e.load(); !errors.Is(err, ErrNoRecord) {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
}

func TestRecordFailsClosed(t *testing.T) {
	e := linuxEnvironment(t, map[string]string{"XDG_STATE_HOME": "/elsewhere"})
	if _, err := e.load(); !errors.Is(err, ErrNoRecord) || !strings.Contains(err.Error(), "open Agent Queue") {
		t.Fatalf("a missing record must fail closed and never read the XDG variables: %v", err)
	}
	path := writeRecord(t, e, validRecord, 0o644)
	if _, err := e.load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("a record other users can read was accepted: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	other := e
	other.uid = os.Getuid() + 1
	if _, err := other.load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("a record owned by another user was accepted: %v", err)
	}
	target := filepath.Join(e.home, "target.json")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("a symlinked record was accepted: %v", err)
	}
}

func TestTestBinaryUsesFixedLayoutOnlyWithoutRecord(t *testing.T) {
	e := linuxEnvironment(t, nil)
	e.fixedWithoutRecord = true
	p, err := e.load()
	if err != nil || p != fixed(e.home) {
		t.Fatalf("test fallback: %v %v", p, err)
	}
	writeRecord(t, e, `{"version":2}`, 0o600)
	if _, err := e.load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("a bad record must still fail in a test binary: %v", err)
	}
}

func TestFirstSetupWritesTheRecordOnce(t *testing.T) {
	e := linuxEnvironment(t, map[string]string{"XDG_STATE_HOME": "/xdg/state", "XDG_DATA_HOME": "relative", "XDG_CONFIG_HOME": ""})
	p, err := e.ensure()
	want := Paths{"/xdg/state/agent-heavy", filepath.Join(e.home, ".local/share/agent-heavy"), filepath.Join(e.home, ".config/agent-heavy")}
	if err != nil || p != want {
		t.Fatalf("first setup: %v %v", p, err)
	}
	info, err := os.Lstat(RecordPath(e.home))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode: %v %v", info, err)
	}
	// A later setup in another environment keeps the record.
	e.getenv = func(name string) string { return map[string]string{"XDG_STATE_HOME": "/other"}[name] }
	if again, err := e.ensure(); err != nil || again != want {
		t.Fatalf("later setup changed the record: %v %v", again, err)
	}
	if loaded, err := e.load(); err != nil || loaded != want {
		t.Fatalf("load: %v %v", loaded, err)
	}
}

func TestMacOSIsFixedAndReadsNoXDG(t *testing.T) {
	e := environment{goos: "darwin", home: "/vol/user", getenv: func(string) string { return "/xdg" }}
	for name, call := range map[string]func() (Paths, error){"load": e.load, "ensure": e.ensure} {
		if p, err := call(); err != nil || p != fixed("/vol/user") || p.State != "/vol/user/.local/state/agent-heavy" || p.Data != "/vol/user/.local/share/agent-heavy" {
			t.Errorf("%s: %v %v", name, p, err)
		}
	}
}

func TestOverridesKeepPrecedenceAndSkipTheRecord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENT_HEAVY_STATE", "/override/state")
	t.Setenv("AGENT_HEAVY_CONFIG", "/override/pueue.yml")
	if state, err := State(); err != nil || state != "/override/state" {
		t.Fatalf("state: %q %v", state, err)
	}
	if config, err := ConfigFileOr("/fallback/pueue.yml"); err != nil || config != "/override/pueue.yml" {
		t.Fatalf("config: %q %v", config, err)
	}
	// The state override never moves the data directory.
	data, err := Data()
	if err != nil || !strings.HasSuffix(data, ".local/share/agent-heavy") {
		t.Fatalf("data: %q %v", data, err)
	}
}

func TestRuntimeDirectoryComesFromTheUserID(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/somewhere/else")
	if got := runtimeDirectory("/run/user", 1000); got != "/run/user/1000/agent-heavy" {
		t.Fatal(got)
	}
	if runtimeDirectory("/run/user", -1) != "" {
		t.Fatal("a negative user ID must give no directory")
	}
}

func TestRecordRefusesAHardLink(t *testing.T) {
	e := linuxEnvironment(t, nil)
	path := writeRecord(t, e, validRecord, 0o600)
	if err := os.Link(path, filepath.Join(e.home, "second-name")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.load(); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("a record with two links was accepted: %v", err)
	}
}

func TestReadPrivateFileChecks(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if data, err := ReadPrivateFile(write("ok", "abc", 0o600), 3); err != nil || string(data) != "abc" {
		t.Fatalf("private file: %q %v", data, err)
	}
	if _, err := ReadPrivateFile(write("big", "abcd", 0o600), 3); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
	if _, err := ReadPrivateFile(write("open", "a", 0o640), 3); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("group readable: %v", err)
	}
	if _, err := ReadPrivateFile(dir, 3); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("a directory: %v", err)
	}
}

func TestFirstSetupSurvivesACrashAndARace(t *testing.T) {
	e := linuxEnvironment(t, nil)
	path := RecordPath(e.home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// A crash before the link leaves only a temporary file, which blocks nothing.
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".paths.json.dead.tmp"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ensure(); err != nil {
		t.Fatalf("setup after a crashed one: %v", err)
	}
	// Losing the race to another first setup keeps its record.
	if err := writeExclusive(path, []byte("{}"), os.Getuid()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("a second writer replaced the record: %v", err)
	}
	if p, err := e.load(); err != nil || p.State == "" {
		t.Fatalf("the first record must stand: %v %v", p, err)
	}
}

func TestSocketDirectoryBelongsToTheRecordedState(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the runtime directory exists on Linux only")
	}
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HEAVY_TEST_RUNTIME_ROOT", root)
	t.Setenv("AGENT_HEAVY_TEST_REQUIRE_RECORD", "1")
	recorded := filepath.Join(home, "state/agent-heavy")
	writeRecord(t, environment{home: home}, `{"version":1,"state":"`+recorded+`","data":"`+home+`/d","config":"`+home+`/c"}`, 0o600)
	want := filepath.Join(root, strconv.Itoa(os.Getuid()), "agent-heavy")
	if got := SocketDirectory(recorded); got != want {
		t.Fatalf("recorded state: %q", got)
	}
	// The recorded directory named through a symlink is still the recorded queue.
	link := filepath.Join(home, "link")
	if err := os.MkdirAll(recorded, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(recorded, link); err != nil {
		t.Fatal(err)
	}
	if got := SocketDirectory(link); got != want {
		t.Fatalf("a symlink to the recorded state: %q", got)
	}
	// AGENT_HEAVY_STATE elsewhere is its own queue, with its own socket.
	other := filepath.Join(home, "other")
	if got := SocketDirectory(other); got != filepath.Join(other, "run") {
		t.Fatalf("overridden state: %q", got)
	}
}

// TestConcurrentFirstSetupsAllSucceed starts many first setups at once, in this
// process and in others. Every one must return the same record, and the record
// must end with a single link.
func TestConcurrentFirstSetupsAllSucceed(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(map[bool]string{false: "rename", true: "link fallback"}[link], func(t *testing.T) {
			forceLink = link
			t.Cleanup(func() { forceLink = false })
			concurrentSetups(t)
		})
	}
}

func concurrentSetups(t *testing.T) {
	for round := 0; round < 100; round++ {
		e := linuxEnvironment(t, map[string]string{"XDG_STATE_HOME": "/xdg/state"})
		var wait sync.WaitGroup
		results := make([]error, 8)
		paths := make([]Paths, 8)
		for i := range results {
			wait.Add(1)
			go func() {
				defer wait.Done()
				paths[i], results[i] = e.ensure()
			}()
		}
		wait.Wait()
		for i, err := range results {
			if err != nil || paths[i] != paths[0] {
				t.Fatalf("round %d setup %d: %v %v", round, i, paths[i], err)
			}
		}
		if _, err := e.load(); err != nil {
			t.Fatalf("round %d: the record is unusable afterwards: %v", round, err)
		}
	}
}

func TestConcurrentFirstSetupProcessesAllSucceed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("first setup writes the record on Linux only, and 120 processes cost 20 s on macOS")
	}
	if os.Getenv("AGENT_HEAVY_PATHS_ENSURE_HELPER") != "" {
		return
	}
	for round := 0; round < 20; round++ {
		home := t.TempDir()
		var commands []*exec.Cmd
		for range 6 {
			command := exec.Command(os.Args[0], "-test.run=^TestHelperFirstSetup$")
			command.Env = append(os.Environ(), "AGENT_HEAVY_PATHS_ENSURE_HELPER="+home, "HOME="+home, "XDG_STATE_HOME="+home+"/xdg")
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			commands = append(commands, command)
		}
		for _, command := range commands {
			if err := command.Wait(); err != nil {
				t.Fatalf("round %d: a first setup process failed: %v", round, err)
			}
		}
	}
}

func TestHelperFirstSetup(t *testing.T) {
	if os.Getenv("AGENT_HEAVY_PATHS_ENSURE_HELPER") == "" {
		t.Skip("helper process")
	}
	if runtime.GOOS != "linux" {
		return
	}
	if _, err := EnsureRecord(); err != nil {
		t.Fatal(err)
	}
}

// A crash between linking and removing the temporary name leaves two links; the
// next setup repairs it instead of failing forever.
func TestFirstSetupRepairsACrashLeftoverRecord(t *testing.T) {
	e := linuxEnvironment(t, nil)
	path := writeRecord(t, e, validRecord, 0o600)
	stray := filepath.Join(filepath.Dir(path), ".paths.json.deadbeef.tmp")
	if err := os.Link(path, stray); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(filepath.Dir(path), ".paths.json.old.tmp")
	if err := os.WriteFile(old, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	longAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, longAgo, longAgo); err != nil {
		t.Fatal(err)
	}
	if p, err := e.ensure(); err != nil || p.State != "/s/agent-heavy" {
		t.Fatalf("setup after a crash: %v %v", p, err)
	}
	for _, name := range []string{stray, old} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("%s was not cleaned up: %v", name, err)
		}
	}
}

func TestStateOverrideMustBeAbsoluteAndClean(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, value := range []string{"relative/state", "/abs/state/", "/abs/../state", "/abs//state"} {
		t.Setenv("AGENT_HEAVY_STATE", value)
		if _, err := State(); err == nil {
			t.Errorf("AGENT_HEAVY_STATE=%q was accepted", value)
		}
	}
}

// A file replaced by rename after it was opened has no names left (link count
// 0) but holds a complete older version. The hook replaces it at chosen moments.
func TestReadPrivateFileReopensAReplacedFile(t *testing.T) {
	setup := func(t *testing.T) (string, func(version int)) {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		replace := func(version int) {
			temporary := filepath.Join(dir, ".next")
			if err := os.WriteFile(temporary, []byte(strconv.Itoa(version)), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(temporary, path); err != nil {
				t.Fatal(err)
			}
		}
		replace(0)
		t.Cleanup(func() { afterOpen = nil })
		return path, replace
	}
	t.Run("one replacement returns the new content", func(t *testing.T) {
		path, replace := setup(t)
		afterOpen = func(attempt int) {
			if attempt == 0 {
				replace(1)
			}
		}
		if data, err := ReadPrivateFile(path, 16); err != nil || string(data) != "1" {
			t.Fatalf("%q %v", data, err)
		}
	})
	t.Run("endless replacement returns the fifth snapshot", func(t *testing.T) {
		path, replace := setup(t)
		afterOpen = func(attempt int) { replace(attempt + 1) }
		if data, err := ReadPrivateFile(path, 16); err != nil || string(data) != "4" {
			t.Fatalf("%q %v", data, err)
		}
	})
	t.Run("removal reports not found", func(t *testing.T) {
		path, _ := setup(t)
		afterOpen = func(attempt int) {
			if attempt == 0 {
				os.Remove(path)
			}
		}
		if _, err := ReadPrivateFile(path, 16); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%v", err)
		}
	})
}

func TestRecordDirectoryMustBePrivate(t *testing.T) {
	e := linuxEnvironment(t, nil)
	directory := filepath.Dir(RecordPath(e.home))
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ensure(); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("setup used a record directory others can enter: %v", err)
	}
}
