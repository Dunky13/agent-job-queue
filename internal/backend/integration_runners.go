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
)

// integrationRunner is one agent harness whose instruction file this app can manage.
type integrationRunner struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	InstructionFile string   `json:"instructionFile"`
	HomeVariable    string   `json:"homeVariable,omitempty"`
	ProcessPatterns []string `json:"processPatterns,omitempty"`
	AssistCommand   []string `json:"assistCommand,omitempty"`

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

// integrationRunners returns the built-in runners followed by the user's registry entries.
func integrationRunners() ([]integrationRunner, error) {
	runners := append([]integrationRunner{}, integrationBuiltinRunners...)
	file, err := os.Open(integrationRegistryPath())
	if errors.Is(err, os.ErrNotExist) {
		return runners, nil
	}
	if err != nil {
		return runners, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1024*1024+1))
	if err != nil {
		return runners, err
	}
	var entries []integrationRunner
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil || len(data) > 1024*1024 {
		return runners, errors.New("Runner registry runners.json must be a JSON array of runner entries")
	}
	seen := map[string]bool{}
	for _, runner := range runners {
		seen[runner.ID] = true
	}
	for _, entry := range entries {
		if !integrationRunnerID.MatchString(entry.ID) || entry.Name == "" || entry.InstructionFile == "" {
			return runners, fmt.Errorf("Runner registry entry %q needs a lowercase id, name and instructionFile", entry.ID)
		}
		if seen[entry.ID] {
			return runners, fmt.Errorf("Runner registry id %q is duplicated or built in", entry.ID)
		}
		seen[entry.ID] = true
		runners = append(runners, entry)
	}
	return runners, nil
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
