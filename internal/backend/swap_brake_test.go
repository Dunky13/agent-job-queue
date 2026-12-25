package backend

import "testing"

const miB = 1024 * 1024

// brakeRun feeds a brake one sample every two seconds, as the controller does,
// and reports the brake's state after each. Time is the samples' own.
type brakeRun struct {
	t     *testing.T
	brake *swapBrake
	at    float64
}

func newBrakeRun(t *testing.T) *brakeRun { return &brakeRun{t: t, brake: newSwapBrake(), at: 1000} }

// sample sends one sample two seconds after the last (the first is the baseline).
func (r *brakeRun) sample(in, out, used float64) bool {
	r.at += 2
	r.brake.observe(swapSample{at: r.at, swapIn: in, swapOut: out, used: used, complete: true})
	return r.brake.engaged
}

// calm sends samples for the given number of seconds.
func (r *brakeRun) calm(seconds float64, used float64) {
	for end := r.at + seconds; r.at < end; {
		r.sample(0, 0, used)
	}
}

func TestSwapBrakeStartsEngagedAfterARestartUntilAFullWindowIsObserved(t *testing.T) {
	r := newBrakeRun(t)
	if !r.brake.engaged || r.brake.reason != brakeReasonObserving {
		t.Fatal("a new controller's brake must start engaged")
	}
	// The first sample has no rates: missing history never reads as calm.
	r.brake.observe(swapSample{at: r.at, used: 4 * GiB})
	// 30 calm seconds satisfy the release rule, but not the one-window rule.
	r.calm(58, 4*GiB)
	if !r.brake.engaged {
		t.Fatalf("released after %.0f s of history, before one full 60 s window", r.at-1000)
	}
	r.calm(2, 4*GiB)
	if r.brake.engaged || r.at-1000 != 60 {
		t.Fatalf("still engaged after a full calm window (at %.0f s): %q", r.at-1000, r.brake.reason)
	}
}

func TestSwapBrakeEngagesOnSwapOutSwapInAndGrowth(t *testing.T) {
	released := func() *brakeRun {
		r := newBrakeRun(t)
		r.brake.observe(swapSample{at: r.at, used: GiB})
		r.calm(60, GiB)
		if r.brake.engaged {
			t.Fatal("setup: the brake did not release")
		}
		return r
	}
	t.Run("swap-out above 1 MiB/s in one sample", func(t *testing.T) {
		r := released()
		if r.sample(0, 1*miB, GiB) {
			t.Fatal("exactly 1 MiB/s is not above the threshold")
		}
		if !r.sample(0, 1*miB+1, GiB) || r.brake.reason != brakeReasonSwapping {
			t.Fatal("swap-out above 1 MiB/s did not engage the brake")
		}
	})
	t.Run("swap-in above 4 MiB/s needs two consecutive samples", func(t *testing.T) {
		r := released()
		if r.sample(5*miB, 0, GiB) {
			t.Fatal("one swap-in sample engaged the brake")
		}
		if r.sample(0, 0, GiB) || r.sample(5*miB, 0, GiB) {
			t.Fatal("non-consecutive swap-in samples engaged the brake")
		}
		if !r.sample(5*miB, 0, GiB) {
			t.Fatal("two consecutive swap-in samples did not engage the brake")
		}
	})
	t.Run("swap used growing 256 MiB within 60 s", func(t *testing.T) {
		r := released()
		r.calm(20, GiB)
		if r.sample(0, 0, GiB+255*miB) {
			t.Fatal("255 MiB of growth engaged the brake")
		}
		if !r.sample(0, 0, GiB+256*miB) {
			t.Fatal("256 MiB of growth did not engage the brake")
		}
	})
	t.Run("a large stale swap level alone never engages it", func(t *testing.T) {
		r := released()
		r.calm(120, 40*GiB)
		if r.brake.engaged {
			t.Fatal("swap used that is not growing engaged the brake")
		}
	})
}

func TestSwapBrakeReleasesAfterThirtyCalmSecondsWithHysteresis(t *testing.T) {
	r := newBrakeRun(t)
	r.brake.observe(swapSample{at: r.at, used: GiB})
	r.calm(60, GiB)
	r.sample(0, 2*miB, GiB)
	if !r.brake.engaged {
		t.Fatal("setup: not engaged")
	}
	// 28 calm seconds are not enough; one in-between sample restarts the count.
	r.calm(28, GiB)
	if !r.brake.engaged {
		t.Fatal("released before 30 calm seconds")
	}
	// Above the calm thresholds but below the engage ones: neither calm nor swapping.
	if !r.sample(0, 512*1024, GiB) {
		t.Fatal("a swap-out of 512 KiB/s engaged or released the brake")
	}
	r.calm(28, GiB)
	if !r.brake.engaged {
		t.Fatal("the in-between sample did not restart the calm run")
	}
	r.calm(2, GiB)
	if r.brake.engaged || r.brake.reason != brakeReasonCalm {
		t.Fatal("not released after 30 uninterrupted calm seconds")
	}
	// Growth of more than 64 MiB over the trailing minute is not calm either.
	r.sample(0, 2*miB, GiB)
	r.calm(30, GiB+65*miB)
	if !r.brake.engaged {
		t.Fatal("released while swap used had grown 65 MiB in the trailing minute")
	}
	r.calm(70, GiB+65*miB)
	if r.brake.engaged {
		t.Fatal("not released once the growth left the trailing minute")
	}
}

func TestSwapBrakeTreatsAGapOrAnIncompleteSampleAsMissingHistory(t *testing.T) {
	r := newBrakeRun(t)
	r.brake.observe(swapSample{at: r.at, used: GiB})
	r.calm(60, GiB)
	if r.brake.engaged {
		t.Fatal("setup: not released")
	}
	// A controller that stopped sampling for a while starts a new history.
	r.at += brakeMaxSampleGap + 1
	r.brake.observe(swapSample{at: r.at, swapIn: 0, swapOut: 0, used: GiB, complete: true})
	if !r.brake.engaged {
		t.Fatal("a gap between samples read as calm")
	}
	r.calm(58, GiB)
	if !r.brake.engaged {
		t.Fatal("released before a full window after the gap")
	}
	r.calm(2, GiB)
	if r.brake.engaged {
		t.Fatal("not released a full calm window after the gap")
	}
	// An incomplete sample, which has no rates, breaks a calm run.
	r.sample(0, 2*miB, GiB)
	r.calm(20, GiB)
	r.at += 2
	r.brake.observe(swapSample{at: r.at, used: GiB})
	r.calm(28, GiB)
	if !r.brake.engaged {
		t.Fatal("an incomplete sample did not restart the calm run")
	}
	// A clock that goes backwards is not history either.
	r.brake.observe(swapSample{at: r.at - 100, used: GiB, complete: true})
	if !r.brake.engaged || r.brake.history[0].at != r.at-100 {
		t.Fatal("a backwards clock was trusted")
	}
}

// A calm run that starts at time zero is still a calm run: 30 calm seconds
// release a brake whose window is already observed.
func TestSwapBrakeReleasesAfterThirtyCalmSecondsStartingAtTimeZero(t *testing.T) {
	brake := newSwapBrake()
	brake.seen, brake.started, brake.last = true, -100, 0
	r := &brakeRun{t: t, brake: brake}
	r.calm(28, GiB)
	if !r.brake.engaged {
		t.Fatal("released before 30 calm seconds")
	}
	r.calm(2, GiB)
	if r.brake.engaged {
		t.Fatal("a calm run that began at time zero was not counted")
	}
}

// The brake's time is the steady clock. Wall time only tells a sleep or a
// forward step (the wall clock ran ahead of the steady one) from a stalled
// controller; a step of the wall clock backwards observed the host throughout.
func TestClocksSkippedOnlyWhenTheWallClockRunsAheadOfTheSteadyOne(t *testing.T) {
	for name, entry := range map[string]struct {
		steady, wall float64
		want         bool
	}{
		"ordinary tick":            {2, 2.0004, false},
		"stalled controller":       {30, 30, false},
		"sleep":                    {2, 600, true},
		"forward step of 5 s":      {2, 7, true},
		"backward step":            {2, -3600, false},
		"drift inside the allowed": {10, 10.9, false},
	} {
		if got := clocksSkipped(clockPair{100, 5000}, clockPair{100 + entry.steady, 5000 + entry.wall}); got != entry.want {
			t.Errorf("%s: skipped=%v", name, got)
		}
	}
}

func TestSwapBrakeRestartsOnASkippedSampleAndKeepsOrderOnTheSteadyClock(t *testing.T) {
	r := newBrakeRun(t)
	r.calm(brakeWindowSeconds+brakeCalmSeconds, 0)
	if r.brake.engaged {
		t.Fatal("the brake did not release")
	}
	// Steady time moves on as ever: a wall clock step cannot reorder samples.
	r.calm(20, 0)
	if r.brake.engaged {
		t.Fatal("calm samples re-engaged a released brake")
	}
	r.at += 2
	r.brake.observe(swapSample{at: r.at, complete: true, skipped: true})
	if !r.brake.engaged || r.brake.reason != brakeReasonObserving {
		t.Fatalf("a sleep must read as missing history: engaged=%v %q", r.brake.engaged, r.brake.reason)
	}
}
