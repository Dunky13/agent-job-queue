//go:build unix

package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

// setupNextVersion is the schema of `setup next --json`.
// setupRefusal is a guard's refusal that has its own title for the operator.
type setupRefusal struct{ title, detail string }

func (e *setupRefusal) Error() string { return e.detail }

const setupNextVersion = 1

// What the shell does now (ADR 0014, decision 6). The shell keeps only presentation state: which step it
// shows and whether a request is in flight.
const (
	setupNone    = "none"    // nothing: setup is complete
	setupInstall = "install" // run setup, showing Reason
	setupFix     = "repair"  // run the approved Repair, then ask again
	setupWait    = "wait"    // jobs or another installer must finish first; ask again later
	setupAsk     = "ask"     // the operator decides about Issues, each with its own recoveries
)

type setupRepair struct {
	Action string `json:"action"`
	JobID  *int   `json:"jobId,omitempty"`
}

type setupNextResult struct {
	SchemaVersion int                     `json:"schemaVersion"`
	Action        string                  `json:"action"`
	Reason        string                  `json:"reason,omitempty"`
	Repair        *setupRepair            `json:"repair,omitempty"`
	Issues        []installPreflightIssue `json:"issues,omitempty"`
}

// setupFacts is everything the decision reads, so tests supply their own.
type setupFacts struct {
	// record is the paths record's state; nil when it loaded.
	record error
	// recordPath is where the record is (Linux), shown with its issue and revealed by its recovery; empty when unknown.
	recordPath string
	// incomplete is whether setup's marker for an unfinished installation exists.
	incomplete bool
	// preflight is the existing preflight report, or nil where there is no preflight.
	preflight func(context.Context) installPreflightReport
	// guard is the read-only check that no process outside the app's chain holds a lifetime lock (Linux), or nil.
	// It runs on every question, so a refusal lasts until the holder is gone, not for one try.
	guard func() error
	// account names the account kind in the install reason.
	account string
}

func decideSetupNext(ctx context.Context, f setupFacts) (setupNextResult, error) {
	result := setupNextResult{SchemaVersion: setupNextVersion, Action: setupNone}
	switch {
	case errors.Is(f.record, os.ErrNotExist):
		result.Action, result.Reason = setupInstall, "Setting up this version for your "+f.account+" account…"
		return result, nil
	case f.record != nil:
		// A record that exists but is unsafe or malformed is the operator's to look at; setup never rewrites it.
		result.Action, result.Reason = setupAsk, f.record.Error()
		issue := installPreflightIssue{ID: "paths-record", Title: "Review the paths record", Detail: f.record.Error(), Path: f.recordPath, Actions: []installRecoveryAction{}}
		if f.recordPath != "" {
			issue.Actions = []installRecoveryAction{{ID: "reveal", Title: "Show in Files"}}
		}
		result.Issues = []installPreflightIssue{issue}
		return result, nil
	case f.incomplete:
		result.Action, result.Reason = setupInstall, "Finishing an incomplete installation…"
		return result, nil
	}
	if f.guard != nil {
		if err := f.guard(); err != nil {
			result.Action, result.Reason = setupAsk, err.Error()
			title := "Review the running queue process"
			var refusal *setupRefusal
			if errors.As(err, &refusal) {
				title = refusal.title
			}
			result.Issues = []installPreflightIssue{{ID: "queue-holder", Title: title, Detail: err.Error(), Actions: []installRecoveryAction{}}}
			return result, nil
		}
	}
	if f.preflight == nil {
		return result, nil
	}
	report := f.preflight(ctx)
	step, err := installApprovedNext(report)
	var review *installReviewError
	switch {
	case errors.As(err, &review):
		report.compact()
		result.Action, result.Reason, result.Issues = setupAsk, review.title, report.Issues
	case err != nil:
		return result, err
	case step.action != "":
		result.Action, result.Reason = setupFix, "Repairing: "+step.action
		result.Repair = &setupRepair{Action: step.action, JobID: step.jobID}
	case len(report.Issues) > 0:
		result.Action, result.Reason = setupWait, report.Issues[0].Title
	}
	return result, nil
}

const setupNextUsage = "Usage: agent-heavy setup next --json (macOS: setup next --json --app-bundle ABSOLUTE_APP_PATH)"

// setupNext is `agent-heavy setup next --json`. It reads, and changes nothing. Only macOS has a preflight
// today, which needs the app bundle's path.
func setupNext(args []string) int {
	// macOS needs the bundle its preflight inspects; no other platform has a preflight to give it to.
	wanted := 2
	if runtime.GOOS == "darwin" {
		wanted = 4
	}
	if len(args) != wanted || args[0] != "next" || args[1] != "--json" || (wanted == 4 && args[2] != "--app-bundle") {
		fmt.Fprintln(os.Stderr, "agent-heavy:", setupNextUsage)
		return exitUsage
	}
	facts := setupFacts{account: map[string]string{"darwin": "macOS", "linux": "Linux"}[runtime.GOOS]}
	location, err := paths.Load()
	facts.record = err
	if home, homeErr := paths.Home(); homeErr == nil && runtime.GOOS == "linux" {
		facts.recordPath = paths.RecordPath(home)
	}
	if err == nil {
		_, statErr := os.Lstat(filepath.Join(location.Data, "install-in-progress.json"))
		facts.incomplete = statErr == nil
		if runtime.GOOS == "linux" {
			facts.guard = func() error {
				state, err := paths.StateOr(location.State)
				if err != nil {
					return err
				}
				return setupGuard(state)
			}
		}
	}
	if wanted == 4 {
		options := installOptions{app: args[3]}
		if !integrationValidPath(options.app) || filepath.Clean(options.app) != options.app {
			fmt.Fprintln(os.Stderr, "agent-heavy:", setupNextUsage)
			return exitUsage
		}
		install, err := installFromOptions(options)
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-heavy:", err)
			return 125
		}
		facts.preflight = install.preflight
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	result, err := decideSetupNext(ctx, facts)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	return 0
}
