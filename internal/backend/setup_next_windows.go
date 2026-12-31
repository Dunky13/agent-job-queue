//go:build windows

package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

// `setup next` on Windows (ADR 0014, decision 6; ADR 0015). The Inno Setup installer owns the files and registers
// nothing, so there is no install step and no repair: the answer is `none` for a sound installation, `wait` while an
// installer is inside or an old daemon is still exiting from an image the installer renamed, and `ask` with the issues of
// the installation check (`install --app-dir --preflight`, which offers "Download current release", that is, run the
// installer again, and "Show affected file") or with the lock holder setup refuses. It reads and changes nothing.

// windowsSetupFacts is everything the decision reads, so tests supply their own.
type windowsSetupFacts struct {
	// installer is whether an installer is running now.
	installer bool
	// report is the installation check's report, as the start reads it (installPreflightForStart), and notes what it says without stopping anything.
	report installPreflightReport
	notes  []string
	// locks are the lifetime locks with a holder that is exiting or refused; free locks and owned holders are not listed.
	locks []setupLock
}

// setupHolderHint is what an operator can do about a named holder Agent Queue did not start: the installer cannot, and the app
// never ends another process.
const setupHolderHint = " Quit that process (Task Manager lists it as agent-heavy or agent-remote), then check again."

func decideSetupNextWindows(facts windowsSetupFacts) setupNextResult {
	result := setupNextResult{SchemaVersion: setupNextVersion, Action: setupNone}
	if facts.installer {
		// Its renames and copies are in flight, so the files and the holders mean nothing yet.
		result.Action, result.Reason = setupWait, "The Agent Queue installer is still running…"
		return result
	}
	report := facts.report
	if len(report.Issues) > 0 {
		report.compact()
		result.Action, result.Reason, result.Issues = setupAsk, report.Issues[0].Title, report.Issues
		return result
	}
	var refused installPreflightReport
	exiting, who := false, ""
	for _, lock := range facts.locks {
		switch {
		case lock.refusal != nil:
			title := "Review the running queue process"
			var refusal *setupRefusal
			if errors.As(lock.refusal, &refusal) {
				title = refusal.title
			}
			refused.add("queue-holder", title, lock.refusal.Error()+setupHolderHint, "")
		case lock.exiting:
			if !exiting {
				who = lock.who
			}
			exiting = true
		}
	}
	switch {
	case len(refused.Issues) > 0:
		result.Action, result.Reason, result.Issues = setupAsk, refused.Issues[0].Title, refused.Issues
	case exiting:
		// Named, so that a holder that never exits (one that is hung, or was started by hand and lost its app) can be found and ended by the person, as a holder that is
		// not ours can: the app does not end another process.
		result.Action, result.Reason = setupWait, "A queue process of the previous start is still exiting: "+who+". If it does not end by itself, quit it in Task Manager."
	}
	if result.Action == setupNone && len(facts.notes) > 0 {
		// Information, not a stop: the install starts, as it does today, and says what the installation check also says (as an issue, where it has always been one).
		result.Reason = "Agent Queue starts, though " + facts.notes[0] + "."
	}
	return result
}

// windowsSetupAnswer reads the facts for the installation that holds the running image, with state as the queue's state
// directory, and decides. The installation check runs first in time as well as in the decision's order: nothing about
// holders is read for an installation that is already refused.
func windowsSetupAnswer(directory, state string) setupNextResult {
	facts := windowsSetupFacts{installer: installerRunning()}
	if facts.installer {
		return decideSetupNextWindows(facts)
	}
	facts.report, facts.notes = installPreflightForStart(directory)
	// A profile that cannot be read is no fault of the installation and shows nothing wrong with it: today's app starts, and so it does here. (The installation
	// check's own report, `install --preflight`, still says it.)
	facts.report.Issues = slices.DeleteFunc(facts.report.Issues, func(issue installPreflightIssue) bool { return strings.HasPrefix(issue.ID, "profile-folder") })
	if len(facts.report.Issues) == 0 {
		facts.locks = windowsSetupLocks(directory, state)
	}
	return decideSetupNextWindows(facts)
}

const setupNextUsage = "Usage: agent-heavy setup next --json"

// setupNext is `agent-heavy setup next --json`. A bad command line is a usage error (2) as elsewhere. An installation
// directory or state directory that cannot be established fails (125) and prints no answer, so no shell can take it for one.
func setupNext(args []string) int {
	if len(args) != 2 || args[0] != "next" || args[1] != "--json" {
		fmt.Fprintln(os.Stderr, "agent-heavy:", setupNextUsage)
		return exitUsage
	}
	result, err := setupNextHere()
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	return 0
}

func setupNextHere() (setupNextResult, error) {
	// The installation is the one the running image belongs to: its path is read from the system's own record of the image,
	// which follows the installer's rename, never from argv[0] or the environment.
	image, err := installProcessExecutable(os.Getpid())
	if err != nil {
		return setupNextResult{}, fmt.Errorf("Cannot tell where Agent Queue is installed: %w", err)
	}
	home, err := homeDirectory()
	if err != nil {
		return setupNextResult{}, fmt.Errorf("Cannot find your profile folder: %w", err)
	}
	fallback, err := defaultStateDirectory(home)
	if err != nil {
		return setupNextResult{}, fmt.Errorf("Cannot find the queue's state folder: %w", err)
	}
	state, err := paths.StateOr(fallback)
	if err != nil {
		return setupNextResult{}, err
	}
	return windowsSetupAnswer(filepath.Dir(image), state), nil
}
