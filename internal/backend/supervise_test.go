package backend

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A manual clock: nothing happens until a test advances it, so the restart rules are tested without
// waiting for them.
type superviseFakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*superviseFakeTimer
}

type superviseFakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func newSuperviseFakeClock() *superviseFakeClock {
	return &superviseFakeClock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *superviseFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *superviseFakeClock) AfterFunc(d time.Duration, f func()) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &superviseFakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, timer)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		timer.stopped = true
	}
}

// Advance moves time forward and fires what became due, earliest first.
func (c *superviseFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *superviseFakeTimer
		for _, timer := range c.timers {
			if !timer.stopped && !timer.at.After(target) && (next == nil || timer.at.Before(next.at)) {
				next = timer
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		next.stopped = true
		if next.at.After(c.now) {
			c.now = next.at
		}
		c.mu.Unlock()
		next.f()
	}
}

func (c *superviseFakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, timer := range c.timers {
		if !timer.stopped {
			count++
		}
	}
	return count
}

type superviseFakeChild struct {
	pid        int
	exited     chan superviseExit
	terminated atomic.Int32
	killed     atomic.Int32
	// stubborn ignores Terminate, as a helper that hangs would.
	stubborn bool
	once     sync.Once
}

func (c *superviseFakeChild) PID() int                     { return c.pid }
func (c *superviseFakeChild) Exited() <-chan superviseExit { return c.exited }
func (c *superviseFakeChild) Terminate() {
	c.terminated.Add(1)
	if !c.stubborn {
		c.exit(superviseExit{signal: "terminated"})
	}
}
func (c *superviseFakeChild) Kill() {
	c.killed.Add(1)
	c.exit(superviseExit{signal: "killed"})
}
func (c *superviseFakeChild) exit(exit superviseExit) { c.once.Do(func() { c.exited <- exit }) }

type superviseFixture struct {
	t      *testing.T
	clock  *superviseFakeClock
	engine *supervisor
	*superviseLines
	mu        sync.Mutex
	children  map[helperName][]*superviseFakeChild
	spawnErr  map[helperName]error
	reachable atomic.Bool
	phone     atomic.Bool
	pinErr    error // guarded by mu
	pinFunc   func(helperName) error
	done      chan struct{}
	stubborn  bool
}

func newSuperviseFixture(t *testing.T) *superviseFixture {
	t.Helper()
	f := &superviseFixture{t: t, clock: newSuperviseFakeClock(), children: map[helperName][]*superviseFakeChild{}, spawnErr: map[helperName]error{}, done: make(chan struct{})}
	f.superviseLines = newSuperviseLines(t)
	f.engine = newSupervisor(superviseOptions{
		throttle: 10 * time.Second, grace: 8 * time.Second, killWait: 2 * time.Second, reachEvery: time.Millisecond,
		clock: f.clock,
		spawn: func(launch superviseLaunch) (superviseChild, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if err := f.spawnErr[launch.name]; err != nil {
				return nil, err
			}
			child := &superviseFakeChild{pid: 1000 + len(f.children[launch.name]) + 10*len(helperNames[:slices.Index(helperNames, launch.name)+1]), exited: make(chan superviseExit, 1), stubborn: f.stubborn}
			f.children[launch.name] = append(f.children[launch.name], child)
			return child, nil
		},
		reachable: f.reachable.Load,
		pin: func(name helperName) error {
			if f.pinFunc != nil {
				return f.pinFunc(name)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if name != helperRemote {
				return nil // as in production: only agent-remote is launched from a file on disk
			}
			return f.pinErr
		},
		phoneAccess: f.phone.Load,
		emit:        f.add,
	})
	return f
}

func (f *superviseFixture) start() {
	go func() {
		f.engine.run()
		close(f.done)
	}()
	f.t.Cleanup(func() {
		f.engine.post(stopEvent{})
		f.clock.Advance(time.Minute)
		select {
		case <-f.done:
		case <-time.After(10 * time.Second):
			f.t.Error("the supervisor did not stop")
		}
	})
}

// sync returns once the engine has handled everything posted so far and no probe or pin is still running, so a
// test that asserts "nothing more happens" is not racing the engine.
func (f *superviseFixture) sync() {
	f.t.Helper()
	done := make(chan struct{})
	f.engine.post(barrierEvent{done})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		f.t.Fatal("the supervisor did not settle")
	}
}

func (f *superviseFixture) count(name helperName) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.children[name])
}

func (f *superviseFixture) child(name helperName, index int) *superviseFakeChild {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.children[name][index]
}

// superviseLines is the status channel as a test sees it: every line, in order.
type superviseLines struct {
	t       *testing.T
	mu      sync.Mutex
	changed *sync.Cond
	history []superviseLine
	from    int
}

func newSuperviseLines(t *testing.T) *superviseLines {
	l := &superviseLines{t: t}
	l.changed = sync.NewCond(&l.mu)
	return l
}

func (l *superviseLines) add(line superviseLine) {
	l.mu.Lock()
	l.history = append(l.history, line)
	l.mu.Unlock()
	l.changed.Broadcast()
}

// fresh forgets the lines so far, so the next until waits for what an action causes.
func (l *superviseLines) fresh() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.from = len(l.history)
}

// until waits for a status line, among those since the last fresh. The lines are the supervisor's own
// synchronisation, so no test sleeps.
func (l *superviseLines) until(match func(superviseLine) bool, what string) superviseLine {
	l.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	timer := time.AfterFunc(20*time.Second, l.changed.Broadcast)
	defer timer.Stop()
	l.mu.Lock()
	defer l.mu.Unlock()
	for {
		for _, line := range l.history[l.from:] {
			if match(line) {
				return line
			}
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("timed out waiting for %s; lines: %+v", what, l.history[l.from:])
		}
		l.changed.Wait()
	}
}

func helperPhase(name helperName, phase string) func(superviseLine) bool {
	return func(line superviseLine) bool {
		return line.Type == "helper" && line.Helper == name && line.Phase == phase
	}
}

func TestSuperviseStartsTheDaemonAndSchedulerAndReportsStartup(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	first := f.until(func(l superviseLine) bool { return l.Type == "startup" }, "the startup state")
	if first.State != "starting" {
		t.Fatalf("first startup state %+v", first)
	}
	running := f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	if running.PID != f.child(helperQueue, 0).PID() {
		t.Fatalf("the status line names pid %d, want %d", running.PID, f.child(helperQueue, 0).PID())
	}
	f.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	if f.count(helperRemote) != 0 {
		t.Fatal("phone access is off, so the service must not start")
	}
	f.reachable.Store(true)
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the ready state")
}

func TestSuperviseRestartThrottleIsMeasuredFromTheStart(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	f.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	// A scheduler that fails at once restarts only when ten seconds have passed since it started.
	f.fresh()
	f.child(helperResources, 0).exit(superviseExit{code: 1})
	failed := f.until(helperPhase(helperResources, phaseFailed), "the failure")
	if failed.Reason != "exited with code 1" {
		t.Fatalf("reason %q", failed.Reason)
	}
	f.until(helperPhase(helperResources, phaseWaiting), "the throttle wait")
	f.clock.Advance(9 * time.Second)
	f.sync()
	if f.count(helperResources) != 1 {
		t.Fatal("a helper restarted before its throttle boundary")
	}
	f.fresh()
	f.clock.Advance(time.Second)
	f.until(helperPhase(helperResources, phaseRunning), "the restart")
	if f.count(helperResources) != 2 {
		t.Fatalf("restarts: %d", f.count(helperResources))
	}
	// A helper that outlived the throttle restarts at once, without a timer.
	f.clock.Advance(11 * time.Second)
	f.fresh()
	f.child(helperResources, 1).exit(superviseExit{signal: "segmentation fault"})
	f.until(helperPhase(helperResources, phaseFailed), "the signal death")
	f.until(helperPhase(helperResources, phaseRunning), "the immediate restart")
	if f.count(helperResources) != 3 {
		t.Fatalf("restarts: %d", f.count(helperResources))
	}
}

func TestSuperviseRestartsTheDaemonAfterACleanExit(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	f.fresh()
	f.child(helperQueue, 0).exit(superviseExit{})
	f.until(helperPhase(helperQueue, phaseFailed), "the exit")
	f.until(helperPhase(helperQueue, phaseWaiting), "the throttle wait")
	f.fresh()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperQueue, phaseRunning), "the restart")
}

func TestSuperviseRetriesASpawnFailureAfterTheThrottle(t *testing.T) {
	f := newSuperviseFixture(t)
	f.spawnErr[helperResources] = errors.New("no such file")
	f.start()
	failed := f.until(helperPhase(helperResources, phaseFailed), "the failure")
	if !strings.Contains(failed.Reason, "no such file") {
		t.Fatalf("reason %q", failed.Reason)
	}
	f.until(helperPhase(helperResources, phaseWaiting), "the wait")
	f.mu.Lock()
	delete(f.spawnErr, helperResources)
	f.mu.Unlock()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperResources, phaseRunning), "the retry")
}

func TestSuperviseAdoptsADaemonThatIsAlreadyServing(t *testing.T) {
	f := newSuperviseFixture(t)
	f.reachable.Store(true)
	f.start()
	f.until(helperPhase(helperQueue, phaseAdopted), "adoption")
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the ready state")
	if f.count(helperQueue) != 0 {
		t.Fatal("a serving daemon was duplicated")
	}
	f.until(helperPhase(helperResources, phaseRunning), "the scheduler, which needs no probe")
	// Adoption is looked at again every throttle interval, and the daemon is started once nobody serves.
	f.clock.Advance(10 * time.Second)
	f.sync()
	if f.count(helperQueue) != 0 {
		t.Fatal("a serving daemon was duplicated after a re-probe")
	}
	f.reachable.Store(false)
	f.fresh()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon once none serves")
	if f.count(helperQueue) != 1 {
		t.Fatalf("daemons started: %d", f.count(helperQueue))
	}
}

func TestSupervisePhoneAccessFollowsCommandsAndSettings(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	f.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	if f.count(helperRemote) != 0 {
		t.Fatal("the phone service started while it is off")
	}
	// The app turns it on at run time.
	f.fresh()
	f.engine.post(commandEvent{superviseCommand{Command: "phone-access", Enabled: boolPointer(true)}})
	f.until(helperPhase(helperRemote, phaseRunning), "the phone service")
	// A death while phone access is on is a failure, restarted after the throttle.
	f.fresh()
	f.child(helperRemote, 0).exit(superviseExit{signal: "killed"})
	f.until(helperPhase(helperRemote, phaseFailed), "the failure")
	f.until(helperPhase(helperRemote, phaseWaiting), "the wait")
	f.fresh()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperRemote, phaseRunning), "the restart")
	// Turning it off stops the service with SIGTERM and never restarts it.
	f.fresh()
	f.engine.post(commandEvent{superviseCommand{Command: "phone-access", Enabled: boolPointer(false)}})
	f.until(helperPhase(helperRemote, phaseStopped), "the stop")
	if f.child(helperRemote, 1).terminated.Load() != 1 {
		t.Fatal("the phone service was not asked to stop")
	}
	f.clock.Advance(time.Minute)
	f.sync()
	if f.count(helperRemote) != 2 {
		t.Fatal("a stopped phone service was restarted")
	}
	// The settings file turns it on again, as `agent-remote enable` in a terminal does.
	f.phone.Store(true)
	f.fresh()
	f.engine.post(settingsEvent{})
	f.until(helperPhase(helperRemote, phaseRunning), "the service started by its settings")
	// It exits 0 when the settings say off: that is a stop, not a failure.
	f.phone.Store(false)
	f.fresh()
	f.child(helperRemote, 2).exit(superviseExit{})
	f.until(helperPhase(helperRemote, phaseStopped), "the clean exit")
	f.clock.Advance(time.Minute)
	f.sync()
	if f.count(helperRemote) != 3 {
		t.Fatal("a service that exited 0 with phone access off was restarted")
	}
}

func (f *superviseFixture) setPin(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pinErr = err
}

func boolPointer(value bool) *bool { return &value }

func TestSuperviseRefusesAChangedBuildAtEveryLaunch(t *testing.T) {
	f := newSuperviseFixture(t)
	f.phone.Store(true)
	f.setPin(errors.New("agent-remote on disk is build 9; run the update gate"))
	f.start()
	failed := f.until(helperPhase(helperRemote, phaseFailed), "the refusal")
	if !strings.Contains(failed.Reason, "update gate") {
		t.Fatalf("reason %q", failed.Reason)
	}
	f.until(helperPhase(helperRemote, phaseWaiting), "the wait")
	f.fresh()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperRemote, phaseFailed), "the refusal at the retry")
	if f.count(helperRemote) != 0 {
		t.Fatal("a changed build was launched")
	}
	// Once the build matches again it launches, and a change while it runs stops the next restart.
	f.setPin(nil)
	f.until(helperPhase(helperRemote, phaseWaiting), "the next wait")
	f.fresh()
	f.clock.Advance(10 * time.Second)
	f.until(helperPhase(helperRemote, phaseRunning), "the launch")
	f.setPin(errors.New("agent-remote on disk is build 10; run the update gate"))
	f.fresh()
	f.child(helperRemote, 0).exit(superviseExit{code: 1})
	f.until(helperPhase(helperRemote, phaseWaiting), "the wait")
	f.clock.Advance(10 * time.Second)
	f.until(func(l superviseLine) bool {
		return l.Helper == helperRemote && l.Phase == phaseFailed && strings.Contains(l.Reason, "build 10")
	}, "the refused relaunch")
	f.clock.Advance(time.Minute)
	f.sync()
	if f.count(helperRemote) != 1 {
		t.Fatalf("a changed build was relaunched: %d launches", f.count(helperRemote))
	}
}

func TestSuperviseRetryEndsAThrottleWaitAndRestartsStartup(t *testing.T) {
	f := newSuperviseFixture(t)
	f.spawnErr[helperQueue] = errors.New("no such file")
	f.start()
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "failed" }, "the startup failure")
	f.until(helperPhase(helperQueue, phaseWaiting), "the wait")
	f.mu.Lock()
	delete(f.spawnErr, helperQueue)
	f.mu.Unlock()
	f.fresh()
	f.engine.post(commandEvent{superviseCommand{Command: "retry"}})
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "starting" }, "the new attempt")
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon, without the clock moving")
	f.reachable.Store(true)
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "ready")
}

func TestSuperviseStopsGracefullyThenForcibly(t *testing.T) {
	f := newSuperviseFixture(t)
	f.stubborn = true
	f.phone.Store(true)
	f.start()
	f.until(helperPhase(helperRemote, phaseRunning), "the phone service")
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	f.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	f.engine.post(commandEvent{superviseCommand{Command: "stop"}})
	for _, name := range helperNames {
		f.until(helperPhase(name, phaseStopping), "the stop of "+string(name))
	}
	// The stopping line is emitted before the engine signals the child, so wait for the engine to finish the stop.
	f.sync()
	for _, name := range helperNames {
		if f.child(name, 0).terminated.Load() != 1 || f.child(name, 0).killed.Load() != 0 {
			t.Fatalf("%s: terminated %d killed %d", name, f.child(name, 0).terminated.Load(), f.child(name, 0).killed.Load())
		}
	}
	// A helper that ignores the request is killed when the grace period ends, and nothing restarts.
	f.clock.Advance(8 * time.Second)
	f.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the end of the stop")
	for _, name := range helperNames {
		if f.child(name, 0).killed.Load() != 1 {
			t.Fatalf("%s was not killed after the grace period", name)
		}
		if f.count(name) != 1 {
			t.Fatalf("%s restarted during the stop", name)
		}
	}
}

func TestSuperviseStopWaitingKillsAtOnce(t *testing.T) {
	f := newSuperviseFixture(t)
	f.stubborn = true
	f.start()
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	f.engine.post(commandEvent{superviseCommand{Command: "stop-waiting"}})
	f.until(func(l superviseLine) bool {
		return l.Type == "error" && strings.Contains(l.Message, "only applies while")
	}, "the refusal outside a stop")
	f.engine.post(commandEvent{superviseCommand{Command: "stop"}})
	f.until(helperPhase(helperQueue, phaseStopping), "the stop")
	f.engine.post(commandEvent{superviseCommand{Command: "stop-waiting"}})
	f.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the end of the stop")
	if f.child(helperQueue, 0).killed.Load() != 1 {
		t.Fatal("stop-waiting did not kill the daemon")
	}
}

func TestSuperviseStopLeavesAnAdoptedDaemonAlone(t *testing.T) {
	f := newSuperviseFixture(t)
	f.reachable.Store(true)
	f.start()
	f.until(helperPhase(helperQueue, phaseAdopted), "adoption")
	f.engine.post(commandEvent{superviseCommand{Command: "stop"}})
	f.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the end of the stop")
	if f.count(helperQueue) != 0 {
		t.Fatal("an adopted daemon was started or stopped by this supervisor")
	}
}

func TestParseSuperviseCommand(t *testing.T) {
	yes := true
	for line, want := range map[string]*superviseCommand{
		`{"command":"retry"}`:                        {Command: "retry"},
		`{"command":"stop"}`:                         {Command: "stop"},
		`{"command":"stop-waiting"}`:                 {Command: "stop-waiting"},
		`{"command":"phone-access","enabled":true}`:  {Command: "phone-access", Enabled: &yes},
		`{"command":"phone-access"}`:                 nil,
		`{"command":"retry","enabled":true}`:         nil,
		`{"command":"launch"}`:                       nil,
		`{"command":"retry","extra":1}`:              nil,
		`{"command":"retry"} {"command":"stop"}`:     nil,
		`not json`:                                   nil,
		`{"command":"phone-access","enabled":"yes"}`: nil,
	} {
		command, err := parseSuperviseCommand([]byte(line))
		if want == nil {
			if err == nil {
				t.Errorf("%s was accepted as %+v", line, command)
			}
			continue
		}
		if err != nil || command.Command != want.Command || (want.Enabled == nil) != (command.Enabled == nil) || (want.Enabled != nil && *want.Enabled != *command.Enabled) {
			t.Errorf("%s: %+v, %v", line, command, err)
		}
	}
}

func TestSuperviseRetryWithNothingToRetryLeavesStartupAlone(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	f.reachable.Store(true)
	f.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "ready")
	f.fresh()
	f.engine.post(commandEvent{superviseCommand{Command: "retry"}})
	f.sync()
	f.superviseLines.mu.Lock()
	defer f.superviseLines.mu.Unlock()
	for _, line := range f.history[f.from:] {
		if line.Type == "startup" {
			t.Fatalf("a retry with every helper running moved startup to %+v", line)
		}
	}
}

// Reading a build runs a program, so a stop is never queued behind it.
func TestSuperviseStopIsNotQueuedBehindASlowBuildCheck(t *testing.T) {
	f := newSuperviseFixture(t)
	release := make(chan struct{})
	f.phone.Store(true)
	f.pinFunc = func(helperName) error { <-release; return nil }
	f.start()
	f.engine.post(commandEvent{superviseCommand{Command: "stop"}})
	f.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the stop while the pin check runs")
	close(release)
}

func TestSuperviseCommandLineTooLongIsRefusedNotTakenForEndOfInput(t *testing.T) {
	f := newSuperviseFixture(t)
	f.start()
	f.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	reader, writer := io.Pipe()
	defer writer.Close()
	go f.engine.readCommands(reader)
	if _, err := io.WriteString(writer, strings.Repeat("x", 10000)+"\n"+`{"command":"retry"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	f.until(func(l superviseLine) bool { return l.Type == "error" && strings.Contains(l.Message, "too long") }, "the refusal")
	f.sync()
	f.superviseLines.mu.Lock()
	defer f.superviseLines.mu.Unlock()
	for _, line := range f.history {
		if line.Type == "stopped" {
			t.Fatal("a long line ended the command channel and stopped everything")
		}
	}
}

func TestSuperviseHostPinRefusesChangedBuildsByPlatform(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its stand-in programs are POSIX shell scripts")
	}
	dir := t.TempDir()
	script := func(name string, build int) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+strconv.Itoa(build)+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	self, remote := script("agent-heavy", 7), script("agent-remote", 7)
	if err := superviseHostPin("darwin", self, remote, 8)(helperQueue); err == nil || !strings.Contains(err.Error(), "build 7") {
		t.Fatalf("a replaced agent-heavy was launched on macOS: %v", err)
	}
	if err := superviseHostPin("linux", self, remote, 8)(helperQueue); err != nil {
		t.Fatalf("Linux helpers run the running image and need no pin: %v", err)
	}
	if err := superviseHostPin("linux", self, remote, 8)(helperRemote); err == nil {
		t.Fatal("a replaced agent-remote was launched")
	}
	if err := superviseHostPin("darwin", self, remote, 7)(helperQueue); err != nil {
		t.Fatal(err)
	}
}
