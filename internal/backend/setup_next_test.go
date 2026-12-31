//go:build unix

package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

func TestDecideSetupNext(t *testing.T) {
	cleanup := func(id int, status string) installPreflightIssue {
		return installPreflightIssue{ID: "pending-cleanup", Title: "Finish cleaning up a job", Detail: "d",
			Actions: []installRecoveryAction{{ID: "cleanup-job", Title: "Clean up"}}, Jobs: []installRecoveryJob{{ID: id, Label: "job", Status: status}}}
	}
	report := func(issues ...installPreflightIssue) func(context.Context) installPreflightReport {
		return func(context.Context) installPreflightReport {
			return installPreflightReport{SchemaVersion: 1, Issues: issues}
		}
	}
	three := 3
	for name, test := range map[string]struct {
		facts  setupFacts
		action string
		reason string
		repair *setupRepair
		issues int
	}{
		"complete":                        {setupFacts{account: "Linux"}, setupNone, "", nil, 0},
		"complete with a clear preflight": {setupFacts{account: "macOS", preflight: report()}, setupNone, "", nil, 0},
		"no record":                       {setupFacts{account: "Linux", record: fmt.Errorf("%w: %w", paths.ErrNoRecord, os.ErrNotExist)}, setupInstall, "Setting up this version for your Linux account…", nil, 0},
		"an unusable record":              {setupFacts{account: "Linux", record: fmt.Errorf("%w: unsafe", paths.ErrNoRecord)}, setupAsk, paths.ErrNoRecord.Error() + ": unsafe", nil, 1},
		"an unowned lock holder":          {setupFacts{account: "Linux", guard: func() error { return errors.New("An unowned queue process holds queue-daemon.lock") }}, setupAsk, "An unowned queue process holds queue-daemon.lock", nil, 1},
		"unfinished installation":         {setupFacts{account: "macOS", incomplete: true, preflight: report()}, setupInstall, "Finishing an incomplete installation…", nil, 0},
		"an approved repair":              {setupFacts{account: "macOS", preflight: report(cleanup(three, "Done"))}, setupFix, "Repairing: cleanup-job", &setupRepair{Action: "cleanup-job", JobID: &three}, 0},
		"jobs still running":              {setupFacts{account: "macOS", preflight: report(installPreflightIssue{ID: "managed-jobs", Title: "Jobs are running", Detail: "d", Actions: []installRecoveryAction{{ID: "wait", Title: "Wait"}}, Jobs: []installRecoveryJob{{ID: 1, Label: "j", Status: "Running"}}})}, setupWait, "Jobs are running", nil, 0},
		"the operator must decide":        {setupFacts{account: "macOS", preflight: report(installPreflightIssue{ID: "configuration-invalid", Title: "Review phone access configuration", Detail: "d", Actions: []installRecoveryAction{{ID: "reveal", Title: "Show"}}})}, setupAsk, "Review phone access configuration", nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := decideSetupNext(context.Background(), test.facts)
			if err != nil {
				t.Fatal(err)
			}
			if result.SchemaVersion != 1 || result.Action != test.action || result.Reason != test.reason || len(result.Issues) != test.issues {
				t.Fatalf("%+v", result)
			}
			if (test.repair == nil) != (result.Repair == nil) || (test.repair != nil && (result.Repair.Action != test.repair.Action || *result.Repair.JobID != *test.repair.JobID)) {
				t.Fatalf("repair %+v", result.Repair)
			}
		})
	}
	// A report this build does not understand stops the flow instead of guessing.
	_, err := decideSetupNext(context.Background(), setupFacts{account: "macOS", preflight: func(context.Context) installPreflightReport { return installPreflightReport{SchemaVersion: 9} }})
	if err == nil {
		t.Fatal("an unsupported report was accepted")
	}
}

// The Linux app's contract: the answers an installed Linux account can get, written by Go and parsed by the Rust tests.
func TestSetupNextLinuxContractGolden(t *testing.T) {
	const record = "/srv/queue-home/.local/state/agent-heavy/paths.json"
	holder := &setupRefusal{title: "Review the running queue process", detail: "An unowned queue process holds queue-daemon.lock; setup refused: process 7 (agent-heavy) is not the app's own. Quit that process (pgrep -a agent- lists the queue's programs), then check again."}
	for name, facts := range map[string]setupFacts{
		"setup-next-linux-none.json":    {account: "Linux"},
		"setup-next-linux-install.json": {account: "Linux", record: fmt.Errorf("%w: %w", paths.ErrNoRecord, os.ErrNotExist), recordPath: record},
		"setup-next-linux-record.json":  {account: "Linux", record: fmt.Errorf("%w: the record is writable by others", paths.ErrNoRecord), recordPath: record},
		"setup-next-linux-holder.json":  {account: "Linux", guard: func() error { return holder }},
	} {
		result, err := decideSetupNext(context.Background(), facts)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, '\n')
		path := filepath.Join("../../native/tests/fixtures", name)
		if *updateStatusContract {
			if err := os.WriteFile(path, encoded, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, encoded) {
			t.Errorf("%s is stale (%v). Regenerate it with: go test -p 2 ./internal/backend -run '^TestSetupNextLinuxContractGolden$' -update", path, err)
		}
	}
	// The record's issue names the file and offers to show it; with no known place it offers nothing it cannot do.
	issue := func(path string) installPreflightIssue {
		result, err := decideSetupNext(context.Background(), setupFacts{account: "Linux", record: fmt.Errorf("%w: unsafe", paths.ErrNoRecord), recordPath: path})
		if err != nil || len(result.Issues) != 1 {
			t.Fatalf("%+v %v", result, err)
		}
		return result.Issues[0]
	}
	if got := issue(record); got.Path != record || len(got.Actions) != 1 || got.Actions[0].ID != "reveal" {
		t.Fatalf("%+v", got)
	}
	if got := issue(""); got.Path != "" || len(got.Actions) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestSetupNextCommand(t *testing.T) {
	w := newSuperviseWorld(t)
	run := func(args ...string) (string, string, error) {
		command := w.command(nil, append([]string{"setup"}, args...)...)
		var out, errs bytes.Buffer
		command.Stdout, command.Stderr = &out, &errs
		err := command.Run()
		return out.String(), errs.String(), err
	}
	// Each platform takes exactly what its decision needs: macOS the bundle its preflight inspects, others nothing.
	next := []string{"next", "--json"}
	other := []string{"next", "--json", "--app-bundle", "/Applications/Agent Queue.app"}
	if runtime.GOOS == "darwin" {
		next, other = other, next
	}
	if _, _, err := run(other...); err == nil {
		t.Fatalf("setup %v was accepted", other)
	}
	if runtime.GOOS != "darwin" {
		out, errs, err := run(next...)
		var result setupNextResult
		if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Action != setupNone {
			t.Fatalf("%s %s %v", out, errs, err)
		}
	}
	var result setupNextResult
	var out, errs string
	var err error
	// Setup's marker for an installation that has not finished.
	data := filepath.Join(w.home, ".local/share/agent-heavy")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "install-in-progress.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, err = run(next...); err != nil {
		t.Fatalf("%v %s", err, errs)
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Action != setupInstall || !strings.Contains(result.Reason, "incomplete installation") {
		t.Fatalf("%s %v", out, err)
	}
	for _, args := range [][]string{{"next"}, {"next", "--yaml"}, {"next", "--json", "--app-bundle"}, {"next", "--json", "extra"}, {"later", "--json"}} {
		if _, _, err := run(args...); err == nil {
			t.Fatalf("setup %v was accepted", args)
		} else if exit := (&exec.ExitError{}); !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Fatalf("setup %v: %v", args, err)
		}
	}
	// Without a record, which only Linux requires, setup next asks for setup rather than failing.
	if runtime.GOOS == "linux" {
		command := w.command([]string{"AGENT_HEAVY_TEST_REQUIRE_RECORD=1"}, "setup", "next", "--json")
		var stdout bytes.Buffer
		command.Stdout = &stdout
		if err := command.Run(); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Action != setupInstall || !strings.Contains(result.Reason, "Linux account") {
			t.Fatalf("%s %v", stdout.String(), err)
		}
	}
}
