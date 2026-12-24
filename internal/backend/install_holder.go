//go:build unix || windows

package backend

import (
	"fmt"
)

// The reads the chain makes, and the managed-service check that reads a loaded service's executable, as variables so a
// test can watch their order or make the kernel answer.
var (
	readProcessStart      = installProcessStart
	readProcessExecutable = installProcessExecutable
	readProcessParent     = installProcessParent
	readProcessArguments  = installProcessArguments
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

// matches compares the executable link of pid with the recorded path. The " (deleted)" form is accepted only when
// the process really runs an unlinked file: a file literally named "<path> (deleted)" is another file.
// parentIsOlder says whether a parent started no later than its child, from the start times the walk noted. A parent
// younger than its child is a recycled process id that names an unrelated process. Only Windows reuses ids this freely
// enough to enable it; Linux and macOS leave it true.
var parentIsOlder = func(parentStart, childStart string) bool { return true }

func (c installHolderChain) matches(pid int, actual, recorded string) bool {
	if samePath(actual, recorded) {
		return true
	}
	return c.deletedOK && actual == recorded+" (deleted)" && installProcessUnlinked(pid)
}

// owns fails closed: any evidence it cannot read, and any process that does not match, leaves the
// holder unowned, and the error says which.
func (c installHolderChain) owns(helper string, pid int) error {
	// A pid can be recycled while the chain is read, so each process must be the same one at the end as at the start.
	var seen []processStart
	err := c.walk(helper, pid, &seen)
	if err != nil {
		return err
	}
	for _, before := range seen {
		if after, err := readProcessStart(before.pid); err != nil || after != before.start {
			return fmt.Errorf("process %d changed while its ownership was checked", before.pid)
		}
	}
	return nil
}

type processStart struct {
	pid   int
	start string
}

func (c installHolderChain) walk(helper string, pid int, seen *[]processStart) error {
	// A process is noted before anything else is read about it, so a pid recycled mid-check shows as a different start time.
	note := func(pid int, label string) error {
		start, err := readProcessStart(pid)
		if err != nil {
			return fmt.Errorf("%s cannot be read: %w", label, err)
		}
		*seen = append(*seen, processStart{pid, start})
		return nil
	}
	recorded := c.heavy
	if helper == "agent-remote" {
		recorded = c.remote
	}
	if err := note(pid, fmt.Sprintf("holder %d", pid)); err != nil {
		return err
	}
	executable, err := readProcessExecutable(pid)
	if err != nil {
		return fmt.Errorf("holder %d cannot be read: %w", pid, err)
	} else if !c.matches(pid, executable, recorded) {
		return fmt.Errorf("holder %d runs %s", pid, executable)
	}
	supervise, err := readProcessParent(pid)
	if err != nil {
		return fmt.Errorf("holder %d has no readable parent: %w", pid, err)
	} else if supervise <= 1 {
		return fmt.Errorf("holder %d has parent %d", pid, supervise)
	}
	if err := note(supervise, fmt.Sprintf("parent %d of holder %d", supervise, pid)); err != nil {
		return err
	}
	if n := len(*seen); !parentIsOlder((*seen)[n-1].start, (*seen)[n-2].start) {
		return fmt.Errorf("parent %d of holder %d started after it: the id was reused", supervise, pid)
	}
	executable, err = readProcessExecutable(supervise)
	if err != nil {
		return fmt.Errorf("parent %d of holder %d cannot be read: %w", supervise, pid, err)
	} else if !c.matches(supervise, executable, c.heavy) {
		return fmt.Errorf("parent %d of holder %d runs %s", supervise, pid, executable)
	}
	arguments, err := readProcessArguments(supervise)
	if err != nil {
		return fmt.Errorf("arguments of parent %d of holder %d cannot be read: %w", supervise, pid, err)
	} else if len(arguments) != 2 || arguments[1] != "supervise" {
		return fmt.Errorf("parent %d of holder %d is not agent-heavy supervise", supervise, pid)
	}
	app, err := readProcessParent(supervise)
	if err != nil {
		return fmt.Errorf("supervise %d of holder %d has no readable parent: %w", supervise, pid, err)
	} else if app <= 1 {
		return fmt.Errorf("supervise %d of holder %d has parent %d", supervise, pid, app)
	}
	if err := note(app, fmt.Sprintf("app %d of holder %d", app, pid)); err != nil {
		return err
	}
	if n := len(*seen); !parentIsOlder((*seen)[n-1].start, (*seen)[n-2].start) {
		return fmt.Errorf("app %d of holder %d started after its supervise: the id was reused", app, pid)
	}
	executable, err = readProcessExecutable(app)
	if err != nil {
		return fmt.Errorf("app %d of holder %d cannot be read: %w", app, pid, err)
	} else if !c.matches(app, executable, c.app) {
		return fmt.Errorf("app %d of holder %d runs %s", app, pid, executable)
	}
	return nil
}
