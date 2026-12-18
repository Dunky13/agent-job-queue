//go:build unix

package backend

import (
	"strings"
	"testing"
)

// decisionCase is one row of the admission table: a host, a candidate, the
// active jobs, the occupied slots and the limit, and what must come out.
type decisionCase struct {
	name     string
	occupied int
	limit    int
	host     func(Object)
	cand     func(Object)
	active   func() []Object
	ctx      func(*admissionContext)
	allowed  bool
	reason   string // a substring of the explanation
}

func confidentActive(memory int, cpu float64) Object {
	return resourceActive(fixturePrediction(), memory, cpu, true)
}

// The floor is fixed mode: below the limit nothing but the limit matters, and
// above it a job must be confident, fit, and meet every other check.
func TestResourceDecisionTable(t *testing.T) {
	one := func() []Object { return []Object{confidentActive(GiB, 1)} }
	unmeasured := func() []Object { return []Object{resourceActive(fixturePrediction(), GiB, 1, false)} }
	unfamiliar := func() []Object {
		unknown := fixturePrediction()
		unknown["confident"], unknown["samples"] = false, 2
		return []Object{resourceActive(unknown, GiB, 1, true)}
	}
	warmedUp := func() []Object {
		known := fixturePrediction()
		known["confident"], known["samples"] = false, 3
		return []Object{resourceActive(known, GiB, 1, true)}
	}
	unconfident := func(p Object) { p["confident"], p["samples"], p["confidence"], p["source"] = false, 0, "low", "prior" }
	cases := []decisionCase{
		// The floor behaves like fixed mode.
		{name: "floor, nothing else", occupied: 0, limit: 2, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor ignores an unknown job", occupied: 1, limit: 2, cand: unconfident, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor ignores an unknown head job", occupied: 1, limit: 2, ctx: func(c *admissionContext) { c.headConfident = false }, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor under critical pressure", occupied: 1, limit: 2, host: func(h Object) { h["memoryPressure"] = "critical" }, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor with the swap brake engaged", occupied: 1, limit: 2, ctx: func(c *admissionContext) { c.brake = true }, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor when its jobs alone breach the headroom", occupied: 1, limit: 2, host: func(h Object) { h["availableMemoryBytes"], h["cpuBusyCores"] = 0, 8.0 }, active: one, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor without a usable host sample", occupied: 0, limit: 1, host: func(h Object) { h["complete"] = false }, allowed: true, reason: "Within the parallel job limit"},
		{name: "floor job larger than the machine", occupied: 0, limit: 1, cand: func(p Object) { p["memoryBytes"] = 64 * GiB }, allowed: true, reason: "Within the parallel job limit"},
		{name: "a lane outside the limit follows its own concurrency", occupied: -1, limit: 1, cand: unconfident, host: func(h Object) { h["memoryPressure"] = "critical" }, allowed: true, reason: "Lane concurrency applies"},

		// Extras need a confident job that fits.
		{name: "extra that fits", occupied: 1, limit: 1, active: one, allowed: true, reason: "fits the headroom"},
		{name: "extra with no other jobs running", occupied: 1, limit: 1, allowed: true, reason: "fits the headroom"},
		{name: "extra that is not confident", occupied: 1, limit: 1, active: one, cand: unconfident, allowed: false, reason: "Not confident enough"},
		{name: "unknown head job blocks extras behind it", occupied: 1, limit: 1, active: one, ctx: func(c *admissionContext) { c.headConfident = false }, allowed: false, reason: "unfamiliar job is next"},
		{name: "confident active job not yet completely measured holds its whole peak", occupied: 1, limit: 1, active: unmeasured, allowed: true, reason: "fits the headroom"},
		{name: "confident active job not yet measured whose whole peak leaves no room", occupied: 1, limit: 1, active: unmeasured, host: func(h Object) {
			h["availableMemoryBytes"] = int64(2*GiB) + int64(headroomReserve(h, defaultResourceSettings())) - 1
		}, allowed: false, reason: "peak memory headroom"},
		{name: "unfamiliar active job not completely measured", occupied: 1, limit: 1, active: func() []Object {
			unknown := fixturePrediction()
			unknown["confident"], unknown["samples"] = false, 3
			return []Object{resourceActive(unknown, GiB, 1, false)}
		}, allowed: false, reason: "complete measurements"},
		{name: "active job never measured (a pending start)", occupied: 1, limit: 1, active: func() []Object { return []Object{unknownReservation()} }, allowed: false, reason: "complete measurements"},
		{name: "unfamiliar active job with fewer than 3 samples", occupied: 1, limit: 1, active: unfamiliar, allowed: false, reason: "unfamiliar workload"},
		{name: "unfamiliar active job with 3 samples and a complete measurement", occupied: 1, limit: 1, active: warmedUp, allowed: true, reason: "fits the headroom"},
		{name: "swap brake engaged", occupied: 1, limit: 1, active: one, ctx: func(c *admissionContext) { c.brake = true }, allowed: false, reason: "swapping"},
		{name: "memory pressure warning", occupied: 1, limit: 1, active: one, host: func(h Object) { h["memoryPressure"] = "warning" }, allowed: false, reason: "memory pressure"},
		{name: "memory pressure critical", occupied: 1, limit: 1, active: one, host: func(h Object) { h["memoryPressure"] = "critical" }, allowed: false, reason: "memory pressure"},
		{name: "host sample not complete", occupied: 1, limit: 1, active: one, host: func(h Object) { h["complete"] = false }, allowed: false, reason: "complete resource interval"},
		{name: "invalid host", occupied: 1, limit: 1, active: one, host: func(h Object) { delete(h, "machine") }, allowed: false, reason: "valid resource observations"},
		{name: "free disk below the reserve", occupied: 1, limit: 1, active: one, host: func(h Object) { h["diskFreeBytes"] = GiB - 1 }, allowed: false, reason: "free disk"},
		{name: "swap already in use is not a block", occupied: 1, limit: 1, active: one, host: func(h Object) { h["swapUsedBytes"], h["swapOutBytesPerSecond"] = 40*GiB, 512.0 }, allowed: true, reason: "fits the headroom"},
		{name: "peak larger than the machine", occupied: 1, limit: 1, active: one, cand: func(p Object) { p["memoryBytes"] = 16 * GiB }, allowed: false, reason: "exceeds"},
		{name: "cpu larger than the machine", occupied: 1, limit: 1, active: one, cand: func(p Object) { p["cpuCores"] = 8.0 }, allowed: false, reason: "exceeds"},
		{name: "memory peak does not fit", occupied: 1, limit: 1, active: one, host: func(h Object) { h["availableMemoryBytes"] = 2 * GiB }, allowed: false, reason: "peak memory headroom"},
		{name: "memory peak fits exactly the reserve", occupied: 1, limit: 1, active: one, host: func(h Object) {
			h["availableMemoryBytes"] = int64(GiB) + int64(headroomReserve(h, defaultResourceSettings()))
		}, allowed: true, reason: "fits the headroom"},
		{name: "cpu does not fit", occupied: 1, limit: 1, active: one, host: func(h Object) { h["cpuBusyCores"] = 6.5 }, allowed: false, reason: "CPU headroom"},
		{name: "malformed prediction", occupied: 1, limit: 1, active: one, cand: func(p Object) { p["memoryBytes"] = true }, allowed: false, reason: "valid resource observations"},

		// The headroom settings change the reserve and the budget.
		{name: "memory headroom of 50 percent keeps half free", occupied: 1, limit: 1, active: one, host: func(h Object) { h["availableMemoryBytes"] = 6 * GiB }, ctx: func(c *admissionContext) { c.settings.MemoryHeadroom = 50 }, allowed: false, reason: "peak memory headroom"},
		{name: "memory headroom of 5 percent leaves less", occupied: 1, limit: 1, active: one, host: func(h Object) { h["availableMemoryBytes"] = 2 * GiB }, ctx: func(c *admissionContext) { c.settings.MemoryHeadroom = 5 }, allowed: true, reason: "fits the headroom"},
		{name: "cpu headroom of 50 percent halves the budget", occupied: 1, limit: 1, active: one, host: func(h Object) { h["cpuBusyCores"] = 3.5 }, ctx: func(c *admissionContext) { c.settings.CPUHeadroom = 50 }, allowed: false, reason: "CPU headroom"},
		{name: "cpu budget is 90 percent by default", occupied: 1, limit: 1, active: one, host: func(h Object) { h["cpuBusyCores"] = 6.1 }, allowed: true, reason: "fits the headroom"},
	}
	for _, entry := range cases {
		t.Run(entry.name, func(t *testing.T) {
			host, prediction, ctx := fixtureResourceHost(), fixturePrediction(), fixtureContext()
			if entry.host != nil {
				entry.host(host)
			}
			if entry.cand != nil {
				entry.cand(prediction)
			}
			if entry.ctx != nil {
				entry.ctx(&ctx)
			}
			var active []Object
			if entry.active != nil {
				active = entry.active()
			}
			allowed, reason := resourceDecision(host, prediction, active, entry.occupied, entry.limit, leaseReservations{}, ctx)
			if allowed != entry.allowed || !strings.Contains(reason, entry.reason) {
				t.Fatalf("allowed %v %q, want allowed %v containing %q", allowed, reason, entry.allowed, entry.reason)
			}
		})
	}
}

// Active jobs hold their whole predicted peak, not what they use now, and the
// host's use is counted once.
func TestResourceDecisionReservesActivePeaksAndCountsHostUseOnce(t *testing.T) {
	host := fixtureResourceHost()
	host["availableMemoryBytes"] = 4 * GiB
	host["cpuBusyCores"] = 4.0
	prediction := fixturePrediction()
	active := []Object{confidentActive(GiB, 1)}
	if allowed, reason := decideExtra(host, prediction, active); !allowed {
		t.Fatal("Current footprints double charged:", reason)
	}
	grows := fixturePrediction()
	grows["memoryBytes"] = 4 * GiB
	active[0] = resourceActive(grows, GiB, 1, true)
	if allowed, reason := decideExtra(host, prediction, active); allowed || !strings.Contains(reason, "memory headroom") {
		t.Fatal("Future memory growth not reserved:", reason)
	}
	host["availableMemoryBytes"] = 12 * GiB
	grows = fixturePrediction()
	grows["cpuCores"] = 5.0
	active[0] = resourceActive(grows, GiB, 1, true)
	if allowed, reason := decideExtra(host, prediction, active); allowed || !strings.Contains(reason, "CPU headroom") {
		t.Fatal("Future CPU growth not reserved:", reason)
	}
	active[0] = resourceActive(prediction, 3*GiB, 6, true)
	host["cpuBusyCores"] = 6.5
	if allowed, _ := decideExtra(host, prediction, active); allowed {
		t.Fatal("Measured overprediction invented free CPU")
	}
	// Held lease reservations count as active demand too.
	host["cpuBusyCores"] = 1.0
	if allowed, reason := resourceDecision(host, prediction, nil, 1, 1, leaseReservations{memoryBytes: float64(11 * GiB)}, fixtureContext()); allowed || !strings.Contains(reason, "memory headroom") {
		t.Fatal("A held lease's reservation was not charged:", reason)
	}
}
