package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// integrationRunner is one agent harness whose instruction file this app can manage.
type integrationRunner struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	InstructionFile string `json:"instructionFile"`
	HomeVariable    string `json:"homeVariable,omitempty"`

	// Built-in only: default directory under the user's home, an override file that takes
	// precedence when nonempty, and the harness's instruction size budget (0 means none).
	directory string
	override  string
	maxBytes  int
}

var integrationBuiltinRunners = []integrationRunner{
	{ID: "codex", Name: "Codex", InstructionFile: "AGENTS.md", HomeVariable: "CODEX_HOME", directory: ".codex", override: "AGENTS.override.md", maxBytes: integrationCodexMaxBytes},
	{ID: "claude", Name: "Claude Code", InstructionFile: "CLAUDE.md", HomeVariable: "CLAUDE_CONFIG_DIR", directory: ".claude"},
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
		return builtins, fmt.Errorf("Runner registry runners.json: %w", err)
	}
	return append(builtins, entries...), nil
}

func integrationRegistryEntries(builtins []integrationRunner) ([]integrationRunner, error) {
	data, _, err := integrationReadPath(integrationRegistryPath())
	if err != nil || data == nil {
		return nil, err
	}
	var entries []integrationRunner
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil || entries == nil {
		return nil, errors.New("must be a JSON array of runner entries with only id, name, instructionFile and homeVariable")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("has data after the JSON array")
	}
	seen := map[string]bool{}
	reserved := map[string]bool{"HOME": true}
	for _, runner := range builtins {
		seen[runner.ID] = true
		reserved[runner.HomeVariable] = true
	}
	for _, entry := range entries {
		if err := entry.validate(reserved); err != nil {
			return nil, fmt.Errorf("entry %q: %w", entry.ID, err)
		}
		if seen[entry.ID] {
			return nil, fmt.Errorf("id %q is duplicated or built in", entry.ID)
		}
		seen[entry.ID] = true
	}
	return entries, nil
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
	return nil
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
