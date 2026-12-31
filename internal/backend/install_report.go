package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The report `install --preflight --json` prints, on every platform: the issues an operator can see and the recoveries
// each one offers. installAction names the recoveries a platform has.

type installRecoveryAction struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Destructive bool   `json:"destructive"`
}

type installRecoveryJob struct {
	ID     int    `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

type installPreflightIssue struct {
	ID      string                  `json:"id"`
	Title   string                  `json:"title"`
	Detail  string                  `json:"detail"`
	Path    string                  `json:"path,omitempty"`
	Actions []installRecoveryAction `json:"actions"`
	Jobs    []installRecoveryJob    `json:"jobs,omitempty"`
}

type installPreflightReport struct {
	SchemaVersion int `json:"schemaVersion"`

	Issues []installPreflightIssue `json:"issues"`
}

func installDisplayText(value string, limit int, multiline bool) string {
	var output strings.Builder
	count := 0
	for _, r := range value {
		if count >= limit {
			output.WriteRune('…')
			break
		}
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t')) {
			r = ' '
		}
		output.WriteRune(r)
		count++
	}
	return output.String()
}

func (report *installPreflightReport) add(id, title, detail, path string, actions ...string) int {
	if len(report.Issues) >= 24 {
		return -1
	}
	for i, issue := range report.Issues {
		if issue.ID == id && issue.Path == path && issue.Title == title {
			return i
		}
	}
	for _, issue := range report.Issues {
		if issue.ID == id {
			sum := sha256.Sum256([]byte(title + "\x00" + path))
			id += "-" + hex.EncodeToString(sum[:4])
			break
		}
	}
	for i, issue := range report.Issues {
		if issue.ID == id {
			return i
		}
	}
	if !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		path = ""
		filtered := actions[:0]
		for _, action := range actions {
			if action != "reveal" {
				filtered = append(filtered, action)
			}
		}
		actions = filtered
	}
	issue := installPreflightIssue{ID: id, Title: installDisplayText(title, 200, false), Detail: installDisplayText(detail, 1200, true), Path: path, Actions: []installRecoveryAction{}}
	for _, id := range actions {
		issue.Actions = append(issue.Actions, installAction(id))
	}
	report.Issues = append(report.Issues, issue)
	return len(report.Issues) - 1
}

func installWritePreflight(report installPreflightReport) error {
	report.compact()
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if len(raw) > 32*1024 {
		return errors.New("Preflight report exceeds its safe display limit; inspect installation diagnostics")
	}
	_, err = fmt.Fprintln(os.Stdout, string(raw))
	return err
}

// Keep every blocker represented even when long private paths or Unicode job
// labels would otherwise exceed the native transport's finite report budget.
func (report *installPreflightReport) compact() {
	raw, err := json.Marshal(report)
	if err != nil || len(raw) <= 30*1024 {
		return
	}
	for i := range report.Issues {
		issue := &report.Issues[i]
		issue.Detail = installDisplayText(issue.Detail, 200, true)
		if len(issue.Jobs) > 10 {
			issue.Jobs = issue.Jobs[:10]
		}
		for j := range issue.Jobs {
			issue.Jobs[j].Label = installDisplayText(issue.Jobs[j].Label, 40, false)
		}
	}
	raw, err = json.Marshal(report)
	if err != nil || len(raw) <= 30*1024 {
		return
	}
	for i := range report.Issues {
		issue := &report.Issues[i]
		if len(issue.Path) > 128 {
			issue.Path = ""
			actions := []installRecoveryAction{}
			for _, action := range issue.Actions {
				if action.ID != "reveal" {
					actions = append(actions, action)
				}
			}
			issue.Actions = actions
			issue.Detail = installDisplayText(issue.Detail, 140, true) + " Open installation settings to inspect its full private path."
		}
	}
}
