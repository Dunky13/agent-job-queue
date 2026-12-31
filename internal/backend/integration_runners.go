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
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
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
	// AssistCommand is the argv Ask agent runs, with the prompt on stdin. Its
	// executable is an absolute path and no shell is involved.
	AssistCommand []string `json:"assistCommand,omitempty"`

	// Built-in only: default directory under the user's home, an override file that takes
	// precedence when nonempty, and the harness's instruction size budget (0 means none).
	directory string
	override  string
	maxBytes  int
	// assistPreset is a built-in's no-tools assist argv after its executable name,
	// which is resolved to an absolute path when assist runs.
	assistPreset []string
}

var integrationBuiltinRunners = []integrationRunner{
	{ID: "codex", Name: "Codex", InstructionFile: "AGENTS.md", HomeVariable: "CODEX_HOME", directory: ".codex", override: "AGENTS.override.md", maxBytes: integrationCodexMaxBytes,
		ProcessPatterns: []string{"codex", "*/bin/codex", "*/codex/codex"},
		// Pinned against codex-cli 0.172.0 `codex exec --help` and `codex features list`: every
		// enabled feature that runs commands or code, reads files or images, reaches apps, plugins,
		// a browser, other agents, memories or hooks is off; a read-only sandbox, no user config
		// (and so no MCP servers), no saved session; "-" reads the prompt from stdin.
		assistPreset: []string{"exec", "--sandbox", "read-only", "--ignore-user-config", "--ignore-rules", "--ephemeral", "--skip-git-repo-check", "--color", "never",
			"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "code_mode_host", "--disable", "view_image", "--disable", "image_generation",
			"--disable", "apps", "--disable", "plugins", "--disable", "browser_use", "--disable", "computer_use", "--disable", "in_app_browser",
			"--disable", "multi_agent", "--disable", "memories", "--disable", "hooks", "--disable", "skill_search", "--disable", "tool_suggest", "--disable", "remote_plugin",
			"--disable", "in_app_local_automation", "--disable", "workspace_dependencies", "--disable", "browser_use_external", "-"}},
	{ID: "claude", Name: "Claude Code", InstructionFile: "CLAUDE.md", HomeVariable: "CLAUDE_CONFIG_DIR", directory: ".claude",
		ProcessPatterns: []string{"*/claude/versions/*", "claude", "*/bin/claude"},
		// Pinned against Claude Code 2.1.346 `claude --help`: print mode reads the prompt from
		// stdin, `--tools ""` makes no built-in tool available, safe mode skips CLAUDE.md, skills,
		// plugins, hooks, MCP servers and custom agents while keeping sign-in, no slash command
		// loads, dontAsk denies anything not preapproved, and the session is not saved.
		assistPreset: []string{"-p", "--tools", "", "--safe-mode", "--strict-mcp-config", "--disable-slash-commands", "--permission-mode", "dontAsk", "--no-session-persistence", "--output-format", "text"}},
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

// integrationRegistryPath is runners.json in the configuration directory, which
// on Linux comes from the paths record (without a record it is an error) and on
// Windows is under the local application data folder.
func integrationRegistryPath() (string, error) {
	home, err := homeDirectory()
	if err != nil {
		return "", err
	}
	directory, err := defaultConfigDirectory(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, "runners.json"), nil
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
	registry, err := integrationRegistryPath()
	if err != nil {
		return nil, err
	}
	data, _, err := integrationReadPath(registry)
	if err != nil {
		return nil, integrationRegistryReadError(err)
	}
	if data == nil {
		return nil, nil
	}
	// Windows editors and PowerShell save UTF-8 with a byte order mark, which JSON does not allow.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var entries []integrationRunner
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil || entries == nil {
		return nil, errors.New("runners.json must be a JSON array of runner entries with only id, name, instructionFile, homeVariable, processPatterns and assistCommand")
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

// registryWritableMessage names the remedy the platform has: Windows has no chmod.
func registryWritableMessage() string {
	if runtime.GOOS == "windows" {
		return "runners.json must not be writable by other accounts (remove their write access on the file's Security tab)"
	}
	return "runners.json must not be group/world-writable (try chmod 600)"
}

// integrationRegistryReadError words the shared safe reader's errors for runners.json.
func integrationRegistryReadError(err error) error {
	if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		registry, _ := integrationRegistryPath()
		// A root is its own parent, so the walk up stops there on every platform, as "/" and "." do not on Windows.
		for directory := filepath.Dir(registry); directory != "."; directory = filepath.Dir(directory) {
			if info, statErr := os.Lstat(directory); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("runners.json cannot be read: directory %s is a symlink; the registry must live in real directories (replace the link or move runners.json)", directory)
			}
			if filepath.Dir(directory) == directory {
				break
			}
		}
		return fmt.Errorf("runners.json cannot be read: a directory on the path to %s is not a real directory", registry)
	}
	message := err.Error()
	for from, to := range map[string]string{
		"Instructions must be a regular, single-link file owned by you":                 "runners.json must be a regular, single-link file owned by you",
		"Instructions must not be group/world-writable":                                 registryWritableMessage(),
		"Instructions exceed the 1 MiB safety limit":                                    "runners.json exceeds the 1 MiB limit",
		"Instructions changed during inspection; retry after the other editor finishes": "runners.json changed during inspection; retry after the other editor finishes",
		integrationReparseMessage:                                                       "runners.json cannot be read: it, or a directory on the path to it, is a symbolic link, junction or other reparse point; the registry must live in real directories",
		integrationNotTextMessage:                                                       "runners.json must be UTF-8 text, not UTF-16, binary or otherwise encoded; save it as UTF-8 and try again",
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
	if err := validProcessPatterns(runner.ProcessPatterns); err != nil {
		return err
	}
	return validAssistCommand(runner.AssistCommand)
}

const (
	assistCommandArguments = 32
	assistCommandLength    = 1024
)

// Shells and launchers that would turn an argument back into a program. Best effort: a
// renamed copy passes. The real safeguard is the app's warning on every custom command.
var assistCommandShells = []string{"sh", "bash", "zsh", "dash", "ksh", "csh", "tcsh", "fish", "env", "osascript", "xargs", "sudo"}

// validAssistCommand checks an assist argv: an absolute, cleaned executable that is not a
// shell, then at most 31 arguments of printable text. Whether the file exists is checked
// when assist runs, so an uninstalled harness does not break the whole registry.
func validAssistCommand(argv []string) error {
	if argv == nil {
		return nil
	}
	if len(argv) == 0 || len(argv) > assistCommandArguments {
		return fmt.Errorf("assistCommand must list an executable and at most %d arguments", assistCommandArguments-1)
	}
	for _, arg := range argv {
		if len(arg) > assistCommandLength || !utf8.ValidString(arg) || strings.IndexFunc(arg, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fmt.Errorf("each assistCommand entry must be printable text of at most %d bytes", assistCommandLength)
		}
	}
	executable := argv[0]
	if !filepath.IsAbs(executable) || executable != filepath.Clean(executable) || strings.HasSuffix(executable, "/") {
		return errors.New("assistCommand must start with the absolute path of an executable; no shell runs it")
	}
	if assistShell(executable) {
		return errors.New("assistCommand must run the harness directly, not through a shell or launcher")
	}
	return nil
}

// assistWindowsLaunchers are the Windows counterparts of the shells and launchers above: command interpreters (cmd, powershell, pwsh, wsl), script hosts (wscript,
// cscript, mshta, the osascript of Windows), programs that start any command line (rundll32, conhost, wt, explorer), forfiles (xargs) and runas (sudo).
var assistWindowsLaunchers = []string{"cmd", "powershell", "pwsh", "wsl", "wscript", "cscript", "mshta", "rundll32", "conhost", "wt", "forfiles", "runas", "explorer"}

// assistShell reports whether the executable is a shell or launcher by its name (best effort, as assistCommandShells says). On Windows a program's name carries
// its extension and is not case sensitive, and the shells and launchers are cmd, PowerShell and the programs that run any command line or script they are given.
func assistShell(executable string) bool {
	name := filepath.Base(executable)
	if runtime.GOOS == "windows" {
		name = strings.TrimSuffix(strings.ToLower(name), ".exe")
		if slices.Contains(assistWindowsLaunchers, name) {
			return true
		}
	}
	return slices.Contains(assistCommandShells, name)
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
