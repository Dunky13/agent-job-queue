// Package paths resolves where Agent Queue keeps its state, data and
// configuration (ADR 0016). macOS keeps fixed locations under the home
// directory. Linux reads one record, paths.json, that the first setup wrote at
// a fixed location under the home directory of the user's passwd entry, so a
// path never depends on which environment a process happens to see.
package paths

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

const (
	// RecordName is the record's file name, kept in the fixed state location.
	RecordName    = "paths.json"
	recordVersion = 1
	recordLimit   = 64 * 1024
)

// ErrNoRecord marks a missing or unusable paths record. Its text tells the
// operator what to do, because commands never fall back to the XDG variables.
var ErrNoRecord = errors.New("Agent Queue has no valid paths record; open Agent Queue to finish setup")

// Paths are the directories the backend uses.
type Paths struct{ State, Data, Config string }

type record struct {
	Version int    `json:"version"`
	State   string `json:"state"`
	Data    string `json:"data"`
	Config  string `json:"config"`
}

// environment is everything resolution reads, so tests can supply it.
type environment struct {
	goos string
	home string
	// fixedWithoutRecord uses the fixed layout when no record exists. It is
	// only ever true inside a test binary, and a test binary can opt out with
	// AGENT_HEAVY_TEST_REQUIRE_RECORD=1 to see the fail-closed behavior.
	fixedWithoutRecord bool
	getenv             func(string) string
	uid                int
}

func fixed(home string) Paths {
	return Paths{
		State:  filepath.Join(home, ".local/state/agent-heavy"),
		Data:   filepath.Join(home, ".local/share/agent-heavy"),
		Config: filepath.Join(home, ".config/agent-heavy"),
	}
}

// Home is the home directory. On Linux it comes from the passwd entry, never
// from $HOME. Test binaries use $HOME instead, so tests never reach the real
// home; testing.Testing is false in every release binary, which makes this
// override unreachable there.
func Home() (string, error) {
	if runtime.GOOS != "linux" || testing.Testing() {
		return os.UserHomeDir()
	}
	entry, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", fmt.Errorf("Cannot find the home directory in the passwd entry: %w", err)
	}
	if !filepath.IsAbs(entry.HomeDir) || filepath.Clean(entry.HomeDir) != entry.HomeDir {
		return "", errors.New("The passwd home directory is not an absolute path")
	}
	return entry.HomeDir, nil
}

func processEnvironment() (environment, error) {
	home, err := Home()
	if err != nil {
		return environment{}, err
	}
	return environment{goos: runtime.GOOS, home: home, fixedWithoutRecord: testing.Testing() && os.Getenv("AGENT_HEAVY_TEST_REQUIRE_RECORD") != "1", getenv: os.Getenv, uid: os.Getuid()}, nil
}

// RecordPath is the fixed location of the record under home.
func RecordPath(home string) string {
	return filepath.Join(home, ".local/state/agent-heavy", RecordName)
}

// Load resolves the paths without the AGENT_HEAVY_STATE and AGENT_HEAVY_CONFIG
// overrides. Those apply in State and ConfigFile.
func Load() (Paths, error) {
	env, err := processEnvironment()
	if err != nil {
		return Paths{}, err
	}
	return env.load()
}

func (e environment) load() (Paths, error) {
	if e.goos != "linux" {
		return fixed(e.home), nil
	}
	p, err := readRecord(RecordPath(e.home), e.uid)
	if errors.Is(err, os.ErrNotExist) && e.fixedWithoutRecord {
		return fixed(e.home), nil
	}
	return p, err
}

// State is the state directory. AGENT_HEAVY_STATE has precedence over the
// record, so a test or an operator can point one process at another state
// directory. It covers the state directory only, never the data directory.
func State() (string, error) {
	if value := os.Getenv("AGENT_HEAVY_STATE"); value != "" {
		return value, nil
	}
	p, err := Load()
	return p.State, err
}

// Data is the data directory, where the installation lives. It has no
// override: AGENT_HEAVY_STATE moving the installation root would let a state
// override redirect which binaries the update and ownership checks trust.
func Data() (string, error) {
	p, err := Load()
	return p.Data, err
}

// ConfigFile is the queue configuration file; AGENT_HEAVY_CONFIG names it
// directly and has precedence over the record.
func ConfigFile() (string, error) {
	if value := os.Getenv("AGENT_HEAVY_CONFIG"); value != "" {
		return value, nil
	}
	p, err := Load()
	return filepath.Join(p.Config, "pueue.yml"), err
}

// readRecord reads and strictly decodes the record. A missing file wraps
// os.ErrNotExist and also ErrNoRecord; anything else unusable is ErrNoRecord.
func readRecord(path string, uid int) (Paths, error) {
	data, err := readPrivate(path, uid)
	if errors.Is(err, os.ErrNotExist) {
		return Paths{}, fmt.Errorf("%w: %w", ErrNoRecord, os.ErrNotExist)
	}
	if err != nil {
		return Paths{}, fmt.Errorf("%w: %v", ErrNoRecord, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var r record
	if err := decoder.Decode(&r); err != nil {
		return Paths{}, fmt.Errorf("%w: %v", ErrNoRecord, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Paths{}, fmt.Errorf("%w: trailing data", ErrNoRecord)
	}
	if r.Version != recordVersion {
		return Paths{}, fmt.Errorf("%w: unknown version", ErrNoRecord)
	}
	for _, directory := range []string{r.State, r.Data, r.Config} {
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
			return Paths{}, fmt.Errorf("%w: paths must be absolute and clean", ErrNoRecord)
		}
	}
	return Paths{State: r.State, Data: r.Data, Config: r.Config}, nil
}

// xdgDirectory applies the specification: a relative value is invalid and ignored.
func (e environment) xdgDirectory(variable, fallback string) string {
	if value := e.getenv(variable); filepath.IsAbs(value) && filepath.Clean(value) == value {
		return filepath.Join(value, "agent-heavy")
	}
	return filepath.Join(e.home, fallback, "agent-heavy")
}

// EnsureRecord is the first setup's step: it resolves the XDG variables once
// and writes the record. An existing record is kept unchanged (it is only
// checked), so later setups and other environments cannot move the paths.
// macOS has no record.
func EnsureRecord() (Paths, error) {
	env, err := processEnvironment()
	if err != nil {
		return Paths{}, err
	}
	return env.ensure()
}

func (e environment) ensure() (Paths, error) {
	if e.goos != "linux" {
		return fixed(e.home), nil
	}
	path := RecordPath(e.home)
	if _, err := os.Lstat(path); err == nil {
		return readRecord(path, e.uid)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Paths{}, err
	}
	p := Paths{
		State:  e.xdgDirectory("XDG_STATE_HOME", ".local/state"),
		Data:   e.xdgDirectory("XDG_DATA_HOME", ".local/share"),
		Config: e.xdgDirectory("XDG_CONFIG_HOME", ".config"),
	}
	data, err := json.Marshal(record{recordVersion, p.State, p.Data, p.Config})
	if err != nil {
		return Paths{}, err
	}
	if err := writeExclusive(path, data); errors.Is(err, os.ErrExist) {
		// Another first setup won the race; its record stands.
		return readRecord(path, e.uid)
	} else if err != nil {
		return Paths{}, err
	}
	return p, nil
}

// RuntimeDirectory is the fixed per-user socket directory on Linux:
// /run/user/<uid>/agent-heavy, found from the user ID and never from
// $XDG_RUNTIME_DIR. It is empty on other platforms.
func RuntimeDirectory() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	return runtimeDirectory("/run/user", os.Getuid())
}

func runtimeDirectory(root string, uid int) string {
	if uid < 0 || uid > math.MaxInt32 {
		return ""
	}
	return filepath.Join(root, strconv.Itoa(uid), "agent-heavy")
}

// DataFor is the data directory for callers that carry their own home
// directory: the fixed layout under home on macOS, the record on Linux.
func DataFor(home string) (string, error) {
	env, err := processEnvironment()
	if err != nil {
		return "", err
	}
	env.home = home
	p, err := env.load()
	return p.Data, err
}

// SocketDirectory is where the daemon socket lives. On Linux it is the fixed
// per-user runtime directory; test binaries and macOS keep it under the state
// directory, because tests start many daemons that cannot share one path.
func SocketDirectory(state string) string {
	if directory := RuntimeDirectory(); directory != "" && !testing.Testing() {
		return directory
	}
	return filepath.Join(state, "run")
}

// UsesRuntimeDirectory reports whether SocketDirectory is the fixed Linux one.
func UsesRuntimeDirectory(state string) bool { return SocketDirectory(state) == RuntimeDirectory() }
