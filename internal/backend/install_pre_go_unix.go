//go:build unix

package backend

import (
	"errors"
	"path/filepath"
)

// installPreGoError refuses a Python or Pueue install. No Go build upgrades one.
type installPreGoError struct{ trace string }

func (err *installPreGoError) Error() string {
	return "This Mac has an Agent Queue install from before the Go rewrite, which this version cannot upgrade (found " + err.trace + "). Finish its jobs, remove it, then reinstall Agent Queue from the DMG. Nothing was changed. Removal steps: https://github.com/Dunky13/agent-job-queue/blob/main/docs/install.md#remove-a-pre-go-install"
}

// refusePreGo changes nothing. Every Go install has a queue store or an
// installation record, so the Pueue files a past migration kept are ignored.
func (install *installer) refusePreGo() error {
	for _, current := range []string{filepath.Join(install.root, "installation.json"), QueueDatabasePath(install.state)} {
		if exists, err := pathExists(current); err != nil || exists {
			return err
		}
	}
	for _, trace := range []string{filepath.Join(install.root, "agent_heavy.py"), filepath.Join(install.state, "pueue/state.json"), filepath.Join(install.state, "pueue/state.json.gz")} {
		exists, err := pathExists(trace)
		if err != nil {
			return err
		}
		if exists {
			return &installPreGoError{trace}
		}
	}
	filename := filepath.Join(install.launch, "io.went.agent-heavy.plist")
	if exists, err := pathExists(filename); err != nil || !exists {
		return err
	}
	definition, err := readBundlePlist(filename)
	if err != nil {
		return err
	}
	arguments, err := stringsFrom(definition["ProgramArguments"])
	if err != nil {
		return errors.New("Existing queue launch agent has invalid arguments")
	}
	if len(arguments) > 0 && filepath.Base(arguments[0]) == "pueued" {
		return &installPreGoError{filename}
	}
	return nil
}
