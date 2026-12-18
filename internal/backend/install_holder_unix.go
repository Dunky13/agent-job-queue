//go:build unix

package backend

import (
	"fmt"
	"path/filepath"
)

// installHolderChain is where each link of the ownership chain app, `agent-heavy supervise`, helper must
// have been executed from (ADR 0014, decision 8). A shell starts supervise and supervise starts every
// helper, so a lock holder is the app's own only when its parent is that supervise and supervise's
// parent is that app. Each platform names its three paths from its own record: macOS from the app
// bundle, Linux from the recorded installation.
type installHolderChain struct {
	// app is the app's executable. heavy runs supervise, the daemon and the scheduler; remote is the phone service.
	app, heavy, remote string
	// deletedOK accepts the link text " (deleted)" after a recorded path. A Linux package upgrade replaces
	// the files while the old processes run, so their executable links read that. It is accepted for the
	// recorded path alone: another path with the suffix, or the suffix on a different file, is refused.
	deletedOK bool
}

// installBundleChain is the macOS chain for an app bundle.
func installBundleChain(app string) installHolderChain {
	return installHolderChain{
		app:    filepath.Join(app, "Contents/MacOS/AgentQueue"),
		heavy:  filepath.Join(app, "Contents/MacOS/agent-heavy"),
		remote: filepath.Join(app, "Contents/MacOS/agent-remote"),
	}
}

// installAppOwnsHolder checks one lock holder against the macOS bundle's chain. helper is the file name of
// the holder's program: agent-heavy or agent-remote.
func installAppOwnsHolder(app, helper string, pid int) error {
	return installBundleChain(app).owns(helper, pid)
}

func (c installHolderChain) matches(actual, recorded string) bool {
	return actual == recorded || (c.deletedOK && actual == recorded+" (deleted)")
}

// owns fails closed: any evidence it cannot read, and any process that does not match, leaves the
// holder unowned, and the error says which.
func (c installHolderChain) owns(helper string, pid int) error {
	recorded := c.heavy
	if helper == "agent-remote" {
		recorded = c.remote
	}
	executable, err := installProcessExecutable(pid)
	if err != nil {
		return fmt.Errorf("holder %d cannot be read: %w", pid, err)
	} else if !c.matches(executable, recorded) {
		return fmt.Errorf("holder %d runs %s", pid, executable)
	}
	supervise, err := installProcessParent(pid)
	if err != nil {
		return fmt.Errorf("holder %d has no readable parent: %w", pid, err)
	} else if supervise <= 1 {
		return fmt.Errorf("holder %d has parent %d", pid, supervise)
	}
	executable, err = installProcessExecutable(supervise)
	if err != nil {
		return fmt.Errorf("parent %d of holder %d cannot be read: %w", supervise, pid, err)
	} else if !c.matches(executable, c.heavy) {
		return fmt.Errorf("parent %d of holder %d runs %s", supervise, pid, executable)
	}
	arguments, err := installProcessArguments(supervise)
	if err != nil {
		return fmt.Errorf("arguments of parent %d of holder %d cannot be read: %w", supervise, pid, err)
	} else if len(arguments) != 2 || arguments[1] != "supervise" {
		return fmt.Errorf("parent %d of holder %d is not agent-heavy supervise", supervise, pid)
	}
	app, err := installProcessParent(supervise)
	if err != nil {
		return fmt.Errorf("supervise %d of holder %d has no readable parent: %w", supervise, pid, err)
	} else if app <= 1 {
		return fmt.Errorf("supervise %d of holder %d has parent %d", supervise, pid, app)
	}
	executable, err = installProcessExecutable(app)
	if err != nil {
		return fmt.Errorf("app %d of holder %d cannot be read: %w", app, pid, err)
	} else if !c.matches(executable, c.app) {
		return fmt.Errorf("app %d of holder %d runs %s", app, pid, executable)
	}
	return nil
}
