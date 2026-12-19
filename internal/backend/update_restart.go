package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
	"github.com/Dunky13/agent-job-queue/internal/census"
)

// An update restart keeps running jobs: the app drains intake, the daemon
// prepares by writing a private marker, and the next daemon adopts the running
// workers instead of pausing the queue. See ADR 0005 and the spec's section 10.
const (
	updateRestartVersion = 1
	// updatePrepareWait bounds how long prepare waits for starting rows, which a restarted daemon would fail.
	updatePrepareWait = 30 * time.Second
	// updatePrepareTimeout resumes dispatch when the app never quits after a prepare.
	updatePrepareTimeout = 10 * time.Minute
)

// minimumAdoptableBuild: raise it
// whenever a change breaks the compatibility rules in ADR 0005: additive queue
// store migrations, backward compatible socket operations, retained bundles.
// Must be <= the first main build that can write the marker.
const minimumAdoptableBuild = 390

func updateRestartPath(g *Gate) string { return filepath.Join(g.State, "update-restart.json") }

// installedBuild is this daemon's own build number: the image's on Linux and Windows, else from the completed installation's
// identity, or 0 when it is unknown (an untracked build or unreadable metadata).
func installedBuild(g *Gate) int {
	// A package upgrade replaces build-info.json under a running Linux daemon, and Windows has no installer to write one yet,
	// so the build linked into its own image is what it runs (ADR 0014, decision 9). An untracked build has none.
	if own := buildinfo.Number(); (runtime.GOOS == "linux" || runtime.GOOS == "windows") && own > 0 {
		return own
	}
	if g.Data == "" {
		return 0
	}
	info, err := installReadInfo(filepath.Join(g.Data, "build-info.json"))
	if err != nil || info.Build == nil {
		return 0
	}
	return *info.Build
}

// updateRestartAdoptable returns nil only for a marker this daemon may resume from.
// A missing marker returns os.ErrNotExist; every other error means the queue pauses.
func updateRestartAdoptable(g *Gate, now time.Time, own int) error {
	value, err := ReadPrivate(updateRestartPath(g))
	if err != nil {
		return err
	}
	version, _ := integer(value["version"])
	pid, _ := integer(value["daemonPid"])
	build, _ := integer(value["build"])
	boot, birth := text(value["boot"]), text(value["daemonBirth"])
	expires, parseErr := time.Parse(time.RFC3339Nano, text(value["expiresAt"]))
	if _, preparedErr := time.Parse(time.RFC3339Nano, text(value["preparedAt"])); len(value) != 7 || version != updateRestartVersion ||
		pid <= 1 || birth == "" || build < 1 || parseErr != nil || preparedErr != nil {
		return errors.New("Invalid update restart marker")
	}
	if !expires.After(now) {
		return errors.New("The update restart marker has expired")
	}
	snapshot, err := queueProcessSnapshot()
	if err != nil {
		return err
	}
	if snapshot.Boot != boot {
		return errors.New("The update restart marker belongs to another boot")
	}
	if _, liveness := snapshot.Processes.Identify(pid, birth); liveness == census.Alive {
		return errors.New("The daemon that prepared the update restart is still running")
	}
	if own < 1 || build < minimumAdoptableBuild || build > own {
		return fmt.Errorf("Build %d is outside the adoptable range %d to %d", build, minimumAdoptableBuild, own)
	}
	return nil
}

// prepareRestart stops dispatching and, once no row is starting, writes the marker.
// It never blocks: the caller polls, so the daemon's lock is never held for long.
// session names the polling prepare call; an older caller sends none.
func (d *queueDaemon) prepareRestart(session string) (Object, error) {
	// finishAdoption would cancel a restart prepared before it ran, so refuse until it has.
	if d.adopted != nil {
		return Object{"ready": false, "adopting": true}, nil
	}
	// A poll that reaches the daemon after its session was cancelled would hold dispatch for ten minutes.
	if session != "" && session == d.cancelledSession {
		return Object{"ready": false, "cancelled": true}, nil
	}
	d.restartSession = session
	now := d.clock()
	if d.restartUntil.IsZero() {
		d.restartUntil = now.Add(updatePrepareTimeout)
	}
	jobs, e := d.store.unfinishedJobs()
	if e != nil {
		return nil, e
	}
	for _, j := range jobs {
		if j.phase == "starting" && !taskIsLease(j.task) {
			return Object{"ready": false}, nil
		}
	}
	build := installedBuild(d.g)
	if build == 0 {
		// Without a known build nothing could adopt: the restart takes today's paused path.
		return Object{"ready": true, "adoptable": false}, nil
	}
	identity, e := d.lockedDaemonIdentity()
	if e != nil {
		return nil, e
	}
	expires := now.Add(updatePrepareTimeout)
	if until, draining, e := drainUntil(d.g); e != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy daemon: cannot read the drain expiry for the update restart marker:", e)
	} else if draining {
		expires = until
	}
	if e = WritePrivate(updateRestartPath(d.g), Object{"version": updateRestartVersion, "boot": identity.BootUUID,
		"daemonPid": identity.PID, "daemonBirth": identity.Birth, "build": build,
		"preparedAt": now.UTC().Format(time.RFC3339Nano), "expiresAt": expires.UTC().Format(time.RFC3339Nano)}); e != nil {
		return nil, e
	}
	return Object{"ready": true, "adoptable": true}, nil
}

// cancelRestart resumes dispatch and removes the marker.
func (d *queueDaemon) cancelRestart() error {
	// While adopting, the marker is the crash-safe record of the resume; only finishAdoption removes it.
	if d.adopted != nil {
		return nil
	}
	d.restartUntil = time.Time{}
	d.cancelledSession, d.restartSession = d.restartSession, ""
	if e := os.Remove(updateRestartPath(d.g)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return nil
}

// noteAdopted records the rows that survived the restart, so a worker that vanished
// without publishing is reported as lost during the update.
func (d *queueDaemon) noteAdopted() error {
	jobs, e := d.store.unfinishedJobs()
	if e != nil {
		return e
	}
	d.adopted = map[int]bool{}
	for _, j := range jobs {
		if j.phase == "running" && !taskIsLease(j.task) {
			d.adopted[j.id] = true
		}
	}
	return nil
}

// finishAdoption runs after the first successful tick; a crash before it finds the marker again.
func (d *queueDaemon) finishAdoption() {
	count := len(d.adopted)
	// Only workers that vanished during the gap are "lost during update"; a later death is an ordinary one.
	d.adopted = nil
	if e := d.cancelRestart(); e != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy daemon: cannot remove the update restart marker:", e)
	}
	fmt.Fprintf(os.Stderr, "agent-heavy daemon: Resumed after update: %d running jobs re-adopted\n", count)
}

// noteLostWorker tells the attached caller, through the job's own log, why it exits 125.
func (d *queueDaemon) noteLostWorker(j queueJob) {
	// A worker that published just after the snapshot was read is not lost.
	if !d.adopted[j.id] {
		return
	}
	if _, settled, e := d.store.settledAttempt(j); e != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy daemon: cannot tell whether the worker was lost during the update:", e)
		return
	} else if settled {
		return
	}
	file, e := openPrivate(d.g.LogPathFromTask(j.id, j.task), openAppendNoFollow)
	if e != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy daemon: cannot note the lost worker in the job log:", e)
		return
	}
	defer file.Close()
	fmt.Fprintln(file, "agent-heavy: worker lost during update; its exit status is unknown, so the job is reported as 125")
}

const updateRestartUsage = "Usage: agent-heavy update-restart prepare --json | cancel"

// UpdateRestartMain is the app's gate: prepare before Sparkle quits the app, cancel when the install does not happen.
func UpdateRestartMain(g *Gate, args []string) (int, error) {
	// One session per prepare call, so its own late polls cannot outlive a cancel.
	session := token()
	control := func(op string) (Object, error) { return g.QueueControl(op, Object{"session": session}) }
	switch {
	case len(args) == 2 && args[0] == "prepare" && args[1] == "--json":
		return prepareUntilReady(control, updatePrepareWait, os.Stdout)
	case len(args) == 1 && args[0] == "cancel":
		if _, err := control("cancel-restart"); err != nil {
			return 125, err
		}
		return 0, nil
	}
	return 125, usageError(updateRestartUsage)
}

// prepareUntilReady polls prepare-restart every 200 ms for up to wait. Whenever it gives up it cancels,
// so dispatch resumes, and says so only if the cancel worked.
func prepareUntilReady(control func(op string) (Object, error), wait time.Duration, out io.Writer) (int, error) {
	return prepareUntilReadyContext(context.Background(), control, wait, out)
}

// prepareUntilReadyContext stops polling as soon as ctx ends and leaves the cancel to whoever ended it: the update
// gate's `cancel` command resumes dispatch, and a control call on a cancelled context could not.
func prepareUntilReadyContext(ctx context.Context, control func(op string) (Object, error), wait time.Duration, out io.Writer) (int, error) {
	deadline := time.Now().Add(wait)
	adopting := false
	for {
		if ctx.Err() != nil {
			return 1, ctx.Err()
		}
		result, err := control("prepare-restart")
		if ctx.Err() != nil {
			return 1, ctx.Err()
		}
		if err != nil {
			return 125, errors.Join(err, cancelAfterRefusal(control))
		}
		if ready, _ := result["ready"].(bool); ready {
			return 0, json.NewEncoder(out).Encode(result)
		}
		// Cancelled meanwhile: nothing is armed, and dispatch already resumed.
		if cancelled, _ := result["cancelled"].(bool); cancelled {
			return 1, errors.New("The update restart was cancelled; dispatch resumed")
		}
		adopting, _ = result["adopting"].(bool)
		// Reaching the deadline ends the wait: with a zero wait the clock may not have ticked since the deadline was set,
		// as on Windows, whose clock is coarser than the call.
		if !time.Now().Before(deadline) {
			if cancelErr := cancelAfterRefusal(control); cancelErr != nil {
				return 1, cancelErr
			}
			if adopting {
				return 1, errors.New("The queue is still resuming after an update; try again shortly")
			}
			return 1, errors.New("Jobs are still starting; dispatch resumed, try again shortly")
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return 1, ctx.Err()
		}
	}
}

func cancelAfterRefusal(control func(op string) (Object, error)) error {
	if _, err := control("cancel-restart"); err != nil {
		return fmt.Errorf("could not cancel the update restart (a daemon that prepared one resumes dispatch by itself after 10 minutes): %w", err)
	}
	return nil
}
