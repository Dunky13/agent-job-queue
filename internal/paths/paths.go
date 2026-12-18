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
	"time"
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

// ErrUnsafe and ErrTooLarge are what ReadPrivateFile reports; callers word them.
var (
	ErrUnsafe   = errors.New("unsafe private file")
	ErrTooLarge = errors.New("private file exceeds the size limit")
)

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

// LoadFor is Load for a caller that carries its own home directory.
func LoadFor(home string) (Paths, error) {
	env, err := processEnvironment()
	if err != nil {
		return Paths{}, err
	}
	env.home = home
	return env.load()
}

// StateOr is the state directory: AGENT_HEAVY_STATE when set, which has
// precedence over the record, else fallback, the platform's own directory. The
// override covers the state directory only, never the data directory, and must
// be absolute and clean so one directory is never named two ways.
func StateOr(fallback string) (string, error) {
	if value := os.Getenv("AGENT_HEAVY_STATE"); value != "" {
		if !filepath.IsAbs(value) || filepath.Clean(value) != value {
			return "", errors.New("AGENT_HEAVY_STATE must be an absolute, clean path")
		}
		return value, nil
	}
	return fallback, nil
}

// State is StateOr for the record's directory.
func State() (string, error) {
	p, err := Load()
	if err != nil {
		return "", err
	}
	return StateOr(p.State)
}

// Data is the data directory, where the installation lives. It has no
// override: AGENT_HEAVY_STATE moving the installation root would let a state
// override redirect which binaries the update and ownership checks trust.
func Data() (string, error) {
	p, err := Load()
	return p.Data, err
}

// ConfigFileOr is the queue configuration file: AGENT_HEAVY_CONFIG names it
// directly and has precedence, else fallback.
func ConfigFileOr(fallback string) (string, error) {
	if value := os.Getenv("AGENT_HEAVY_CONFIG"); value != "" {
		return value, nil
	}
	return fallback, nil
}

// readRecord reads and strictly decodes the record. A missing file wraps
// os.ErrNotExist and also ErrNoRecord; anything else unusable is ErrNoRecord.
func readRecord(path string, uid int) (Paths, error) {
	data, err := readPrivate(path, uid, recordLimit)
	if errors.Is(err, os.ErrNotExist) {
		return Paths{}, fmt.Errorf("%w: %w", ErrNoRecord, os.ErrNotExist)
	}
	if err != nil {
		return Paths{}, fmt.Errorf("%w: %v", ErrNoRecord, err)
	}
	r, err := decodeRecord(data)
	if err != nil {
		return Paths{}, fmt.Errorf("%w: %v", ErrNoRecord, err)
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

// decodeRecord accepts exactly the four known keys, spelled exactly, once each.
// encoding/json alone would also take a duplicate key or "State" for "state".
func decodeRecord(data []byte) (record, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if first, err := decoder.Token(); err != nil || first != json.Delim('{') {
		return record{}, errors.New("not an object")
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		key, err := decoder.Token()
		name, isString := key.(string)
		if err != nil || !isString {
			return record{}, errors.New("malformed")
		}
		if _, seen := fields[name]; seen {
			return record{}, errors.New("duplicate key " + name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return record{}, err
		}
		fields[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return record{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return record{}, errors.New("trailing data")
	}
	var r record
	for name, target := range map[string]any{"version": &r.Version, "state": &r.State, "data": &r.Data, "config": &r.Config} {
		raw, present := fields[name]
		if !present || json.Unmarshal(raw, target) != nil {
			return record{}, errors.New("missing or invalid " + name)
		}
	}
	if len(fields) != 4 {
		return record{}, errors.New("unknown key")
	}
	return r, nil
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
	if err := repairRecordDirectory(path, e.uid); err != nil {
		return Paths{}, err
	}
	if _, err := os.Lstat(path); err == nil {
		return e.settledRecord(path)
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
	if err := writeExclusive(path, data, e.uid); errors.Is(err, os.ErrExist) {
		// Another first setup won the race; its record stands.
		return e.settledRecord(path)
	} else if err != nil {
		return Paths{}, err
	}
	return p, nil
}

// runtimeRoot is /run/user. Test binaries can point it at a temporary root with
// AGENT_HEAVY_TEST_RUNTIME_ROOT so the production socket path runs end to end.
func runtimeRoot() string {
	if testing.Testing() {
		if root := os.Getenv("AGENT_HEAVY_TEST_RUNTIME_ROOT"); root != "" {
			return root
		}
	}
	return "/run/user"
}

// settledRecord reads a record that another first setup may still be publishing.
// On filesystems without a no-replace rename the winner's record has a second
// name for an instant, which the one-link rule refuses, so a refused read is
// repaired and retried a few times before it counts.
func (e environment) settledRecord(path string) (Paths, error) {
	var p Paths
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if p, err = readRecord(path, e.uid); err == nil {
			return p, nil
		}
		if repairErr := repairRecordDirectory(path, e.uid); repairErr != nil {
			return Paths{}, repairErr
		}
		time.Sleep(20 * time.Millisecond)
	}
	return Paths{}, err
}

// RuntimeDirectory is the fixed per-user socket directory on Linux:
// <runtime root>/<uid>/agent-heavy, found from the user ID and never from
// $XDG_RUNTIME_DIR. It is empty on other platforms.
func RuntimeDirectory() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	return runtimeDirectory(runtimeRoot(), os.Getuid())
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

// SocketDirectory is where the daemon for this state directory listens. The
// fixed Linux runtime directory belongs to the recorded state directory alone.
// A process pointed elsewhere with AGENT_HEAVY_STATE gets its own <state>/run,
// so it neither talks to the recorded daemon nor collides with it. macOS keeps
// <state>/run.
func SocketDirectory(state string) string {
	if directory := RuntimeDirectory(); directory != "" {
		if location, err := Load(); err == nil {
			// Both must exist for the comparison to see through symlinks on a first run.
			_ = os.MkdirAll(location.State, 0o700)
			_ = os.MkdirAll(state, 0o700)
			if sameDirectory(location.State, state) {
				return directory
			}
		}
	}
	return filepath.Join(state, "run")
}

// sameDirectory is true for one directory reached by two names, such as through a
// symlink; directories that do not exist are compared by their cleaned names.
func sameDirectory(a, b string) bool {
	left, leftErr := os.Stat(a)
	right, rightErr := os.Stat(b)
	if leftErr == nil && rightErr == nil {
		return os.SameFile(left, right)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
