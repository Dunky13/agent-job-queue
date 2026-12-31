package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
)

const integrationMaxBytes = 1024 * 1024
const integrationCodexMaxBytes = 32768
const integrationPrefix = "<!-- agent-job-queue:"
const integrationEnd = "<!-- agent-job-queue:end -->\n"

// Windows refusals that runners.json words again for itself.
const (
	integrationReparseMessage = "Instructions must not be reached through a symbolic link, junction or other reparse point"
	integrationNotTextMessage = "Instructions are not UTF-8 text (a UTF-16, binary or otherwise encoded file); save the file as UTF-8 and try again"
)

var integrationShellSafe = regexp.MustCompile(`^[a-zA-Z0-9_/@%+=:,.-]+$`)

func shellQuote(value string) string {
	if integrationShellSafe.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func integrationHome() string { home, _ := homeDirectory(); return home }

// installedCLIPath is where the CLI lives for agents: the wrapper under
// ~/.local/bin on macOS, the package's /usr/bin on Linux, which writes no wrappers, and
// the bare command on Windows.
func installedCLIPath() string {
	switch runtime.GOOS {
	case "linux":
		return "/usr/bin/agent-heavy"
	case "windows":
		// The installer puts its directory on PATH; a path under "Agent Queue" would need different quoting in Git Bash,
		// PowerShell and cmd, which are the shells agents run commands in.
		return "agent-heavy"
	}
	return filepath.Join(integrationHome(), ".local/bin/agent-heavy")
}

func integrationCommand() string {
	command := installedCLIPath()
	if !integrationShellSafe.MatchString(command) {
		command = "'" + strings.ReplaceAll(command, "'", "'\"'\"'") + "'"
	}
	return command
}

func IntegrationInstruction() string {
	command := integrationCommand()
	return "## Agent Job Queue\n\n" +
		"Use the shared queue across repositories and worktrees for heavy builds, broad test suites, " +
		"full type checks, browser suites, and expensive generators:\n\n" +
		"```sh\n" + command + " run --label 'Brief task description' -- <command> [arguments...]\n```\n\n" +
		"Run lightweight reads, edits, and small focused checks directly. Limit workers inside heavy commands " +
		"conservatively. Keep persistent servers and watch mode outside the queue and budget their memory separately.\n\n" +
		"Queue finite, noninteractive commands only; stdin receives EOF. Wrap an outer batch once and do not nest " +
		"queue wrappers. Retain the job ID that run prints on stderr and inspect progress with " + command + " status. " +
		"If your tool call times out or kills the run, do not start the command again: run " + command + " wait JOB_ID, " +
		"which re-attaches, streams the job's output and returns its exit status. Diagnose queue failures " +
		"instead of bypassing the queue, clearing locks, or weakening checks. Do not change the operator's parallel " +
		"job limit or force-start jobs without explicit permission. Cancel only your own jobs.\n"
}

// integrationInstructionV1 is the first instruction text. A block with it is
// still this app's section: remove removes it and install replaces it.
func integrationInstructionV1() string {
	command := integrationCommand()
	return "## Agent Job Queue\n\n" +
		"Use the shared queue across repositories and worktrees for heavy builds, broad test suites, " +
		"full type checks, browser suites, and expensive generators:\n\n" +
		"```sh\n" + command + " run --label 'Brief task description' -- <command> [arguments...]\n```\n\n" +
		"Run lightweight reads, edits, and small focused checks directly. Limit workers inside heavy commands " +
		"conservatively. Keep persistent servers and watch mode outside the queue and budget their memory separately.\n\n" +
		"Queue finite, noninteractive commands only; stdin receives EOF. Wrap an outer batch once and do not nest " +
		"queue wrappers. Retain the job/session ID and inspect progress with agent-heavy status. Diagnose queue failures " +
		"instead of bypassing the queue, clearing locks, or weakening checks. Do not change the operator's parallel " +
		"job limit or force-start jobs without explicit permission. Cancel only your own jobs.\n"
}

func integrationBlock(separator int) []byte {
	return integrationBlockOf(IntegrationInstruction(), separator)
}

func integrationBlockOf(instruction string, separator int) []byte {
	return []byte(fmt.Sprintf("<!-- agent-job-queue:begin v1 separator=%d -->\n", separator) + instruction + integrationEnd)
}

func integrationManaged(data []byte) (int, int, bool, error) {
	if !bytes.Contains(data, []byte(integrationPrefix)) {
		return 0, 0, false, nil
	}
	for _, instruction := range []string{IntegrationInstruction(), integrationInstructionV1()} {
		for _, separator := range []int{0, 2} {
			block := integrationBlockOf(instruction, separator)
			if bytes.Count(data, []byte(integrationPrefix)) != 2 || bytes.Count(data, block) != 1 {
				continue
			}
			offset := bytes.Index(data, block)
			if separator > 0 && (offset < separator || !bytes.Equal(data[offset-separator:offset], []byte("\n\n"))) {
				break
			}
			return offset - separator, offset + len(block), true, nil
		}
	}
	return 0, 0, false, errors.New("Managed instructions were edited or have duplicate/unbalanced markers; preserve your changes and resolve the block manually")
}

func integrationValidPath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
		if part == ".." {
			return false
		}
	}
	return true
}

func (runner integrationRunner) target() (string, error) {
	home, configured := "", false
	if runner.HomeVariable != "" {
		home, configured = os.LookupEnv(runner.HomeVariable)
	}
	if !configured && runner.directory == "" {
		// User entry without a configured home variable: the file is absolute or relative to the user's home.
		path := runner.InstructionFile
		if !filepath.IsAbs(path) {
			path = integrationHome() + string(filepath.Separator) + path
		}
		if !integrationValidPath(path) {
			return "", fmt.Errorf("%s instruction file must be a path without '..'", runner.Name)
		}
		return filepath.Clean(path), nil
	}
	if !configured {
		home = filepath.Join(integrationHome(), runner.directory)
	}
	if !integrationValidPath(home) {
		return "", fmt.Errorf("%s must be an absolute directory without '..'", runner.HomeVariable)
	}
	if runner.override != "" {
		override := filepath.Join(home, runner.override)
		content, info, err := integrationReadPath(override)
		if err != nil {
			return "", err
		}
		// Go's unicode.IsSpace matches Rust's White_Space property, including lossy UTF-8 handling.
		if info != nil && strings.TrimFunc(string(content), unicode.IsSpace) != "" {
			return override, nil
		}
	}
	return filepath.Join(home, filepath.Base(runner.InstructionFile)), nil
}

// integrationReplacement is the instructions after an install or remove, or nil when nothing changes.
func integrationReplacement(spec integrationRunner, action string, data []byte) ([]byte, error) {
	start, end, managed, err := integrationManaged(data)
	if err != nil {
		return nil, err
	}
	var replacement []byte
	if action == "install" && managed {
		separator := 0
		if bytes.HasPrefix(data[start:end], []byte("\n\n")) {
			separator = 2
		}
		current := integrationBlock(separator)
		if bytes.Equal(data[start+separator:end], current) {
			return nil, nil
		}
		// An earlier instruction text is replaced in place.
		replacement = append(append(append([]byte{}, data[:start+separator]...), current...), data[end:]...)
	} else if action == "install" {
		separator := 0
		if len(data) > 0 {
			separator = 2
		}
		replacement = append(append(append([]byte{}, data...), bytes.Repeat([]byte{'\n'}, separator)...), integrationBlock(separator)...)
	} else {
		if !managed {
			return nil, nil
		}
		replacement = append(append([]byte{}, data[:start]...), data[end:]...)
	}
	if len(replacement) > integrationMaxBytes {
		return nil, errors.New("Resulting instructions exceed the 1 MiB safety limit")
	}
	if action == "install" && spec.maxBytes > 0 && len(replacement) > spec.maxBytes {
		return nil, fmt.Errorf("%s instructions would exceed its default %d KiB instruction budget", spec.Name, spec.maxBytes/1024)
	}
	return replacement, nil
}

func IntegrationSnapshot() Object {
	rows := []Object{}
	runners, registryErr := integrationRunners()
	for _, runner := range runners {
		row := Object{"id": runner.ID, "name": runner.Name, "path": nil, "configured": false, "error": nil}
		path, err := runner.target()
		if err == nil {
			row["path"] = path
			var content []byte
			content, _, err = integrationReadPath(path)
			if err == nil {
				var managed bool
				_, _, managed, err = integrationManaged(content)
				row["configured"] = managed
				if runner.maxBytes > 0 && managed && len(content) > runner.maxBytes {
					row["configured"] = false
					err = fmt.Errorf("%s instructions exceed its default %d KiB instruction budget", runner.Name, runner.maxBytes/1024)
				}
			}
		}
		if err != nil {
			row["error"] = err.Error()
		}
		rows = append(rows, row)
	}
	if registryErr != nil {
		registryPath, _ := integrationRegistryPath()
		rows = append(rows, Object{"id": integrationRegistryErrorID, "name": "Runner registry", "path": registryPath, "configured": false, "error": registryErr.Error()})
	}
	// registry is where the user lists another harness, as Go resolves it (the XDG configuration directory on Linux), so a
	// shell words "list it in ..." with the file this build reads, not a path it guessed.
	var registry any
	if path, err := integrationRegistryPath(); err == nil {
		registry = path
	}
	return Object{"runners": rows, "instruction": IntegrationInstruction(), "registry": registry}
}

func IntegrationMain(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Agent integration: status, install, or remove is required")
		return 2
	}
	action, runner, jsonOutput := args[0], "", false
	if action != "status" && action != "install" && action != "remove" {
		fmt.Fprintln(os.Stderr, "Agent integration: unknown action")
		return 2
	}
	for index := 1; index < len(args); index++ {
		switch args[index] {
		case "--json":
			jsonOutput = true
		case "--runner":
			index++
			if index >= len(args) || !integrationRunnerID.MatchString(args[index]) {
				fmt.Fprintln(os.Stderr, "Agent integration: invalid --runner")
				return 2
			}
			runner = args[index]
		default:
			fmt.Fprintln(os.Stderr, "Agent integration: unknown argument")
			return 2
		}
	}
	if action != "status" && runner == "" {
		fmt.Fprintln(os.Stderr, "Agent integration: --runner is required for install/remove")
		return 2
	}
	if action != "status" {
		if err := IntegrationChange(runner, action); err != nil {
			fmt.Fprintf(os.Stderr, "Agent integration: %v\n", err)
			return 1
		}
	}
	state := IntegrationSnapshot()
	if jsonOutput {
		if err := json.NewEncoder(os.Stdout).Encode(state); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	exit := 0
	for _, row := range state["runners"].([]Object) {
		status := "Not configured by this app"
		if row["configured"] == true {
			status = "Configured by this app"
		}
		if row["error"] != nil {
			status = row["error"].(string)
			if runner == "" || row["id"] == runner {
				exit = 1
			}
		}
		path := "Invalid instruction directory"
		if row["path"] != nil {
			path = row["path"].(string)
		}
		fmt.Printf("%s: %s\n  %s\n", row["name"], status, path)
	}
	return exit
}
