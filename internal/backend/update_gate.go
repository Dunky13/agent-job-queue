package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
)

// The update restart gate (ADR 0014, decision 7). A shell starts `update-gate run` when its updater is
// ready to relaunch and releases the relaunch when the command reports ready. The gate drains intake
// for a bounded time, asks the daemon to prepare a restart (running jobs are re-adopted by the new
// daemon, ADR 0005), retries a refusal every minute and keeps a lapsed drain closed. Progress is
// JSON lines on stdout. `cancel` ends a session that did not relaunch and `release` ends the drain
// after the relaunch, each only for a drain this flow began.

const (
	// updateGateDrain is the drain the gate begins, long enough to outlast an update.
	updateGateDrain = 4 * time.Hour
	// updateGateRetry is how long a refused prepare waits before it is asked again.
	updateGateRetry = time.Minute
	updateGateWait  = "Update ready: waiting for starting jobs before it restarts"
)

// updateGateLine is one line of the progress channel.
type updateGateLine struct {
	// Phase is draining, waiting, ready or cancelled.
	Phase   string `json:"phase"`
	Message string `json:"message,omitempty"`
	// Adoptable is set on ready: whether the restarted daemon can adopt running jobs.
	Adoptable *bool `json:"adoptable,omitempty"`
}

// updateDrainRecord is the marker's content: the drain this flow began, by its exact expiry. A drain
// whose expiry differs (an operator's own, or one they extended) is never released.
type updateDrainRecord struct {
	until     time.Time
	wasPaused bool
	// session names the update session that began it, so a cancel for an earlier session never touches a newer one's.
	session string
}

func updateDrainMarker(g *Gate) string { return filepath.Join(g.State, "update-drain.json") }

// updateDrain is the update flow's drain. The marker is private to the account and lives only as long
// as the drain.
type updateDrain struct {
	g   *Gate
	now func() time.Time
	// session is this flow's session, recorded in its marker.
	session string
	// paused reports whether the queue is paused now, which needs the daemon.
	paused func() (bool, error)
}

func newUpdateDrain(g *Gate) *updateDrain {
	return &updateDrain{g: g, now: time.Now, paused: func() (bool, error) {
		snapshot, err := g.ActiveSnapshot()
		if err != nil {
			return false, err
		}
		// Only a queue known to be running is resumed on release: any other status counts as paused.
		return defaultGroup(snapshot)["status"] != "Running", nil
	}}
}

// record is the recorded drain while it can still be live. A missing, unreadable, foreign or lapsed
// marker is none.
func (d *updateDrain) record() *updateDrainRecord {
	marker := updateDrainMarker(d.g)
	if info, err := lstat(filepath.Dir(marker)); err != nil || !info.IsDir() || !ownedByCurrentUser(info) || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return nil
	}
	raw, err := readPrivateFile(marker, 4096)
	if err != nil {
		return nil
	}
	value, err := decodeStrictObject(raw)
	if err != nil {
		return nil
	}
	text, okUntil := value["drainUntil"].(string)
	paused, okPaused := value["wasPaused"].(bool)
	// The marker of the Swift gate that ran before this build has these two keys and no session. It is accepted as
	// ours, with no session, so the first update onto this build still releases the drain that gate began.
	session, okSession := "", len(value) == 2
	if len(value) == 3 {
		session, okSession = value["session"].(string)
	}
	until, parseErr := time.Parse(time.RFC3339, text)
	if !okUntil || !okPaused || !okSession || parseErr != nil || !until.After(d.now()) {
		return nil
	}
	return &updateDrainRecord{until, paused, session}
}

// decodeStrictObject is decodeObject that also refuses a repeated top-level key, which the decoder
// would silently resolve to the last one.
func decodeStrictObject(raw []byte) (Object, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("Expected a JSON object")
	}
	seen := map[string]bool{}
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return nil, errors.New("Duplicate or invalid key")
		}
		seen[name] = true
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return decodeObject(raw)
}

func (d *updateDrain) removeMarker() { _ = os.Remove(updateDrainMarker(d.g)) }

// begin closes intake and records it. A failed drain is reported and the update proceeds: the drain only
// protects callers.
func (d *updateDrain) begin(ctx context.Context, log io.Writer) {
	unlock, err := updateGateLock(d.g)
	if err != nil {
		fmt.Fprintln(log, "agent-heavy: the update drain failed, continuing:", err)
		return
	}
	defer unlock()
	d.beginLocked(ctx, log)
}

// beginLocked does nothing once ctx ended: a gate that was cancelled must not drain again behind its
// own release, which holds the same lock.
func (d *updateDrain) beginLocked(ctx context.Context, log io.Writer) {
	if ctx.Err() != nil {
		return
	}
	if err := d.tryBegin(); err != nil {
		fmt.Fprintln(log, "agent-heavy: the update drain failed, continuing:", err)
	}
}

func (d *updateDrain) tryBegin() error {
	if err := d.g.Prepare(); err != nil {
		return err
	}
	if live, draining, err := drainUntil(d.g); err == nil && draining {
		// Our own drain from an earlier call keeps its marker; anything else is not ours.
		if ours := d.record(); ours == nil || !ours.until.Equal(live) {
			d.removeMarker()
		}
		return nil
	}
	d.removeMarker()
	paused, err := d.paused()
	if err != nil {
		return err
	}
	until := drainExpiry(d.now(), updateGateDrain)
	if err := WritePrivate(drainPath(d.g), Object{"until": until.Format(time.RFC3339)}); err != nil {
		return err
	}
	return WritePrivate(updateDrainMarker(d.g), Object{"drainUntil": until.Format(time.RFC3339), "wasPaused": paused, "session": d.session})
}

// keepClosed keeps this flow's drain closed while the update waits. False when it was lifted before its
// expiry: someone undrained on purpose, so the marker goes and intake stays open. A lapsed or
// never-taken drain is begun again.
func (d *updateDrain) keepClosed(ctx context.Context, log io.Writer) bool {
	unlock, err := updateGateLock(d.g)
	if err != nil {
		return true
	}
	defer unlock()
	if ctx.Err() != nil {
		return true
	}
	ours := d.record()
	if ours == nil {
		d.beginLocked(ctx, log)
		return true
	}
	live, draining, err := drainUntil(d.g)
	if err != nil {
		return true
	}
	if !draining {
		d.removeMarker()
		return false
	}
	// An operator's replacement drain is theirs from now on.
	if !live.Equal(ours.until) {
		d.removeMarker()
	}
	return true
}

// release is one attempt per relaunch: the marker goes either way, and an unreleased drain expires on
// its own. Only a queue known to be running is resumed; a paused one stays paused.
func (d *updateDrain) release(log io.Writer) {
	if unlock, err := updateGateLock(d.g); err == nil {
		defer unlock()
	}
	d.releaseLocked(log)
}

func (d *updateDrain) releaseLocked(log io.Writer) {
	ours := d.record()
	d.removeMarker()
	if ours == nil {
		return
	}
	if live, draining, err := drainUntil(d.g); err != nil || !draining || !live.Equal(ours.until) {
		return
	}
	args := []string(nil)
	if ours.wasPaused {
		args = []string{"--keep-paused"}
	}
	if _, err := UndrainMain(d.g, args); err != nil {
		fmt.Fprintln(log, "agent-heavy: the update drain could not be released; it expires on its own:", err)
	}
}

// updatePrepareAttempt is one prepare, with its own session: a give-up cancels its session for good on the
// daemon, so a retry that reused it would be refused for ever.
func updatePrepareAttempt(ctx context.Context, control func(string, Object) (Object, error), wait time.Duration) (bool, error) {
	session := token()
	var out bytes.Buffer
	if _, err := prepareUntilReadyContext(ctx, func(op string) (Object, error) { return control(op, Object{"session": session}) }, wait, &out); err != nil {
		return false, err
	}
	result, err := decodeObject(bytes.TrimSpace(out.Bytes()))
	if err != nil {
		return false, err
	}
	adoptable, _ := result["adoptable"].(bool)
	return adoptable, nil
}

// updateGate is the retry loop. Everything outside the process is injected.
type updateGate struct {
	g     *Gate
	drain *updateDrain
	// prepare asks the daemon to prepare a restart; nil error means ready.
	prepare func(context.Context) (adoptable bool, err error)
	// daemonless reports that no daemon holds the queue's lock.
	daemonless func() bool
	// sleep waits out a retry and returns early with an error when ctx ends.
	sleep func(context.Context, time.Duration) error
	emit  func(updateGateLine)
	log   io.Writer
}

func newUpdateGate(g *Gate, emit func(updateGateLine)) *updateGate {
	return &updateGate{
		g: g, drain: newUpdateDrain(g), emit: emit, log: os.Stderr,
		daemonless: func() bool { return daemonLockFree(g) },
		prepare: func(ctx context.Context) (bool, error) {
			return updatePrepareAttempt(ctx, g.QueueControl, updatePrepareWait)
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-timer.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
}

// run returns nil once the restart is prepared. With no daemon there is nothing to prepare and no marker
// is written, so the next daemon takes the paused restart of ADR 0005 and re-adopts what still runs.
func (u *updateGate) run(ctx context.Context) error {
	u.emit(updateGateLine{Phase: "draining"})
	if u.daemonless() {
		no := false
		u.emit(updateGateLine{Phase: "ready", Adoptable: &no, Message: "No queue daemon is running, so the restarted queue starts paused and re-adopts running jobs."})
		return nil
	}
	u.drain.begin(ctx, u.log)
	lifted := false
	for ctx.Err() == nil {
		adoptable, err := u.prepare(ctx)
		if err == nil {
			u.emit(updateGateLine{Phase: "ready", Adoptable: &adoptable})
			return nil
		}
		// A prepare still in flight when the session ended must not show a refusal.
		if ctx.Err() != nil {
			break
		}
		fmt.Fprintln(u.log, "agent-heavy: could not prepare the queue for an update restart, retrying:", err)
		u.emit(updateGateLine{Phase: "waiting", Message: updateGateWait})
		if u.sleep(ctx, updateGateRetry) != nil {
			break
		}
		// A lapsed drain closes again; one lifted on purpose stays open for the rest of the session.
		if !lifted && !u.drain.keepClosed(ctx, u.log) {
			lifted = true
		}
	}
	u.emit(updateGateLine{Phase: "cancelled"})
	return errors.New("The update gate was cancelled")
}

const updateGateUsage = "Usage: agent-heavy update-gate run [--json] [--session ID] | cancel [--session ID] | release"

var updateGateSessionPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// updateGateOptions reads [--json] [--session ID] after the command word.
func updateGateOptions(args []string, json bool) (session string, ok bool) {
	for i := 0; i < len(args); i++ {
		switch {
		case json && args[i] == "--json":
		case args[i] == "--session" && i+1 < len(args) && updateGateSessionPattern.MatchString(args[i+1]):
			session = args[i+1]
			i++
		default:
			return "", false
		}
	}
	return session, true
}

// UpdateGateMain is the shell's gate: run before the updater relaunches, cancel when the session ended
// without a relaunch, release once the relaunched queue is up.
func UpdateGateMain(g *Gate, args []string) (int, error) {
	if len(args) == 0 {
		return 125, usageError(updateGateUsage)
	}
	switch args[0] {
	case "run":
		session, ok := updateGateOptions(args[1:], true)
		if !ok {
			return 125, usageError(updateGateUsage)
		}
		// The shell ends the run with SIGTERM or its lifeline, and either one cancels it, including a control call in flight.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g.controlContext = ctx
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		lifeline.Notify(signals)
		defer signal.Stop(signals)
		go func() {
			select {
			case <-signals:
				cancel()
			case <-ctx.Done():
			}
		}()
		encoder := json.NewEncoder(os.Stdout)
		gate := newUpdateGate(g, func(line updateGateLine) { _ = encoder.Encode(line) })
		gate.drain.session = session
		if err := gate.run(ctx); err != nil {
			return 1, err
		}
		return 0, nil
	case "cancel":
		session, ok := updateGateOptions(args[1:], false)
		if !ok {
			return 125, usageError(updateGateUsage)
		}
		drain := newUpdateDrain(g)
		// Under the drain lock, so no run of this or another session drains in between.
		unlock, err := updateGateLock(g)
		if err != nil {
			return 125, err
		}
		defer unlock()
		if ours := drain.record(); ours != nil && session != "" && ours.session != session {
			// A newer session has begun its own drain: this cancel belongs to one that is gone.
			return 0, nil
		}
		if !daemonLockFree(g) {
			// Dispatch resumes on its own after ten minutes if this cannot be told, so it is reported, not fatal.
			if _, err := g.QueueControl("cancel-restart", Object{"session": ""}); err != nil {
				fmt.Fprintln(os.Stderr, "agent-heavy: could not cancel the update restart; dispatch resumes on its own after ten minutes:", err)
			}
		}
		drain.releaseLocked(os.Stderr)
		return 0, nil
	case "release":
		if len(args) != 1 {
			return 125, usageError(updateGateUsage)
		}
		newUpdateDrain(g).release(os.Stderr)
		return 0, nil
	}
	return 125, usageError(updateGateUsage)
}
