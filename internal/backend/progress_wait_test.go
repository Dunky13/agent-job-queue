package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A job takes several steps to start: its client writes the payload, the daemon
// records the row, claims an attempt, starts the worker, the worker claims its group
// and starts the command. On a starved host each step can take seconds, so a fixed
// clock over the whole chain fails a queue that is still advancing. These waits
// measure progress instead: the bound is how long nothing observable may change, it
// starts again at every change, and limit caps the whole wait so a state that keeps
// flapping still fails.
const (
	progressStall = 20 * time.Second
	progressLimit = 2 * time.Minute
	progressPoll  = 25 * time.Millisecond
)

// progressWait polls observe until it reports that the condition holds. state is a
// description of everything observable that can advance; a state that differs from
// the previous one is a step. now and pause are the clock, so a test can run a
// whole wait on a controlled one.
type progressWait struct {
	stall, limit time.Duration
	now          func() time.Time
	pause        func()
	observe      func() (state string, holds bool)
	// ended says why the waited-for work can no longer advance, or is empty.
	ended func() string
	// detail is added to a failure, for what only the caller recorded.
	detail func() string
}

// run returns nil once the condition holds. A failure names the step the wait
// stopped at and how long each step took.
func (w progressWait) run() error {
	began := w.now()
	var steps []string
	var last string
	changed := began
	for {
		state, holds := w.observe()
		at := w.now()
		if state != last || len(steps) == 0 {
			steps = append(steps, fmt.Sprintf("%s: %s", at.Sub(began).Round(time.Millisecond), state))
			last, changed = state, at
		}
		if holds {
			return nil
		}
		reason := ""
		if w.ended != nil {
			reason = w.ended()
		}
		switch {
		case reason != "":
		case at.Sub(changed) >= w.stall:
			reason = fmt.Sprintf("nothing changed for %s", at.Sub(changed).Round(time.Millisecond))
		case at.Sub(began) >= w.limit:
			reason = fmt.Sprintf("still advancing after the overall limit of %s", w.limit)
		}
		if reason != "" {
			// The condition can become true, and the caller end, between the observation
			// and the check above: a result reached that way is a success.
			if _, holds = w.observe(); holds {
				return nil
			}
			message := fmt.Sprintf("%s; stopped at %q after %s; steps (elapsed: state):\n\t%s", reason, last, at.Sub(began).Round(time.Millisecond), strings.Join(steps, "\n\t"))
			if w.detail != nil {
				message += "\n" + w.detail()
			}
			return fmt.Errorf("%s", message)
		}
		w.pause()
	}
}

// snapshotPolls records what polling Snapshot saw, so a failed wait can say.
type snapshotPolls struct {
	started              time.Time
	calls, failed, tasks int
	lastErr              error
	slowest              time.Duration
}

func (p *snapshotPolls) poll(g *Gate) (Object, error) {
	if p.started.IsZero() {
		p.started = time.Now()
	}
	began := time.Now()
	snapshot, err := g.Snapshot()
	p.calls++
	p.slowest = max(p.slowest, time.Since(began))
	if err != nil {
		p.failed, p.lastErr = p.failed+1, err
		return nil, err
	}
	p.tasks = len(obj(snapshot["tasks"]))
	return snapshot, nil
}

func (p *snapshotPolls) String() string {
	return fmt.Sprintf("snapshot polls over %s: %d calls, %d failed (last error: %v), slowest %s, tasks in the last answer: %d", time.Since(p.started).Round(time.Millisecond), p.calls, p.failed, p.lastErr, p.slowest, p.tasks)
}

// progressState describes what the daemon and the clients have done so far,
// without asking the daemon: payload files the clients wrote, and each unfinished
// row with its phase and whether its worker has claimed it.
func (f *daemonFixture) progressState() string {
	var state strings.Builder
	if entries, err := os.ReadDir(f.gate.Jobs); err == nil {
		fmt.Fprintf(&state, "%d payloads written", len(entries))
	}
	store, err := queueReadOnlyStore(f.gate)
	if err != nil {
		state.WriteString("; store not readable yet")
		return state.String()
	}
	defer store.close()
	jobs, err := store.unfinishedJobs()
	if err != nil {
		state.WriteString("; rows not readable")
		return state.String()
	}
	for _, j := range jobs {
		fmt.Fprintf(&state, "; row %d %s", j.id, j.phase)
		if j.worker != nil {
			state.WriteString(" with a worker")
		}
	}
	return state.String()
}

// clientEnded says why a client that ended cannot go on, or is empty. It only
// looks: the client's result stays readable through done for client.wait.
func clientEnded(c *queueClient) func() string {
	if c == nil {
		return nil
	}
	return func() string {
		select {
		case <-c.exited:
			return fmt.Sprintf("the caller ended first: %v out=%q err=%q", c.exitErr, tail([]byte(c.out.String()), 2000), tail([]byte(c.errors.String()), 2000))
		default:
			return ""
		}
	}
}

func (f *daemonFixture) waitProgress(c *queueClient, holds func() bool, detail func() string) {
	f.t.Helper()
	err := progressWait{
		stall: progressStall, limit: progressLimit, now: time.Now, pause: func() { time.Sleep(progressPoll) },
		observe: func() (string, bool) { return f.progressState(), holds() },
		ended:   clientEnded(c),
		detail:  detail,
	}.run()
	if err != nil {
		f.t.Fatal(err)
	}
}

// untilStarted waits until the command of the job c submitted has written marker
// in the fixture directory. c may be nil when the job's caller is meant to be gone.
func (f *daemonFixture) untilStarted(c *queueClient, marker string) {
	f.t.Helper()
	path := filepath.Join(f.root, marker)
	f.waitProgress(c, func() bool { _, err := os.Stat(path); return err == nil }, nil)
}

// waitJobs waits until the daemon reports n jobs. A client that is still submitting
// is progress: its payload file and the row it leads to change the observed state.
func (f *daemonFixture) waitJobs(n int) {
	f.t.Helper()
	var polls snapshotPolls
	f.waitProgress(nil, func() bool {
		snapshot, err := polls.poll(f.gate)
		return err == nil && len(obj(snapshot["tasks"])) == n
	}, polls.String)
}

// stepClock is a controlled clock: pausing advances it by tick, and the script of
// observations moves one entry on at a time.
type stepClock struct {
	at   time.Time
	tick time.Duration
}

func (c *stepClock) now() time.Time { return c.at }
func (c *stepClock) pause()         { c.at = c.at.Add(c.tick) }

func TestProgressWaitFollowsProgressNotTheClock(t *testing.T) {
	steps := []string{"payload written", "row queued", "row starting", "row running with a worker"}
	// script is what a poll sees at each second of the controlled clock: each step
	// takes dwell seconds, then the marker appears.
	script := func(clock *stepClock, dwell int, began time.Time) func() (string, bool) {
		return func() (string, bool) {
			second := int(clock.now().Sub(began) / time.Second)
			if at := second / dwell; at < len(steps) {
				return steps[at], false
			}
			return steps[len(steps)-1], true
		}
	}
	run := func(dwell int, ended func() string) error {
		clock := &stepClock{at: time.Unix(1_000_000, 0), tick: time.Second}
		return progressWait{stall: progressStall, limit: progressLimit, now: clock.now, pause: clock.pause, observe: script(clock, dwell, clock.at), ended: ended}.run()
	}
	t.Run("each step slower than the old fixed 8 s still passes", func(t *testing.T) {
		// 4 steps of 15 s: 60 s in all, and every step longer than 8 s.
		if err := run(15, nil); err != nil {
			t.Fatalf("a queue that advanced every 15 s failed: %v", err)
		}
	})
	t.Run("a step that stalls fails and names where", func(t *testing.T) {
		err := run(21, nil)
		if err == nil {
			t.Fatal("a stalled step passed")
		}
		for _, want := range []string{"nothing changed for 20s", `stopped at "payload written"`, "0s: payload written"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the failure lacks %q:\n%v", want, err)
			}
		}
	})
	t.Run("the condition and the caller's end between the two reads is a success", func(t *testing.T) {
		clock := &stepClock{at: time.Unix(1_000_000, 0), tick: time.Second}
		client := &queueClient{done: make(chan error, 1), exited: make(chan struct{})}
		reads := 0
		// The first read finds nothing. The marker then appears and the client ends,
		// as on a stalled runner, before the wait asks whether the client ended.
		observe := func() (string, bool) {
			reads++
			if reads == 1 {
				return "row running with a worker", false
			}
			return "row running with a worker", true
		}
		err := progressWait{stall: progressStall, limit: progressLimit, now: clock.now, pause: clock.pause, observe: func() (string, bool) {
			state, holds := observe()
			if reads == 1 {
				client.end(errors.New("exit status 7"))
			}
			return state, holds
		}, ended: clientEnded(client)}.run()
		if err != nil {
			t.Fatalf("a result reached before the caller ended failed: %v", err)
		}
		select {
		case result := <-client.done:
			if result == nil || result.Error() != "exit status 7" {
				t.Fatalf("the client's result was lost: %v", result)
			}
		default:
			t.Fatal("the client's result is no longer readable")
		}
	})
	t.Run("a caller that ended fails at once", func(t *testing.T) {
		err := run(15, func() string { return "the caller ended first" })
		if err == nil || !strings.Contains(err.Error(), "the caller ended first") || !strings.Contains(err.Error(), "stopped at") {
			t.Fatalf("an ended caller was not reported with its step: %v", err)
		}
	})
	t.Run("a state that keeps changing stops at the overall limit", func(t *testing.T) {
		clock := &stepClock{at: time.Unix(1_000_000, 0), tick: time.Second}
		err := progressWait{stall: progressStall, limit: progressLimit, now: clock.now, pause: clock.pause, observe: func() (string, bool) {
			return fmt.Sprintf("flap %d", clock.now().Unix()), false
		}}.run()
		if err == nil || !strings.Contains(err.Error(), "overall limit") {
			t.Fatalf("a flapping state did not hit the limit: %v", err)
		}
	})
}
