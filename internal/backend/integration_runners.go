package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// integrationRunner is one agent harness whose instruction file this app can manage.
type integrationRunner struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	InstructionFile string `json:"instructionFile"`
	HomeVariable    string `json:"homeVariable,omitempty"`
	// ProcessPatterns match executable paths of the harness's sessions, for the
	// resource hog list. "*" matches any run of characters, slashes included.
	ProcessPatterns []string `json:"processPatterns,omitempty"`

	// Built-in only: default directory under the user's home, an override file that takes
	// precedence when nonempty, and the harness's instruction size budget (0 means none).
	directory string
	override  string
	maxBytes  int
}

var integrationBuiltinRunners = []integrationRunner{
	{ID: "codex", Name: "Codex", InstructionFile: "AGENTS.md", HomeVariable: "CODEX_HOME", directory: ".codex", override: "AGENTS.override.md", maxBytes: integrationCodexMaxBytes,
		ProcessPatterns: []string{"codex", "*/bin/codex", "*/codex/codex"}},
	{ID: "claude", Name: "Claude Code", InstructionFile: "CLAUDE.md", HomeVariable: "CLAUDE_CONFIG_DIR", directory: ".claude",
		ProcessPatterns: []string{"*/claude/versions/*", "claude", "*/bin/claude"}},
}

const (
	processPatternCount  = 16
	processPatternLength = 256

	processPatternLiterals = 3
)

func validProcessPatterns(p []string) error {
	if p != nil && (len(p) == 0 || len(p) > processPatternCount) {
		return fmt.Errorf("processPatterns must list 1 to %d patterns", processPatternCount)
	}
	for _, pattern := range p {
		// A pattern that is mostly wildcards would claim unrelated processes.
		literals := 0
		for _, r := range pattern {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				literals++
			}
		}
		if literals < processPatternLiterals || utf8.RuneCountInString(pattern) > processPatternLength || strings.IndexFunc(pattern, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fmt.Errorf("each processPatterns entry must be 1 to %d printable characters with at least %d letters or digits", processPatternLength, processPatternLiterals)
		}
	}
	return nil
}

var integrationRunnerID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func integrationRegistryPath() string {
	return filepath.Join(integrationHome(), ".config/agent-heavy/runners.json")
}

// integrationRegistryErrorID labels the registry error row. The runner id pattern cannot match it.
const integrationRegistryErrorID = "runners.json"

// integrationRunners returns the built-in runners followed by the user's registry entries.
// Any registry error returns only the built-ins plus the error: entries load all or nothing.
func integrationRunners() ([]integrationRunner, error) {
	builtins := append([]integrationRunner{}, integrationBuiltinRunners...)
	entries, err := integrationRegistryEntries(builtins)
	if err != nil {
		return builtins, err
	}
	return append(builtins, entries...), nil
}

func integrationRegistryEntries(builtins []integrationRunner) ([]integrationRunner, error) {
	data, _, err := integrationReadPath(integrationRegistryPath())
	if err != nil {
		return nil, integrationRegistryReadError(err)
	}
	if data == nil {
		return nil, nil
	}
	var entries []integrationRunner
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil || entries == nil {
		return nil, errors.New("runners.json must be a JSON array of runner entries with only id, name, instructionFile, homeVariable and processPatterns")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("runners.json has data after the JSON array")
	}
	seen := map[string]bool{}
	reserved := map[string]bool{"HOME": true}
	targets := map[string]bool{}
	for _, runner := range builtins {
		seen[runner.ID] = true
		reserved[runner.HomeVariable] = true
		for _, path := range runner.fixedTargets() {
			targets[strings.ToLower(path)] = true
		}
	}
	for _, entry := range entries {
		if err := entry.validate(reserved); err != nil {
			return nil, fmt.Errorf("runners.json entry %q: %w", entry.ID, err)
		}
		if seen[entry.ID] {
			return nil, fmt.Errorf("runners.json id %q is duplicated or built in", entry.ID)
		}
		seen[entry.ID] = true
		// An entry that shares a built-in's file (or another entry's) would fight over one marked block.
		if path, err := entry.target(); err == nil {
			// shortcut: case-folded keys assume a case-insensitive volume (the macOS default) everywhere.
			key := strings.ToLower(path)
			if targets[key] {
				return nil, fmt.Errorf("runners.json entry %q: instructionFile resolves to %s, which another runner already manages", entry.ID, path)
			}
			targets[key] = true
		}
	}
	return entries, nil
}

// fixedTargets lists every file a built-in runner can manage, without reading the filesystem.
func (runner integrationRunner) fixedTargets() []string {
	home, configured := os.LookupEnv(runner.HomeVariable)
	homes := []string{filepath.Join(integrationHome(), runner.directory)}
	if configured && filepath.IsAbs(home) {
		homes = append(homes, filepath.Clean(home))
	}
	var paths []string
	for _, home := range homes {
		paths = append(paths, filepath.Join(home, filepath.Base(runner.InstructionFile)))
		if runner.override != "" {
			paths = append(paths, filepath.Join(home, runner.override))
		}
	}
	return paths
}

// integrationRegistryReadError words the shared safe reader's errors for runners.json.
func integrationRegistryReadError(err error) error {
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		for directory := filepath.Dir(integrationRegistryPath()); directory != "/" && directory != "."; directory = filepath.Dir(directory) {
			if info, statErr := os.Lstat(directory); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("runners.json cannot be read: directory %s is a symlink; the registry must live in real directories (replace the link or move runners.json)", directory)
			}
		}
		return fmt.Errorf("runners.json cannot be read: a directory on the path to %s is not a real directory", integrationRegistryPath())
	}
	message := err.Error()
	for from, to := range map[string]string{
		"Instructions must be a regular, single-link file owned by you":                 "runners.json must be a regular, single-link file owned by you",
		"Instructions must not be group/world-writable":                                 "runners.json must not be group/world-writable (try chmod 600)",
		"Instructions exceed the 1 MiB safety limit":                                    "runners.json exceeds the 1 MiB limit",
		"Instructions changed during inspection; retry after the other editor finishes": "runners.json changed during inspection; retry after the other editor finishes",
		"Instructions have a non-owned or non-directory parent":                         "the runners.json directory path has a non-owned or non-directory parent",
		"Instructions have a group/world-writable parent":                               "the runners.json directory path has a group/world-writable parent",
		"Instructions directory must be owned by you and not group/world-writable":      "the runners.json directory must be owned by you and not group/world-writable",
	} {
		if message == from {
			return errors.New(to)
		}
	}
	return err
}

var integrationHomeVariable = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func (runner integrationRunner) validate(reservedVariables map[string]bool) error {
	if !integrationRunnerID.MatchString(runner.ID) {
		return errors.New("id must start with a lowercase letter and use lowercase letters, digits and hyphens, at most 32 characters")
	}
	if runner.Name == "" || utf8.RuneCountInString(runner.Name) > 64 || strings.IndexFunc(runner.Name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return errors.New("name must be 1 to 64 printable characters")
	}
	if runner.HomeVariable != "" && (!integrationHomeVariable.MatchString(runner.HomeVariable) || reservedVariables[runner.HomeVariable]) {
		return errors.New("homeVariable must be an environment variable name other than HOME and the built-in runners' variables")
	}
	file := runner.InstructionFile
	if file == "" || file != filepath.Clean(file) || strings.HasPrefix(file, "~") || !strings.HasSuffix(filepath.Base(file), ".md") || strings.Contains(file, "..") {
		return errors.New("instructionFile must be a cleaned path without '..' or a leading '~', ending in a .md file name")
	}
	return validProcessPatterns(runner.ProcessPatterns)
}

func integrationLookup(id string) (integrationRunner, error) {
	runners, err := integrationRunners()
	for _, runner := range runners {
		if runner.ID == id {
			return runner, nil
		}
	}
	if err != nil {
		return integrationRunner{}, err
	}
	return integrationRunner{}, errors.New("Unknown agent runner")
}
