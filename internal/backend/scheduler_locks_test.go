package backend

import (
	"strings"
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
	queueLockWait, controllerLockWait = 2*time.Second, 10*time.Millisecond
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
		// The lock's own timeout is 2 s here; the controller's bound is 10 ms.
		if waited > time.Second {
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
