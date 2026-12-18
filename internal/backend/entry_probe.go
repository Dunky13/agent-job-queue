package backend

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// The entry probe (ADR 0014, decision 9, Linux only). A package upgrade replaces
// the binaries while the old daemon runs, so a CLI that is newer than the daemon
// would speak to it with the wrong build. Once, at entry, before any request that
// changes state, the CLI asks the daemon through its socket which build it runs.
// If that build is older, the CLI executes the daemon's own image with a marker
// argument, so it happens at most once, and the re-executed image never probes.
//
// Where it lives, and where it must not:
//   - Main calls it for the commands that talk to the queue, never from
//     QueueControl, so a command that is waiting is never re-executed after its
//     first request and an `agent-heavy run` is never resubmitted.
//   - The daemon, `scheduler`, `execute-attempt` workers and `supervise` never
//     probe (probesAtEntry). `agent-remote serve` is another binary and never
//     reaches this code; its own report to the `agent-remote` CLI is WP5's seam
//     (see the spec's work package 5).
//
// "Older" compares the two embedded build numbers. A daemon without one reports
// 0, so it is older than every tracked build; a CLI without one (a development
// build) has nothing to be newer than and skips the probe. A newer daemon is
// ADR 0005's supported case: the CLI simply continues.
//
// A daemon the probe cannot reach is waited for until the control deadline, then
// the command fails: it never continues unprobed. The commands that must run with
// no daemon at all (the update gate, WP6b) will name themselves in probesAtEntry.

// reexecFlag is the marker that carries the build the CLI re-executed into.
// It is an argument, never an environment variable, because `run` forwards its
// environment to queue jobs.
const reexecFlag = "--reexec-build="

// takeReexecMarker removes a leading marker. The marker is only ever first.
func takeReexecMarker(args []string) (rest []string, build int, marked bool, err error) {
	if len(args) == 0 || !strings.HasPrefix(args[0], reexecFlag) {
		return args, 0, false, nil
	}
	build, err = strconv.Atoi(strings.TrimPrefix(args[0], reexecFlag))
	if err != nil || build < 0 {
		return nil, 0, false, usageError("Invalid re-execution marker")
	}
	return args[1:], build, true, nil
}

// probesAtEntry is false for the processes that must never re-execute.
func probesAtEntry(command string) bool {
	switch command {
	case "daemon", "scheduler", "execute-attempt", "supervise":
		return false
	}
	return true
}

// daemonImage is the daemon's running executable, opened through its /proc entry.
type daemonImage struct {
	build int
	exe   *os.File
}

// runEntryProbe is the decision, with the daemon lookup and the exec injected.
// A marked image was started for the build in marker; that must be its own
// build, or the exec reached the wrong file.
func runEntryProbe(command string, own int, marked bool, marker int, args []string, find func() (daemonImage, error), reexec func(daemonImage, []string) error) error {
	if marked {
		if marker != own {
			return fmt.Errorf("Re-executed into build %d, but the daemon runs build %d", own, marker)
		}
		return nil
	}
	if runtime.GOOS != "linux" || own == 0 || !probesAtEntry(command) {
		return nil
	}
	daemon, err := find()
	if err != nil {
		return err
	}
	defer daemon.exe.Close()
	if daemon.build >= own {
		return nil
	}
	if err := reexec(daemon, args); err != nil {
		return fmt.Errorf("Cannot continue as the daemon's build %d: %w", daemon.build, err)
	}
	return errors.New("Re-execution returned")
}

// entryProbe is runEntryProbe against the real daemon.
func (g *Gate) entryProbe(command string, own int, marked bool, marker int, args []string) error {
	return runEntryProbe(command, own, marked, marker, args, g.findDaemonImage, reexecInto)
}
