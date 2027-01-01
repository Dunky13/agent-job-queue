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

// headroomFixture is a controller over a fake queue whose single floor slot is
// held by a lease, so every queued command is a candidate for an extra start.
//
// The time of its host samples is the fixture's own, not the runner's: the
// sampler's clocks move by one controller interval (2 s) for each tick and by
// nothing else, so a test that takes a long time on a slow machine (a database
// that is slow to write, a scanner, a paused VM) still has samples that make a
// complete interval, a brake that has observed without a gap, and a host that is
// fresh. The wall clock starts a little before the system's, so a sample is
// never dated in the future.
type headroomFixture struct {
	g          *Gate
	snapshot   Object
	controller *Controller
	tokens     []string
	ticks      int
	steady     float64
}

const headroomTickSeconds = 2.0

func newHeadroomFixture(t *testing.T) *headroomFixture {
	t.Helper()
	g, snapshot, controller := laneControllerFixture(t, Object{"qa": fixtureLane("qa", 2, 0, 1, true, 0)}, false)
	f := &headroomFixture{g: g, snapshot: snapshot, controller: controller, steady: 1000}
	sampler := controller.sampler
	wall := resourceNow() - 5 - f.steady
	sampler.clock = func() float64 { return f.steady }
	sampler.wallClock = func() float64 { return wall + f.steady }
	// The sample a tick's interval begins at; the host's CPU counters then advance, so the first tick's sample is complete.
	mustHost(t, sampler)
	sampler.backend.(*fakeResourceBackend).raw["cpuTicks"] = []any{110, 100, 290, 100}
	snapshot["groups"] = Object{"default": Object{"parallel_tasks": 1, "status": "Running"}}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	obj(snapshot["tasks"])["100"] = Object{"kind": "lease", "lane": "qa", "label": "session", "priority": 0, "created_at": now, "status": Object{"Running": Object{"start": now}}, "lease": Object{"state": "held", "ttlSeconds": 0, "meta": Object{}}}
	return f
}

// job queues a command with its own workload identity, known or not.
func (f *headroomFixture) job(t *testing.T, known bool) Object {
	t.Helper()
	n := len(f.tokens) + 1
	value := strings.Repeat(fmt.Sprintf("%x", n), 32)
	identity := Object{"family": strings.Repeat(fmt.Sprintf("%x", n), 64), "variant": strings.Repeat("b", 64), "context": strings.Repeat("c", 64)}
	if e := WritePrivate(filepath.Join(f.g.State, "workloads", value+".json"), identity); e != nil {
		t.Fatal(e)
	}
	if known {
		seedConfidentJob(t, f.controller, identity, "opaque-capacity")
	}
	obj(f.snapshot["tasks"])[fmt.Sprint(n)] = Object{"command": "agent-heavy execute " + value, "status": Object{"Queued": Object{}}, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "priority": 0}
	f.tokens = append(f.tokens, value)
	writeSchedulerSnapshot(t, f.g, f.snapshot)
	return identity
}

func (f *headroomFixture) starts(t *testing.T) []string {
	t.Helper()
	started := []string{}
	for _, line := range strings.Split(schedulerCalls(t, f.g), "\n") {
		if strings.HasPrefix(line, "start ") {
			started = append(started, strings.TrimPrefix(line, "start "))
		}
	}
	return started
}

// interval moves the fixture's clocks on by one controller interval and the
// host's CPU counters with them, so the next sample is complete.
func (f *headroomFixture) interval() {
	f.ticks++
	f.steady += headroomTickSeconds
	f.controller.sampler.backend.(*fakeResourceBackend).raw["cpuTicks"] = []any{110 + 10*f.ticks, 100, 290 + 90*f.ticks, 100}
}

// tick runs one controller interval.
func (f *headroomFixture) tick(t *testing.T) Object {
	t.Helper()
	state, e := f.tickError()
	if e != nil {
		t.Fatal(e)
	}
	return state
}

// tickError is a tick whose error the test looks at.
func (f *headroomFixture) tickError() (Object, error) {
	f.interval()
	return f.controller.Tick()
}

func decisionOf(state Object, token string) Object {
	return obj(obj(obj(state["jobs"])[token])["decision"])
}

// Every confident extra that fits starts in the same interval. Each one holds
// its whole predicted peak as it is admitted, so the next is judged against
// what is left.
func TestControllerStartsEveryFittingExtraInOneInterval(t *testing.T) {
	f := newHeadroomFixture(t)
	for i := 0; i < 3; i++ {
		f.job(t, true)
	}
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 3 || got[0] != "1" || got[1] != "2" || got[2] != "3" {
		t.Fatalf("one interval must start every fitting job in queue order: %v", got)
	}
	for _, token := range f.tokens {
		if decision := decisionOf(state, token); !boolean(decision["allowed"]) {
			t.Fatalf("a started job reads as not admitted: %v", decision)
		}
	}
}

// The extras admitted in one interval add up: with memory for two predicted
// peaks above the operator's headroom, the third waits for headroom.
func TestControllerCumulativeReservationStopsAtTheHeadroom(t *testing.T) {
	f := newHeadroomFixture(t)
	for i := 0; i < 3; i++ {
		f.job(t, true)
	}
	peak := int64(256 * 1024 * 1024 * 5 / 4) // the exact estimate's 1.25 margin
	host := f.controller.sampler.backend.(*fakeResourceBackend).raw
	host["availableMemoryBytes"] = int64(headroomReserve(Object{"totalMemoryBytes": host["totalMemoryBytes"]}, defaultResourceSettings())) + 2*peak + 1024
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 2 {
		t.Fatalf("two peaks fit, so exactly two extras start: %v", got)
	}
	if reason := text(decisionOf(state, f.tokens[2])["reason"]); !strings.Contains(reason, "peak memory headroom") {
		t.Fatalf("the third job must wait for headroom: %q", reason)
	}
}

// An unfamiliar job never runs above the limit, and while it is the head of the
// queue nothing behind it does either: it takes the next free floor slot.
func TestControllerNeverStartsAnUnfamiliarExtraAndItBlocksTheJobsBehindIt(t *testing.T) {
	f := newHeadroomFixture(t)
	f.job(t, false)
	f.job(t, true)
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("an unfamiliar head job, or a job behind it, started above the limit: %v", got)
	}
	if reason := text(decisionOf(state, f.tokens[0])["reason"]); !strings.Contains(reason, "unfamiliar job is next") {
		t.Fatalf("head job reason: %q", reason)
	}
	if reason := text(decisionOf(state, f.tokens[1])["reason"]); !strings.Contains(reason, "unfamiliar job is next") {
		t.Fatalf("a known job behind an unfamiliar head must wait for it: %q", reason)
	}
}

func TestControllerNeverStartsALowConfidenceExtraEvenWhenItIsAlone(t *testing.T) {
	f := newHeadroomFixture(t)
	identity := f.job(t, false)
	// Four runs are one short of confident.
	for i := 0; i < 4; i++ {
		if e := f.controller.store.Record(fmt.Sprintf("short-%d", i), identity, "opaque-capacity", Object{"memoryBytes": 256 * 1024 * 1024, "cpuCores": 0.2, "cpuSeconds": 2.0, "durationSeconds": 10}, true, profileZero()); e != nil {
			t.Fatal(e)
		}
	}
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("a low-confidence job started above the limit: %v", got)
	}
	if reason := text(decisionOf(state, f.tokens[0])["reason"]); !strings.Contains(reason, "unfamiliar job is next") {
		t.Fatalf("low-confidence reason: %q", reason)
	}
}

// A controller that has just started has not watched swap for a full minute, so
// extras wait even for a job that fits, and the status says why.
func TestControllerHoldsExtrasUntilTheRestartedBrakeHasObservedAWindow(t *testing.T) {
	f := newHeadroomFixture(t)
	f.job(t, true)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("an extra started while the restarted brake was engaged: %v", got)
	}
	if brake := obj(state["brake"]); !boolean(brake["engaged"]) || text(brake["reason"]) != brakeReasonObserving {
		t.Fatalf("the status must publish the engaged brake and why: %v", state["brake"])
	}
	if reason := text(decisionOf(state, f.tokens[0])["reason"]); reason != decisionBrakeObserving {
		t.Fatalf("extra reason under a brake that only observes: %q", reason)
	}
	releaseBrake(t, f.controller)
	state = f.tick(t)
	if got := f.starts(t); len(got) != 1 || boolean(obj(state["brake"])["engaged"]) {
		t.Fatalf("the released brake must let the job start: %v %v", got, state["brake"])
	}
}

// Critical memory pressure holds extras. The floor is not the controller's to
// hold: its decision stays allowed, no grant is needed and nothing is started.
func TestControllerNeverHoldsTheFloorUnderCriticalPressureOrTheBrake(t *testing.T) {
	g, snapshot, controller := laneControllerFixture(t, Object{}, true)
	value := strings.Repeat("1", 32)
	if e := WritePrivate(filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity()); e != nil {
		t.Fatal(e)
	}
	obj(snapshot["tasks"])["1"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Queued": Object{}}, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "priority": 0}
	writeSchedulerSnapshot(t, g, snapshot)
	controller.sampler.backend.(*fakeResourceBackend).raw["memoryPressure"] = "critical"
	state, e := controller.Tick()
	if e != nil {
		t.Fatal(e)
	}
	decision := obj(obj(obj(state["jobs"])[value])["decision"])
	if !boolean(decision["allowed"]) || decision["reason"] != "Within the parallel job limit" {
		t.Fatalf("the floor was held under pressure with the brake engaged: %v", decision)
	}
	if !boolean(obj(state["brake"])["engaged"]) || obj(state["host"])["memoryPressure"] != "critical" {
		t.Fatalf("the status must show the brake and the pressure: %v", state)
	}
	if calls := schedulerCalls(t, g); strings.Contains(calls, "start") {
		t.Fatalf("the controller started a floor job: %s", calls)
	}
	admissions, e := ReadPrivate(filepath.Join(g.State, "resource-admissions.json"))
	if e != nil || len(obj(admissions["grants"])) != 0 {
		t.Fatalf("a floor job needs no grant: %v %v", admissions, e)
	}
}

// Fixed mode learns the same way: it records the decision adaptive would have
// made, and neither grants nor starts anything.
func TestControllerInFixedModeRecordsTheDecisionAdaptiveWouldMakeAndStartsNothing(t *testing.T) {
	f := newHeadroomFixture(t)
	f.job(t, true)
	if e := WritePrivate(filepath.Join(f.g.State, "scheduling.json"), Object{"mode": "fixed", "generation": "fixture-generation"}); e != nil {
		t.Fatal(e)
	}
	releaseBrake(t, f.controller)
	state := f.tick(t)
	if got := f.starts(t); len(got) != 0 {
		t.Fatalf("fixed mode started a job from the controller: %v", got)
	}
	if !boolean(decisionOf(state, f.tokens[0])["allowed"]) {
		t.Fatalf("the recorded decision should say the job would fit: %v", decisionOf(state, f.tokens[0]))
	}
	var rows int
	if e := f.controller.store.connection(false, func(c profileSQL) error {
		return c.QueryRowContext(profileContext, "SELECT COUNT(*) FROM decisions WHERE mode='fixed' AND allowed=1").Scan(&rows)
	}); e != nil || rows != 1 {
		t.Fatalf("the fixed-mode decision was not recorded: %d %v", rows, e)
	}
	admissions, _ := ReadPrivate(filepath.Join(f.g.State, "resource-admissions.json"))
	if len(obj(admissions["grants"])) != 0 {
		t.Fatalf("fixed mode wrote a grant: %v", admissions)
	}
}

// The floor is reported when running jobs leave less than the headroom free.
func TestFloorOverHeadroomReportsRunningJobsThatBreachTheHeadroom(t *testing.T) {
	settings := defaultResourceSettings()
	for _, entry := range []struct {
		name    string
		mutate  func(Object)
		running bool
		want    string
	}{
		{"plenty free", func(Object) {}, true, ""},
		{"memory below the reserve", func(h Object) { h["availableMemoryBytes"] = GiB }, true, "memory"},
		// 10% of 8 GiB is under the 1 GiB minimum, so 1 GiB is kept free even at 12% free.
		{"memory below the 1 GiB minimum", func(h Object) { h["totalMemoryBytes"], h["availableMemoryBytes"] = 8*GiB, GiB-1 }, true, "memory"},
		{"cpu above the budget", func(h Object) { h["cpuBusyCores"] = 7.5 }, true, "cpu"},
		{"cpu within the budget", func(h Object) { h["cpuBusyCores"] = 7.0 }, true, ""},
		{"both", func(h Object) { h["availableMemoryBytes"], h["cpuBusyCores"] = GiB, 7.5 }, true, "both"},
		{"nothing of the queue running", func(h Object) { h["availableMemoryBytes"] = 0 }, false, ""},
	} {
		host := fixtureResourceHost()
		entry.mutate(host)
		if got := overHeadroom(host, entry.running, settings); got != entry.want || floorOverHeadroom(host, entry.running, settings) != (entry.want != "") {
			t.Errorf("%s: %q", entry.name, got)
		}
	}
}

func TestSchedulingSettingsReadRetiredShadowAsFixedAndRefuseItAsInput(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	if e := WritePrivate(filepath.Join(g.State, "scheduling.json"), Object{"mode": "shadow", "generation": "legacy"}); e != nil {
		t.Fatal(e)
	}
	settings, e := SchedulingSettings(g)
	if e != nil || settings["mode"] != "fixed" {
		t.Fatalf("a Learn only file must read as fixed: %v %v", settings, e)
	}
	if e = SetSchedulingMode(g, "shadow"); e == nil || !strings.Contains(e.Error(), "fixed") {
		t.Fatalf("shadow must be refused with a message that names fixed: %v", e)
	}
	// Switching to fixed from a legacy shadow file is the same mode: nothing to do.
	if e = SetSchedulingMode(g, "fixed"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(g.State, "scheduling.json")); e != nil {
		t.Fatal(e)
	}
}

// The daemon may grant a floor lease with a reservation after the controller
// counted the held ones. The controller's start of a lease from a lane outside
// the limit is rechecked against the leases held now.
func TestDaemonRechecksAControllerStartedLeaseAgainstTheLeasesHeldNow(t *testing.T) {
	d, _ := laneDaemon(t, 2, map[string]string{"devices": `{"schemaVersion":1,"name":"devices","lanes":[
  {"name":"inside","concurrency":1,"reservation":{"memoryMiB":6144}},
  {"name":"outside","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":4096}}]}`})
	if e := WritePrivate(filepath.Join(d.g.State, "scheduling.json"), Object{"mode": "adaptive", "generation": "fixture-generation"}); e != nil {
		t.Fatal(e)
	}
	// 16 GiB with 8 GiB available, and a 1.6 GiB reserve.
	publishSchedulerFixture(t, d.g, fixtureResourceHost(), 0)
	outside := acquireTestLease(t, d, "outside", nil)
	// The adaptive daemon leaves a lease outside the limit to the controller.
	if state := text(leaseState(t, d, outside)["state"]); state != "queued" {
		t.Fatalf("the daemon granted a controller lease: %s", state)
	}
	// The controller counted no held lease, then the daemon granted a floor lease.
	inside := acquireTestLease(t, d, "inside", nil)
	if state := text(leaseState(t, d, inside)["state"]); state != "held" {
		t.Fatalf("a floor lease was not granted: %s", state)
	}
	id, _ := integer(outside["id"])
	if _, e := d.control("start", Object{"id": id, "recheck": true}); !errors.Is(e, errQueueNoHeadroom) {
		t.Fatalf("a lease that no longer fits was started: %v", e)
	}
	if state := text(leaseState(t, d, outside)["state"]); state != "queued" {
		t.Fatalf("the refused lease changed state: %s", state)
	}
	// Once the floor lease is released the same start fits.
	insideID, _ := integer(inside["id"])
	if _, e := d.control("lease-release", Object{"id": insideID, "force": true}); e != nil {
		t.Fatal(e)
	}
	if _, e := d.control("start", Object{"id": id, "recheck": true}); e != nil {
		t.Fatalf("a fitting lease was refused: %v", e)
	}
}

// A brake that has only restarted says so; swapping keeps its own words.
func TestResourceDecisionNamesWhyTheBrakeHolds(t *testing.T) {
	host, prediction := fixtureResourceHost(), fixturePrediction()
	for observing, want := range map[bool]string{true: decisionBrakeObserving, false: "Waiting for swapping to settle"} {
		_, reason := resourceDecision(host, prediction, nil, 8, 8, leaseReservations{}, admissionContext{settings: defaultResourceSettings(), brake: true, brakeObserving: observing, headConfident: true})
		if reason != want {
			t.Errorf("observing=%v: %q", observing, reason)
		}
	}
	if strings.Contains(decisionBrakeObserving, "swapping") {
		t.Fatal("an observing brake must not claim swapping")
	}
}
