//go:build unix

package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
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
	if config, err := ConfigFile(); err != nil || config != "/override/pueue.yml" {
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
	if err := writeExclusive(path, []byte("{}")); !errors.Is(err, os.ErrExist) {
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
	if got := SocketDirectory(recorded); got != want || !UsesRuntimeDirectory(recorded) {
		t.Fatalf("recorded state: %q", got)
	}
	// AGENT_HEAVY_STATE elsewhere is its own queue, with its own socket.
	other := filepath.Join(home, "other")
	if got := SocketDirectory(other); got != filepath.Join(other, "run") || UsesRuntimeDirectory(other) {
		t.Fatalf("overridden state: %q", got)
	}
}
