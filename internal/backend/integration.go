package backend

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

const integrationMaxBytes = 1024 * 1024
const integrationCodexMaxBytes = 32768
const integrationPrefix = "<!-- agent-job-queue:"
const integrationEnd = "<!-- agent-job-queue:end -->\n"

var integrationShellSafe = regexp.MustCompile(`^[a-zA-Z0-9_/@%+=:,.-]+$`)

func integrationHome() string { home, _ := paths.Home(); return home }

// installedCLIPath is where the CLI lives for agents: the wrapper under
// ~/.local/bin on macOS, the package's /usr/bin on Linux, which writes no wrappers.
func installedCLIPath() string {
	if runtime.GOOS == "linux" {
		return "/usr/bin/agent-heavy"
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
