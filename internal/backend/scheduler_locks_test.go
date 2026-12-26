package backend

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A tick's wait for a coordination lock another process keeps is bounded: the
// brake took its host sample at the start of the tick, so a tick that waited
// for the 10 s lock timeout was a 10 s gap between samples and restarted the
// brake for a minute. The tick ends without admitting anything, the host sample
// is on record, and the next tick works as soon as the lock is free.
func TestControllerSkipsAdmissionWhenALockStaysBusyAndStillSamplesTheHost(t *testing.T) {
	shortened, shortWait := queueLockWait, controllerLockWait
	queueLockWait, controllerLockWait = 30*time.Second, 10*time.Millisecond
	t.Cleanup(func() { queueLockWait, controllerLockWait = shortened, shortWait })
	for _, lock := range []string{"scheduling.lock", "lease.lock"} {
		f := newHeadroomFixture(t)
		f.job(t, true)
		releaseBrake(t, f.controller)
		unlock, e := LockPrivate(f.g, lock)
		if e != nil {
			t.Fatal(e)
		}
		sampledBefore := f.controller.brakeClock
		began := time.Now()
		state := f.tick(t)
		waited := time.Since(began)
		unlock()
		// The lock's own timeout is 30 s here; the controller's bound is 10 ms.
		if waited > queueLockWait/2 {
			t.Fatalf("%s: a tick waited %s for a busy lock", lock, waited)
		}
		if state["skipped"] != lock {
			t.Fatalf("%s: a tick that could not take the lock reported %v", lock, state)
		}
		if f.controller.brakeClock == nil || f.controller.brakeClock == sampledBefore || f.controller.brakeClock[0] != f.controller.sampler.HostClock()[0] {
			t.Fatalf("%s: the host sample of the skipped tick did not reach the brake", lock)
		}
		if got := f.starts(t); len(got) != 0 {
			t.Fatalf("%s: a skipped tick admitted %v", lock, got)
		}
		// The other lock was let go on the way out.
		for _, other := range []string{"scheduling.lock", "lease.lock"} {
			again, e := lockPrivateWithin(f.g, strings.TrimSuffix(other, "lease.lock"), 50*time.Millisecond)
			if e != nil {
				t.Fatalf("%s: a skipped tick kept %s: %v", lock, other, e)
			}
			again()
		}
		f.tick(t)
		if got := f.starts(t); len(got) != 1 {
			t.Fatalf("%s: the next tick did not admit the waiting job: %v", lock, got)
		}
	}
}

// A worker waiting for a slot must not hold the lease lock while it asks the
// daemon for the queue: the controller needs that lock every tick.
func TestAcquireLeaseDoesNotHoldTheLeaseLockAcrossTheDaemonRequest(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	inner := g.queueControl
	asked, free := 0, false
	g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "snapshot" {
			asked++
			if unlock, e := lockPrivateWithin(g, "", 50*time.Millisecond); e == nil {
				free = true
				unlock()
			}
		}
		return inner(operation, payload)
	}
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1, "boot_uuid": "fixture-boot"}
	if _, e := AcquireLease(g, marker, 4); e != nil {
		t.Fatal(e)
	}
	if asked != 1 || !free {
		t.Fatalf("the queue was requested %d times, and the lease lock was free for it: %v", asked, free)
	}
}

// Waiting for a held lock starts with attempts a millisecond apart, so a lock
// held for moments costs moments, and never steps beyond lockPollMax.
func TestLockPollStepBacksOffFromAMillisecond(t *testing.T) {
	if lockPollStep(0) != time.Millisecond {
		t.Fatalf("first step %v", lockPollStep(0))
	}
	for attempt := 1; attempt < 100; attempt++ {
		if lockPollStep(attempt) < lockPollStep(attempt-1) || lockPollStep(attempt) > lockPollMax {
			t.Fatalf("step %d is %v", attempt, lockPollStep(attempt))
		}
	}
	if lockPollStep(99) != lockPollMax || lockPollMax >= 50*time.Millisecond {
		t.Fatalf("the polling cap is %v", lockPollMax)
	}
}

// The controller's own clocks decide whether the brake lost history: a machine
// that slept (the wall clock ran ahead of the steady one) restarts a released
// brake, a wall clock stepped backwards does not.
func TestControllerRestartsTheBrakeOnASleepButNotOnAWallClockStepBack(t *testing.T) {
	f := newHeadroomFixture(t)
	steady, wall := 1000.0, 1.7e9
	sampler := f.controller.sampler
	sampler.clock = func() float64 { return steady }
	sampler.wallClock = func() float64 { return wall }
	releaseBrake(t, f.controller)
	tick := func(dSteady, dWall float64) {
		steady += dSteady
		wall += dWall
		f.tick(t)
	}
	tick(2, 2)
	tick(2, 2)
	tick(2, -3600)
	if f.controller.brake.engaged {
		t.Fatal("a wall clock step backwards restarted the brake")
	}
	tick(2, 2)
	tick(2, 600)
	if !f.controller.brake.engaged || f.controller.brake.reason != brakeReasonObserving {
		t.Fatalf("a sleep did not restart the brake: %v %q", f.controller.brake.engaged, f.controller.brake.reason)
	}
}

// The marker validation at the start of a tick is the first wait of a tick for
// the lease lock at fan-out: a running job's receipt names its group, and a
// busy lock there skips the tick before any group is sampled.
func TestControllerSkipsTheTickWhenMarkerValidationCannotTakeTheLeaseLock(t *testing.T) {
	shortened, shortWait := queueLockWait, controllerLockWait
	queueLockWait, controllerLockWait = 30*time.Second, 10*time.Millisecond
	t.Cleanup(func() { queueLockWait, controllerLockWait = shortened, shortWait })
	f := newHeadroomFixture(t)
	value := strings.Repeat("7", 32)
	if e := WritePrivate(filepath.Join(f.g.State, "workloads", value+".json"), fixtureIdentity()); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	obj(f.snapshot["tasks"])["7"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Running": Object{"start": now}}, "created_at": now, "priority": 0}
	writeSchedulerSnapshot(t, f.g, f.snapshot)
	if e := WritePrivate(f.g.ReceiptPath(7), Object{"pgid": 4242}); e != nil {
		t.Fatal(e)
	}
	unlock, e := LockPrivate(f.g, "")
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if state["skipped"] != "lease.lock" {
		t.Fatalf("a tick whose marker validation could not take the lease lock reported %v", state)
	}
	if len(f.controller.groupSamples) != 0 {
		t.Fatal("a group was sampled before the markers were validated")
	}
}

// The brake's samples follow the host, not the tick: a tick stalled on a daemon
// request (or the history database) leaves them coming, so the brake stays
// released. The clocks are the test's own: every reading is a second later.
func TestHostSamplesKeepFeedingTheBrakeWhileATickIsStalledOnTheDaemon(t *testing.T) {
	f := newHeadroomFixture(t)
	var mu sync.Mutex
	steady := 1000.0
	sampler := f.controller.sampler
	sampler.clock = func() float64 { mu.Lock(); defer mu.Unlock(); steady++; return steady }
	sampler.wallClock = func() float64 { mu.Lock(); defer mu.Unlock(); return 1.7e9 + steady }
	releaseBrake(t, f.controller)
	// Every sample finds the host's CPU counters moved on, so each interval is complete.
	backend := sampler.backend.(*fakeResourceBackend)
	n := 0
	backend.onHost = func() { n++; backend.raw["cpuTicks"] = []any{110 + 10*n, 100, 290 + 90*n, 100} }
	inner := f.g.queueControl
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "snapshot" {
			once.Do(func() { close(entered); <-release })
		}
		return inner(operation, payload)
	}
	samples := make(chan struct{}, 1000)
	f.controller.onHostSample = func() {
		select {
		case samples <- struct{}{}:
		default:
		}
	}
	defer f.controller.StartHostSampler(context.Background(), time.Millisecond)()
	select {
	case <-samples:
	case <-time.After(30 * time.Second):
		t.Fatal("the host sampler never took a sample")
	}
	ticked := make(chan error, 1)
	go func() { _, e := f.controller.Tick(); ticked <- e }()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the tick never asked the daemon for the queue")
	}
	// The tick is inside the daemon request. The brake's last sample moves on by
	// more than the gap that restarts it, one sample at a time.
	last := func() float64 {
		f.controller.hostMu.Lock()
		defer f.controller.hostMu.Unlock()
		return f.controller.brake.last
	}
	before := last()
	for last() < before+3*brakeMaxSampleGap {
		select {
		case <-samples:
		case <-time.After(30 * time.Second):
			t.Fatal("no host sample while a tick waited for the daemon")
		}
	}
	close(release)
	if e := <-ticked; e != nil {
		t.Fatal(e)
	}
	if state := f.controller.brakeSnapshot(); state.engaged || f.controller.tickBrake.engaged {
		t.Fatalf("the brake restarted while a tick waited: %v, the tick saw %v", state, f.controller.tickBrake)
	}
}

// A brake nobody has fed for longer than a sample may be old holds extras back.
func TestBrakeSnapshotFailsClosedWhenTheSamplerStopped(t *testing.T) {
	f := newHeadroomFixture(t)
	steady := 1000.0
	f.controller.sampler.clock = func() float64 { return steady }
	releaseBrake(t, f.controller)
	if state := f.controller.brakeSnapshot(); state.engaged {
		t.Fatalf("a freshly fed brake reads engaged: %v", state)
	}
	steady += brakeMaxSampleGap + 1
	if state := f.controller.brakeSnapshot(); !state.engaged || state.reason != brakeReasonObserving {
		t.Fatalf("a brake nobody fed for %.0f s reads %v", brakeMaxSampleGap+1, state)
	}
}

// A worker that read the queue outside the lock must not use that read when the
// controller started work in between: a lease it started counts against the limit.
func TestAcquireLeaseReadsTheQueueAgainWhenTheControllerStartedWorkInBetween(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	snapshot["groups"] = Object{"default": Object{"parallel_tasks": 1, "status": "Running"}}
	snapshot["lanes"] = Object{"qa": fixtureLane("qa", 2, 1, 0, true, 0)}
	writeSchedulerSnapshot(t, g, snapshot)
	inner := g.queueControl
	reads := 0
	g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "snapshot" {
			reads++
			if reads == 1 {
				// The controller starts a held lease now, as it does under the lease lock,
				// after this read was answered from the older queue.
				answer, e := inner(operation, payload)
				unlock, lockError := LockPrivate(g, "")
				if lockError != nil {
					t.Error(lockError)
					return answer, e
				}
				defer unlock()
				now := time.Now().UTC().Format(time.RFC3339Nano)
				started := Object{"tasks": Object{"100": Object{"kind": "lease", "lane": "qa", "label": "session", "priority": 0, "created_at": now, "status": Object{"Running": Object{"start": now}}, "lease": Object{"state": "held", "ttlSeconds": 0, "meta": Object{}}}}, "groups": snapshot["groups"], "lanes": snapshot["lanes"]}
				writeSchedulerSnapshot(t, g, started)
				if e := bumpLeaseGeneration(g); e != nil {
					t.Error(e)
				}
				return answer, e
			}
		}
		return inner(operation, payload)
	}
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1, "boot_uuid": "fixture-boot"}
	acquired, e := AcquireLease(g, marker, 4)
	if e != nil {
		t.Fatal(e)
	}
	if acquired {
		t.Fatal("a worker joined on a queue that predates a held lease")
	}
	if reads != 2 {
		t.Fatalf("the queue was read %d times, want 2", reads)
	}
	if _, e := os.Stat(g.Slot); e == nil {
		t.Fatal("a refused worker left a slot behind")
	}
}

// A queue that keeps changing under a worker does not keep it in the loop.
func TestAcquireLeaseGivesUpAfterABoundedNumberOfReads(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	inner := g.queueControl
	reads := 0
	g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "snapshot" {
			reads++
			unlock, e := LockPrivate(g, "")
			if e != nil {
				return nil, e
			}
			defer unlock()
			if e := bumpLeaseGeneration(g); e != nil {
				return nil, e
			}
		}
		return inner(operation, payload)
	}
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1, "boot_uuid": "fixture-boot"}
	if acquired, e := AcquireLease(g, marker, 4); e != nil || acquired || reads != acquireLeaseAttempts-1 {
		t.Fatalf("acquired=%v err=%v after %d reads", acquired, e, reads)
	}
}

// --once reports a tick that could not run, instead of exiting as if it had.
func TestSchedulerOnceFailsWhenTheTickIsSkipped(t *testing.T) {
	shortened, shortWait := queueLockWait, controllerLockWait
	queueLockWait, controllerLockWait = 30*time.Second, 10*time.Millisecond
	t.Cleanup(func() { queueLockWait, controllerLockWait = shortened, shortWait })
	g, _ := schedulerFixtureGate(t)
	unlock, e := LockPrivate(g, "scheduling.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	s, _, _, _ := resourceFixture()
	if e := serveScheduler(g, s, true); e == nil || !strings.Contains(e.Error(), "skipped") {
		t.Fatalf("a skipped --once tick ended with %v", e)
	}
}

// fakeClock is a monotone clock the test advances. It is atomic: the host sampler
// goroutine reads it too.
type fakeClock struct{ bits atomic.Uint64 }

func newFakeClock(start float64) *fakeClock {
	c := &fakeClock{}
	c.bits.Store(math.Float64bits(start))
	return c
}
func (c *fakeClock) now() float64 { return math.Float64frombits(c.bits.Load()) }
func (c *fakeClock) advance(seconds float64) {
	for {
		old := c.bits.Load()
		if c.bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+seconds)) {
			return
		}
	}
}

// drivenSampler runs the controller's host sampler on beats the test sends, one
// sample for each, with a clock the test advances; the wall clock follows the
// steady one from five seconds ago, so a sample is fresh whatever the platform's
// clock resolution. beat advances the clock, sends the beat and waits for the sample.
type drivenSampler struct {
	clock    *fakeClock
	beats    chan time.Time
	samples  chan struct{}
	finished chan struct{}
	stop     context.CancelFunc
}

func startDrivenSampler(t *testing.T, c *Controller, released bool) *drivenSampler {
	t.Helper()
	d := &drivenSampler{clock: newFakeClock(1000), beats: make(chan time.Time), samples: make(chan struct{}, 64), finished: make(chan struct{})}
	wall := resourceNow() - 5
	c.sampler.clock = d.clock.now
	c.sampler.wallClock = func() float64 { return wall + d.clock.now() - 1000 }
	if released {
		releaseBrake(t, c)
	}
	c.onHostSample = func() { d.samples <- struct{}{} }
	ctx, stop := context.WithCancel(context.Background())
	d.stop = stop
	go func() { defer close(d.finished); c.runHostSampler(ctx, d.beats) }()
	t.Cleanup(func() { stop(); <-d.finished })
	d.wait(t)
	return d
}

func (d *drivenSampler) wait(t *testing.T) {
	t.Helper()
	select {
	case <-d.samples:
	case <-time.After(30 * time.Second):
		t.Fatal("the host sampler did not take the sample it was beaten for")
	}
}

func (d *drivenSampler) beat(t *testing.T, seconds float64) {
	t.Helper()
	d.clock.advance(seconds)
	d.beats <- time.Time{}
	d.wait(t)
}

// afterTwoSamples is a controller whose sampler has taken the two samples that
// make an interval complete, and is quiet from here on, with a known job waiting.
func afterTwoSamples(t *testing.T) (*headroomFixture, *fakeResourceBackend) {
	t.Helper()
	f := newHeadroomFixture(t)
	f.job(t, true)
	backend := f.controller.sampler.backend.(*fakeResourceBackend)
	n := 0
	backend.onHost = func() { n++; backend.raw["cpuTicks"] = []any{110 + 10*n, 100, 290 + 90*n, 100} }
	d := startDrivenSampler(t, f.controller, true)
	d.beat(t, 0.01)
	backend.onHost = nil
	return f, backend
}

// Admission sees what the host lost after the sampler's last sample, without
// waiting for another: the tick reads the memory and the pressure itself. The
// control case, with nothing changed, admits the job, so the refusals are for
// what changed and not for an incomplete interval.
func TestAdmissionSeesMemoryAndPressureChangedAfterTheLastHostSample(t *testing.T) {
	var reason string
	started := func(f *headroomFixture) int {
		t.Helper()
		state, e := f.controller.Tick()
		if e != nil {
			t.Fatal(e)
		}
		reason = text(decisionOf(state, f.tokens[0])["reason"])
		return len(f.starts(t))
	}
	t.Run("nothing changed", func(t *testing.T) {
		f, _ := afterTwoSamples(t)
		if got := started(f); got != 1 {
			t.Fatalf("the job was not admitted on a calm host: %d", got)
		}
	})
	t.Run("memory lost", func(t *testing.T) {
		f, backend := afterTwoSamples(t)
		backend.raw["availableMemoryBytes"] = int64(GiB)
		if got := started(f); got != 0 {
			t.Fatalf("a job was admitted on the memory the host had before the last sample: %d", got)
		}
	})
	t.Run("pressure rose", func(t *testing.T) {
		f, backend := afterTwoSamples(t)
		backend.raw["memoryPressure"] = "warning"
		if got := started(f); got != 0 || reason != "Waiting for memory pressure to recover" {
			t.Fatalf("a job was admitted under a pressure that rose after the last sample (%d), or refused for %q", got, reason)
		}
	})
	t.Run("pressure rose and fell", func(t *testing.T) {
		f, backend := afterTwoSamples(t)
		backend.raw["memoryPressure"] = "warning"
		if got := started(f); got != 0 {
			t.Fatalf("a job was admitted under warning pressure: %d", got)
		}
		backend.raw["memoryPressure"] = "normal"
		expireGrants(t, f.g)
		if got := started(f); got != 0 || !strings.Contains(reason, "recovery") {
			t.Fatalf("a job was admitted inside the recovery interval after a pressure the sampler never saw (%d), or refused for %q", got, reason)
		}
	})
}

// A running controller takes its first sample before its first tick, so the
// tick takes none and the brake sees the sampler's samples only.
func TestFirstTickAfterTheSamplerStartsFeedsNoBrakeSample(t *testing.T) {
	f := newHeadroomFixture(t)
	defer f.controller.StartHostSampler(context.Background(), time.Hour)()
	if _, e := f.controller.Tick(); e != nil {
		t.Fatal(e)
	}
	f.controller.hostMu.Lock()
	n := len(f.controller.brake.history)
	f.controller.hostMu.Unlock()
	if n != 1 {
		t.Fatalf("the brake saw %d samples at startup, want the sampler's one", n)
	}
}

// The brake is fed by the sampler alone, on the sampler's cadence: ticks, however
// many and whenever they run, add no sample and move no interval.
func TestBrakeSamplesAreExactlyTheSamplersAndSpacedAsItsBeats(t *testing.T) {
	f := newHeadroomFixture(t)
	f.job(t, true)
	d := startDrivenSampler(t, f.controller, false)
	const beats, ticksBetween = 5, 3
	for i := 0; i < beats; i++ {
		d.beat(t, 2)
		for j := 0; j < ticksBetween; j++ {
			if _, e := f.controller.Tick(); e != nil {
				t.Fatal(e)
			}
		}
	}
	f.controller.hostMu.Lock()
	samples := append([]swapSample(nil), f.controller.brake.history...)
	f.controller.hostMu.Unlock()
	if len(samples) != beats+1 {
		t.Fatalf("the brake saw %d samples after %d beats and %d ticks, want %d", len(samples), beats, beats*ticksBetween, beats+1)
	}
	for i := 1; i < len(samples); i++ {
		if gap := samples[i].at - samples[i-1].at; gap != 2 {
			t.Fatalf("brake samples %d and %d are %v s apart, the sampler's beats are 2 s", i-1, i, gap)
		}
	}
}

// A tick that has run past its budget starts nothing more; the next one within
// its budget does.
func TestTickStartsNothingPastItsBudget(t *testing.T) {
	shortened := controllerTickBudget
	t.Cleanup(func() { controllerTickBudget = shortened })
	f := newHeadroomFixture(t)
	f.job(t, true)
	releaseBrake(t, f.controller)
	controllerTickBudget = -time.Second
	f.tick(t)
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("a tick past its budget started %v", got)
	}
	controllerTickBudget = shortened
	expireGrants(t, f.g)
	f.tick(t)
	if got := f.starts(t); len(got) != 1 {
		t.Fatalf("the next tick did not start the job: %v", got)
	}
}

// One bump of the lease generation covers every start of a tick, and a tick
// that cannot make it starts nothing.
func TestTickBumpsTheLeaseGenerationOnceBeforeItsFirstStart(t *testing.T) {
	f := newHeadroomFixture(t)
	for i := 0; i < 3; i++ {
		f.job(t, true)
	}
	releaseBrake(t, f.controller)
	if e := os.WriteFile(leaseGenerationPath(f.g), []byte("{"), 0o600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.controller.Tick(); e == nil {
		t.Fatal("a tick that could not read the lease generation went on")
	}
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("a job started without the lease generation bumped: %v", got)
	}
	if e := os.Remove(leaseGenerationPath(f.g)); e != nil {
		t.Fatal(e)
	}
	expireGrants(t, f.g)
	f.tick(t)
	if got := f.starts(t); len(got) != 3 {
		t.Fatalf("started %v", got)
	}
	if n, e := leaseGeneration(f.g); e != nil || n != 1 {
		t.Fatalf("three starts bumped the generation to %d (%v)", n, e)
	}
}

// expireGrants is what ten seconds do to the grants of jobs that were never started.
func expireGrants(t *testing.T, g *Gate) {
	t.Helper()
	if e := os.Remove(filepath.Join(g.State, "resource-admissions.json")); e != nil && !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
