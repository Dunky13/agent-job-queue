package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixtureResourceHost() Object {
	v := fixtureHostCounters()
	delete(v, "cpuTicks")
	delete(v, "swapInBytes")
	delete(v, "swapOutBytes")
	v["sampledAt"] = resourceNow()
	v["cpuBusyCores"] = 1.0
	v["swapInBytesPerSecond"] = 0.0
	v["swapOutBytesPerSecond"] = 0.0
	v["complete"] = true
	return v
}
func fixturePrediction() Object {
	return Object{"memoryBytes": GiB, "cpuCores": 1.0, "durationSeconds": 10.0, "samples": 12, "confidence": "high", "confident": true, "source": "variant"}
}
func fixtureContext() admissionContext {
	return admissionContext{settings: defaultResourceSettings(), headConfident: true}
}

// decideExtra is the decision for a job above the limit: every active job holds
// a slot, so the limit equals their number. The swap brake is released.
func decideExtra(host, prediction Object, active []Object) (bool, string) {
	return resourceDecision(host, prediction, active, len(active), len(active), leaseReservations{}, fixtureContext())
}
func resourceActive(prediction Object, memory int, cpu float64, complete bool) Object {
	return Object{"prediction": prediction, "observed": Object{"memoryBytes": memory, "cpuCores": cpu, "complete": complete}}
}
func schedulerFixtureGate(t *testing.T) (*Gate, Object) {
	t.Helper()
	directory := t.TempDir()
	state := filepath.Join(directory, "state")
	g := &Gate{State: state, Slot: filepath.Join(directory, "slot"), Config: filepath.Join(directory, "queue.json"), Jobs: filepath.Join(state, "jobs"), Receipts: filepath.Join(state, "receipts"), Metadata: filepath.Join(state, "metadata"), Cancelled: filepath.Join(state, "cancelled"), ControlEnv: map[string]string{"PATH": ToolPath}}
	if e := g.Prepare(); e != nil {
		t.Fatal(e)
	}
	g.queueControl = func(operation string, payload Object) (Object, error) {
		if operation == "snapshot" {
			data, err := os.ReadFile(g.Config)
			if err != nil {
				return nil, err
			}
			return decodeObject(data)
		}
		name := operation
		file, err := os.OpenFile(g.Config+".calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		fmt.Fprintf(file, "%s %v\n", name, payload["id"])
		return Object{}, nil
	}
	snapshot := Object{"tasks": Object{}, "groups": Object{"default": Object{"parallel_tasks": 2, "status": "Running"}}}
	writeSchedulerSnapshot(t, g, snapshot)
	if e := WritePrivate(filepath.Join(state, "scheduling.json"), Object{"mode": "adaptive", "generation": "fixture-generation"}); e != nil {
		t.Fatal(e)
	}
	return g, snapshot
}
func writeSchedulerSnapshot(t *testing.T, g *Gate, snapshot Object) {
	t.Helper()
	data, e := json.Marshal(snapshot)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(g.Config, data, 0600); e != nil {
		t.Fatal(e)
	}
}
func publishSchedulerFixture(t *testing.T, g *Gate, host Object, revision any) {
	t.Helper()
	boot, e := BootIdentity()
	if e != nil {
		t.Fatal(e)
	}
	value := Object{"generation": "fixture-generation", "boot": boot, "sampledAt": resourceNow(), "updatedAt": "fixture", "host": host, "jobs": Object{}, "available": true, "admissionReady": true, "brake": Object{"engaged": false, "reason": brakeReasonCalm}}
	if revision != nil {
		value["learningRevision"] = revision
	}
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), value); e != nil {
		t.Fatal(e)
	}
}
func schedulerFixtureGrant(t *testing.T, g *Gate, manual bool, expires float64) {
	t.Helper()
	configuration, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	ledger, e := SchedulingLedger(g, configuration)
	if e != nil {
		t.Fatal(e)
	}
	prediction := fixturePrediction()
	if manual {
		prediction = Object{}
	}
	obj(ledger["grants"])[strings.Repeat("1", 32)] = Object{"task_id": 1, "manual": manual, "expires": expires, "prediction": prediction}
	if e = WritePrivate(filepath.Join(g.State, "resource-admissions.json"), ledger); e != nil {
		t.Fatal(e)
	}
}
func sharing(members int) func(Object) int { return func(Object) int { return members } }

func TestSchedulingPermitRechecksHeartbeatExpiryLimitAndManualOverride(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	// Below the limit a worker passes by the fixed rule, with or without a grant.
	if allowed, e := schedulingPermit(g, marker, sharing(1)); e != nil || !allowed {
		t.Fatalf("Floor held: %v %v", allowed, e)
	}
	// At the limit it needs an unexpired automatic grant that still fits.
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || allowed {
		t.Fatal("Extra started without a grant", e)
	}
	schedulerFixtureGrant(t, g, false, resourceNow()+5)
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || !allowed {
		t.Fatalf("Valid grant held: %v %v", allowed, e)
	}
	// The brake and a stale heartbeat revoke the grant; the floor is untouched.
	brake := publishedBrake(t, g, true)
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || allowed {
		t.Fatal("An extra started under the swap brake", e)
	}
	if allowed, e := schedulingPermit(g, marker, sharing(1)); e != nil || !allowed {
		t.Fatal("The swap brake held the floor", e)
	}
	brake(false)
	obj(obj(snapshot["groups"])["default"])["status"] = "Paused"
	writeSchedulerSnapshot(t, g, snapshot)
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || allowed {
		t.Fatal("Paused queue allowed an extra", e)
	}
	schedulerFixtureGrant(t, g, true, resourceNow()+5)
	os.Remove(filepath.Join(g.State, "resource-status.json"))
	if allowed, e := schedulingPermit(g, marker, sharing(99)); e != nil || !allowed {
		t.Fatal("Explicit manual override depended on heartbeat/limit", e)
	}
	schedulerFixtureGrant(t, g, true, resourceNow()-1)
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || allowed {
		t.Fatal("Expired manual grant authorized work", e)
	}
}

// A held lease in a limit-sharing lane takes a floor slot in the worker's
// recheck too, so one member and one held lease fill a limit of 2.
func TestSchedulingPermitCountsHeldLeasesAgainstTheLimit(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	if allowed, e := schedulingPermit(g, marker, sharing(1)); e != nil || !allowed {
		t.Fatalf("Floor held: %v %v", allowed, e)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	obj(snapshot["tasks"])["100"] = Object{"kind": "lease", "lane": "qa", "label": "session", "priority": 0, "created_at": now, "status": Object{"Running": Object{"start": now}}, "lease": Object{"state": "held", "ttlSeconds": 0, "meta": Object{}}}
	writeSchedulerSnapshot(t, g, snapshot)
	if allowed, e := schedulingPermit(g, marker, sharing(1)); e != nil || allowed {
		t.Fatal("A worker ignored a held lease that fills the limit", e)
	}
}

// A slot member the controller has not measured yet holds its grant's whole
// predicted peak in the worker's recheck instead of refusing it, so grants
// issued in one tick do not wait for each other. Without a grant it refuses.
func TestSchedulingPermitReservesAnUnmeasuredGrantedMember(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	marker := Object{"token": strings.Repeat("1", 32), "task_id": 1}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	schedulerFixtureGrant(t, g, false, resourceNow()+5)
	other := strings.Repeat("2", 32)
	if e := os.MkdirAll(filepath.Join(g.Slot, "agent-heavy-jobs"), 0o700); e != nil {
		t.Fatal(e)
	}
	if e := WritePrivate(filepath.Join(g.Slot, "agent-heavy-jobs", "2-"+other+".json"), Object{"task_id": 2, "token": other}); e != nil {
		t.Fatal(e)
	}
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || allowed {
		t.Fatal("An unmeasured member without a grant did not hold the extra back", e)
	}
	configuration, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	ledger, e := SchedulingLedger(g, configuration)
	if e != nil {
		t.Fatal(e)
	}
	obj(ledger["grants"])[other] = Object{"task_id": 2, "manual": false, "expires": resourceNow() + 5, "prediction": fixturePrediction()}
	if e = WritePrivate(filepath.Join(g.State, "resource-admissions.json"), ledger); e != nil {
		t.Fatal(e)
	}
	if allowed, e := schedulingPermit(g, marker, sharing(2)); e != nil || !allowed {
		t.Fatalf("A granted member did not reserve its prediction: %v %v", allowed, e)
	}
}

// publishedBrake returns a setter for the brake in the published status.
func publishedBrake(t *testing.T, g *Gate, engaged bool) func(bool) {
	t.Helper()
	set := func(engaged bool) {
		value, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
		if e != nil {
			t.Fatal(e)
		}
		value["brake"] = Object{"engaged": engaged, "reason": "fixture"}
		if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), value); e != nil {
			t.Fatal(e)
		}
	}
	set(engaged)
	return set
}
func TestSchedulingStaleGenerationBootAndCorruptState(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	for _, entry := range []struct {
		key   string
		value any
	}{{"sampledAt", resourceNow() - 11}, {"sampledAt", resourceNow() + 100}, {"generation", "different"}, {"boot", "different"}} {
		publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
		value, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
		if e != nil {
			t.Fatal(e)
		}
		value[entry.key] = entry.value
		WritePrivate(filepath.Join(g.State, "resource-status.json"), value)
		state, e := SchedulingView(g)
		if e != nil || boolean(state["available"]) {
			t.Fatalf("Stale %s authorized heartbeat: %v %v", entry.key, state, e)
		}
	}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	host := fixtureResourceHost()
	host["sampledAt"] = resourceNow() - 11
	publishSchedulerFixture(t, g, host, 0)
	if state, e := SchedulingView(g); e != nil || boolean(state["available"]) {
		t.Fatal("Fresh wrapper revived stale host")
	}
	schedulerFixtureGrant(t, g, false, resourceNow()+5)
	ledger, e := ReadPrivate(filepath.Join(g.State, "resource-admissions.json"))
	if e != nil {
		t.Fatal(e)
	}
	obj(obj(obj(ledger["grants"])[strings.Repeat("1", 32)])["prediction"])["cpuCores"] = true
	WritePrivate(filepath.Join(g.State, "resource-admissions.json"), ledger)
	configuration, _ := SchedulingSettings(g)
	if _, e = SchedulingLedger(g, configuration); e == nil {
		t.Fatal("Malformed automatic prediction loaded")
	}
}
func TestLearningCorrectionInvalidatesGrantsAndRequiresFreshAppliedRevision(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	identity := fixtureIdentity()
	if e = observeProfile(store, identity, Object{"title": "Fixture workload"}); e != nil {
		t.Fatal(e)
	}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	schedulerFixtureGrant(t, g, false, resourceNow()+5)
	request := Object{"revision": 0, "label": "Explicit minimum", "memoryFloorBytes": 4 * GiB, "cpuFloorCores": nil}
	result, e := LearningCorrect(g, "edit", text(identity["family"]), request)
	if e != nil {
		t.Fatal(e)
	}
	if result.Revision != 1 || valueOf(result.Profile.MemoryFloorBytes) != 4*GiB {
		t.Fatalf("Save did not return committed correction: %v", result)
	}
	settings, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	admissions, e := SchedulingLedger(g, settings)
	if e != nil {
		t.Fatal(e)
	}
	if len(obj(admissions["grants"])) != 0 {
		t.Fatal("Automatic grant survived correction")
	}
	state, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if e != nil {
		t.Fatal(e)
	}
	state["generation"] = settings["generation"]
	state["sampledAt"] = resourceNow()
	WritePrivate(filepath.Join(g.State, "resource-status.json"), state)
	view, e := SchedulingView(g)
	if e != nil || boolean(view["available"]) {
		t.Fatal("Old controller republished pre-correction estimates", e)
	}
	request["revision"] = 0
	if _, e = LearningCorrect(g, "edit", text(identity["family"]), request); e == nil {
		t.Fatal("Stale correction accepted")
	}
}
func TestLearningLegacyAdaptiveCorrectionRejectedAndPrivateInputValidated(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	identity := fixtureIdentity()
	observeProfile(store, identity, Object{})
	publishSchedulerFixture(t, g, fixtureResourceHost(), nil)
	before, _ := os.ReadFile(filepath.Join(g.State, "scheduling.json"))
	if _, e = LearningCorrect(g, "edit", text(identity["family"]), Object{"revision": 0, "label": "New", "memoryFloorBytes": nil, "cpuFloorCores": nil}); e == nil {
		t.Fatal("Legacy controller permitted correction")
	}
	after, _ := os.ReadFile(filepath.Join(g.State, "scheduling.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("Rejected correction mutated scheduling state")
	}
	for _, input := range []string{`{"revision":0,"revision":1}`, `{"nested":{"a":1,"a":2}}`, `[]`, `null`, `{} {}`, strings.Repeat("x", maxLearningInput+1)} {
		if _, e = ReadLearningInput(strings.NewReader(input)); e == nil {
			t.Fatalf("Invalid private input accepted: %.60s", input)
		}
	}
	for _, request := range []Object{{"revision": 0, "confirm": 1}, {"revision": -1, "confirm": true}, {"revision": 1.0, "confirm": true}, {"revision": 0, "confirm": true, "extra": true}} {
		if _, e = ValidateLearningRequest("reset", request); e == nil {
			t.Fatal("Malformed correction accepted")
		}
	}
	var output, stderr bytes.Buffer
	code := LearningCLI(g, []string{"reset", text(identity["family"]), "--json"}, strings.NewReader(`{"revision":true,"confirm":true}`), &output, &stderr)
	if code != 125 || !strings.Contains(output.String(), `"error"`) || stderr.Len() != 0 {
		t.Fatal("JSON CLI error contract changed")
	}
}

// releaseBrake gives a controller the calm minute a restart otherwise waits for,
// ending at the given time, so tests do not wait one.
func releaseBrake(t *testing.T, c *Controller, end float64) {
	t.Helper()
	for at := end - 70; at <= end; at += 2 {
		c.brake.observe(swapSample{at: at, used: float64(GiB), complete: at > end-70})
	}
	if c.brake.engaged {
		t.Fatal("the brake did not release after a calm minute")
	}
}

// calmThrough feeds a brake the calm samples a calm fixture host would have
// reported while its controller was stalled up to now. A stall longer than
// brakeMaxSampleGap is missing history, which restarts a real brake for a full
// window; on a loaded CI runner that is the runner, not the fixture host.
func calmThrough(b *swapBrake, now float64) {
	for at := b.last + brakeMaxSampleGap/2; at < now; at += brakeMaxSampleGap / 2 {
		b.observe(swapSample{at: at, complete: true})
	}
}

// A released brake whose controller stalls for longer than a sample may be
// apart engages again, and calmThrough is what keeps a calm fixture host calm.
func TestCalmThroughKeepsAReleasedBrakeReleasedAcrossAControllerStall(t *testing.T) {
	for _, bridged := range []bool{false, true} {
		c := &Controller{brake: newSwapBrake()}
		releaseBrake(t, c, 1000)
		const stall = 3 * brakeMaxSampleGap
		if bridged {
			calmThrough(c.brake, 1000+stall)
		}
		c.brake.observe(swapSample{at: 1000 + stall, complete: true})
		if c.brake.engaged == bridged {
			t.Fatalf("bridged=%v: brake engaged=%v after a %.0fs stall", bridged, c.brake.engaged, stall)
		}
	}
}

// seedConfidentJob records enough exact runs for a prediction to be confident.
func seedConfidentJob(t *testing.T, c *Controller, identity Object, machine string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		if e := c.store.Record(fmt.Sprintf("seed-%s-%d", text(identity["family"])[:8], i), identity, machine, Object{"memoryBytes": 256 * 1024 * 1024, "cpuCores": 0.2, "cpuSeconds": 2.0, "durationSeconds": 10}, true, profileZero()); e != nil {
			t.Fatal(e)
		}
	}
}

// With the floor full, a confident job that fits is granted and started once;
// the pending grant holds its capacity until its worker has a slot.
func TestControllerPublishesGrantAndReservesPendingStart(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	snapshot["groups"] = Object{"default": Object{"parallel_tasks": 1, "status": "Running"}}
	snapshot["lanes"] = Object{"qa": fixtureLane("qa", 2, 0, 1, true, 0)}
	value := strings.Repeat("1", 32)
	identity := fixtureIdentity()
	WritePrivate(filepath.Join(g.State, "workloads", value+".json"), identity)
	tasks := obj(snapshot["tasks"])
	tasks["1"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Queued": Object{}}, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "priority": 0}
	// A held lease that shares the limit fills the single floor slot.
	tasks["2"] = Object{"kind": "lease", "lane": "qa", "label": "session", "priority": 0, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "status": Object{"Running": Object{"start": time.Now().UTC().Format(time.RFC3339Nano)}}, "lease": Object{"state": "held", "ttlSeconds": 0, "meta": Object{}}}
	writeSchedulerSnapshot(t, g, snapshot)
	s, b, now, _ := resourceFixture()
	s.wallClock = resourceNow
	epoch := time.Now()
	s.clock = func() float64 { return time.Since(epoch).Seconds() }
	mustHost(t, s)
	*now += 2
	b.raw["cpuTicks"] = []any{110, 100, 290, 100}
	controller, e := NewController(g, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer controller.Close()
	seedConfidentJob(t, controller, identity, "opaque-capacity")
	releaseBrake(t, controller, resourceNow())
	state, e := controller.Tick()
	if e != nil {
		t.Fatal(e)
	}
	if !boolean(state["available"]) || !boolean(obj(obj(obj(state["jobs"])[value])["decision"])["allowed"]) {
		t.Fatalf("Fresh safe candidate not selected: %v", state)
	}
	calls, _ := os.ReadFile(g.Config + ".calls")
	if strings.Count(string(calls), "start 1") != 1 {
		t.Fatalf("Expected one start: %s", calls)
	}
	*now += 2
	b.raw["cpuTicks"] = []any{120, 100, 480, 100}
	if _, e = controller.Tick(); e != nil {
		t.Fatal(e)
	}
	calls, _ = os.ReadFile(g.Config + ".calls")
	if strings.Count(string(calls), "start 1") != 1 {
		t.Fatal("Pending start capacity spent twice")
	}
}

// Every open costs file locks and page reads, so a long queue must not add any.
func TestControllerTickOpensHistoryOnceForAnyQueueLength(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	tasks := obj(snapshot["tasks"])
	for _, id := range []string{"1", "2", "3"} {
		value := strings.Repeat(id, 32)
		identity := fixtureIdentity()
		identity["family"] = strings.Repeat(id, 64)
		if e := WritePrivate(filepath.Join(g.State, "workloads", value+".json"), identity); e != nil {
			t.Fatal(e)
		}
		tasks[id] = Object{"command": "agent-heavy execute " + value, "status": Object{"Queued": Object{}}, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "priority": 0}
	}
	writeSchedulerSnapshot(t, g, snapshot)
	s, b, now, _ := resourceFixture()
	s.wallClock = resourceNow
	epoch := time.Now()
	s.clock = func() float64 { return time.Since(epoch).Seconds() }
	mustHost(t, s)
	*now += 2
	b.raw["cpuTicks"] = []any{110, 100, 290, 100}
	controller, e := NewController(g, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer controller.Close()
	before := countProfileConnections()
	if _, e = controller.Tick(); e != nil {
		t.Fatal(e)
	}
	if opened := countProfileConnections() - before; opened != 1 {
		t.Fatalf("Tick opened the history %d times", opened)
	}
	if e = controller.store.connection(false, func(c profileSQL) error {
		row, err := profileRow(c, "SELECT (SELECT count(*) FROM decisions) AS decisions,(SELECT count(*) FROM host_minutes) AS minutes")
		if err == nil && (metric(row["decisions"]) != 3 || metric(row["minutes"]) != 1) {
			err = fmt.Errorf("Unrecorded history: %v", row)
		}
		return err
	}); e != nil {
		t.Fatal(e)
	}
}
func TestControllerRunBaselineRestartGapAndFinalization(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	sampler, backend, now, _ := resourceFixture()
	controller, e := NewController(g, sampler, nil)
	if e != nil {
		t.Fatal(e)
	}
	value := strings.Repeat("2", 32)
	marker := Object{"pgid": 400, "members": backend.members, "executionStartedAt": resourceNow()}
	host := fixtureResourceHost()
	first, e := controller.SampleRun(2, value, marker, host, fixturePrediction(), false)
	if e != nil {
		t.Fatal(e)
	}
	if boolean(obj(first["observed"])["complete"]) || !boolean(controller.runs[value]["complete"]) {
		t.Fatal("Clean baseline marked entire run incomplete")
	}
	*now += 2
	backend.usages[101] = fixtureUsage(1, 2*GiB, 3e9)
	second, e := controller.SampleRun(2, value, marker, host, fixturePrediction(), false)
	if e != nil {
		t.Fatal(e)
	}
	if !boolean(obj(second["observed"])["complete"]) || metric(obj(second["prediction"])["memoryBytes"]) < 2*GiB {
		t.Fatal("Observed peak did not immediately raise live reservation")
	}
	backend.fail[101] = true
	*now += 2
	controller.SampleRun(2, value, marker, host, fixturePrediction(), false)
	delete(backend.fail, 101)
	*now += 2
	backend.usages[101] = fixtureUsage(1, 100, 5e9)
	controller.SampleRun(2, value, marker, host, fixturePrediction(), false)
	if boolean(controller.runs[value]["complete"]) {
		t.Fatal("Later successful samples erased observation outage")
	}
	fresh, e := NewController(g, sampler, nil)
	if e != nil {
		t.Fatal(e)
	}
	*now += 2
	fresh.SampleRun(2, value, marker, host, fixturePrediction(), false)
	if boolean(fresh.runs[value]["complete"]) {
		t.Fatal("Restart certified lost sampler history")
	}
	if e = controller.CensorRuns(); e != nil {
		t.Fatal(e)
	}
	retained, e := ReadPrivate(filepath.Join(g.State, "resource-runs", value+".json"))
	if e != nil || boolean(retained["complete"]) {
		t.Fatal("Outage censor did not survive restart")
	}
}
func TestControllerRunKeepsCompletenessThroughTheFinalSample(t *testing.T) {
	sampleTwice := func(t *testing.T) (*Controller, *fakeResourceBackend, *float64, *float64, func() (Object, error)) {
		t.Helper()
		g, _ := schedulerFixtureGate(t)
		sampler, backend, now, shift := resourceFixture()
		controller, e := NewController(g, sampler, nil)
		if e != nil {
			t.Fatal(e)
		}
		value := strings.Repeat("2", 32)
		marker := Object{"pgid": 400, "members": backend.members, "executionStartedAt": resourceNow()}
		sample := func() (Object, error) {
			return controller.SampleRun(2, value, marker, fixtureResourceHost(), fixturePrediction(), false)
		}
		for range 2 {
			if _, e = sample(); e != nil {
				t.Fatal(e)
			}
			*now += 2
		}
		return controller, backend, now, shift, sample
	}
	value := strings.Repeat("2", 32)
	t.Run("job exit during the final sample", func(t *testing.T) {
		controller, backend, _, _, sample := sampleTwice(t)
		backend.exited = map[int]bool{101: true}
		if _, e := sample(); e != nil {
			t.Fatal(e)
		}
		if !boolean(controller.runs[value]["complete"]) || boolean(controller.runs[value]["latestComplete"]) {
			t.Fatalf("Final sample changed the run's evidence: %v", controller.runs[value])
		}
	})
	t.Run("sampling error during the final sample", func(t *testing.T) {
		controller, backend, _, _, sample := sampleTwice(t)
		observedAt := controller.runs[value]["sampledAt"]
		backend.members = []Object{{"pid": 999, "birth": "stranger"}}
		if _, e := sample(); e != nil {
			t.Fatal(e)
		}
		if !boolean(controller.runs[value]["complete"]) || controller.runs[value]["sampledAt"] != observedAt {
			t.Fatalf("Failed final sample changed the run's evidence: %v", controller.runs[value])
		}
	})
	t.Run("repeated sampling errors", func(t *testing.T) {
		controller, backend, now, _, sample := sampleTwice(t)
		backend.members = []Object{{"pid": 999, "birth": "stranger"}}
		sample()
		*now += 2
		sample()
		if boolean(controller.runs[value]["complete"]) {
			t.Fatal("Repeated sampling errors kept the run complete")
		}
	})
	t.Run("failed sampling of a job that keeps running", func(t *testing.T) {
		controller, backend, now, _, sample := sampleTwice(t)
		backend.fail[101] = true
		sample()
		delete(backend.fail, 101)
		*now += 2
		sample()
		if boolean(controller.runs[value]["complete"]) {
			t.Fatal("Observed failure was erased by a later sample")
		}
	})
	t.Run("missed interval before the final sample", func(t *testing.T) {
		controller, _, now, _, sample := sampleTwice(t)
		*now += 600
		sample()
		if boolean(controller.runs[value]["complete"]) {
			t.Fatal("Final sample hid a missed interval")
		}
	})
}
func TestControllerFinalizationRecordsOnlyObservedRuns(t *testing.T) {
	stranger := []Object{{"pid": 999, "birth": "stranger"}}
	for _, scenario := range []struct {
		name          string
		finalSample   func(*testing.T, *Controller, *fakeResourceBackend, func() (Object, error))
		sampleAtEnd   bool
		receiptFirst  bool
		owned         bool
		spike         bool
		wantSuccesses int
	}{
		{name: "measured to the end", wantSuccesses: 1},
		{name: "job exit fails the final sample", finalSample: func(t *testing.T, _ *Controller, b *fakeResourceBackend, sample func() (Object, error)) {
			b.members = stranger
			sample()
		}, wantSuccesses: 1},
		{name: "receipt outlives the job", receiptFirst: true, wantSuccesses: 1},
		{name: "good sample lands just after the end", sampleAtEnd: true, wantSuccesses: 1},
		{name: "failing samples while an owned receipt outlives the job", receiptFirst: true, owned: true, wantSuccesses: 1},
		{name: "good samples while an owned receipt outlives the job", receiptFirst: true, owned: true, spike: true, wantSuccesses: 1},
		{name: "stall hidden behind a failed final sample", finalSample: func(t *testing.T, c *Controller, b *fakeResourceBackend, sample func() (Object, error)) {
			c.runs[strings.Repeat("2", 32)]["sampledAt"] = resourceNow() - 600
			b.members = stranger
			sample()
		}, wantSuccesses: 0},
		{name: "last sample long after the recorded end", finalSample: func(t *testing.T, c *Controller, _ *fakeResourceBackend, _ func() (Object, error)) {
			c.runs[strings.Repeat("2", 32)]["sampledAt"] = resourceNow() + 2*MaxSampleInterval
		}, wantSuccesses: 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			g, snapshot := schedulerFixtureGate(t)
			value := strings.Repeat("2", 32)
			if e := WritePrivate(filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity()); e != nil {
				t.Fatal(e)
			}
			sampler, backend, _, _ := resourceFixture()
			sampler.wallClock = resourceNow
			epoch := time.Now()
			sampler.clock = func() float64 { return time.Since(epoch).Seconds() }
			mustHost(t, sampler)
			backend.raw["cpuTicks"] = []any{110, 100, 290, 100}
			controller, e := NewController(g, sampler, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer controller.Close()
			marker := Object{"pgid": 400, "members": backend.members, "executionStartedAt": resourceNow()}
			sample := func() (Object, error) {
				return controller.SampleRun(2, value, marker, fixtureResourceHost(), fixturePrediction(), false)
			}
			for range 3 {
				time.Sleep(time.Millisecond)
				if _, e = sample(); e != nil {
					t.Fatal(e)
				}
			}
			if scenario.finalSample != nil {
				scenario.finalSample(t, controller, backend, sample)
			}
			ended := time.Now()
			if scenario.sampleAtEnd {
				time.Sleep(time.Millisecond)
				if _, e = sample(); e != nil {
					t.Fatal(e)
				}
			}
			obj(snapshot["tasks"])["2"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Done": Object{"start": ended.Add(-time.Second).UTC().Format(time.RFC3339Nano), "end": ended.UTC().Format(time.RFC3339Nano), "result": "Success"}}, "priority": 0}
			writeSchedulerSnapshot(t, g, snapshot)
			if scenario.receiptFirst {
				receipt := Object{"task_id": 2, "token": value}
				if scenario.owned {
					owner := backend.members
					receipt = Object{"task_id": 2, "token": value, "pgid": 400, "boot_uuid": "fixture-boot", "members": backend.members}
					if e = os.MkdirAll(g.Slot, 0700); e != nil {
						t.Fatal(e)
					}
					if e = WritePrivate(JobMarkerPath(g, receipt), receipt); e != nil {
						t.Fatal(e)
					}
					backend.members = stranger
					if scenario.spike {
						backend.members = owner
						backend.usages[101]["memoryBytes"] = uint64(8 << 30)
					}
				}
				if e = WritePrivate(g.ReceiptPath(2), receipt); e != nil {
					t.Fatal(e)
				}
				for range 3 {
					if _, e = controller.Tick(); e != nil {
						t.Fatal(e)
					}
				}
				if e = os.Remove(g.ReceiptPath(2)); e != nil {
					t.Fatal(e)
				}
			}
			if _, e = controller.Tick(); e != nil {
				t.Fatal(e)
			}
			successes, duration, memory := 0, 0.0, 0.0
			if e = controller.store.connection(false, func(c profileSQL) error {
				rows, e := profileRows(c, "SELECT success,duration,memory FROM runs")
				if len(rows) != 1 {
					t.Fatalf("Recorded %d runs", len(rows))
				}
				successes, duration, memory = int(metric(rows[0]["success"])), metric(rows[0]["duration"]), metric(rows[0]["memory"])
				return e
			}); e != nil {
				t.Fatal(e)
			}
			if actual := float64(ended.UnixNano())/1e9 - metric(marker["executionStartedAt"]); math.Abs(duration-actual) > .001 {
				t.Fatalf("Recorded duration %f, job ran for %f", duration, actual)
			}
			if memory >= 1<<30 {
				t.Fatalf("A sample of the finished job reached its evidence: %v bytes", memory)
			}
			if successes != scenario.wantSuccesses {
				t.Fatalf("Recorded success %d, want %d: %v", successes, scenario.wantSuccesses, controller.runs[value])
			}
		})
	}
}
func TestControllerFinalizesJobFirstSeenFinished(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			g, snapshot := schedulerFixtureGate(t)
			value := strings.Repeat("2", 32)
			if e := WritePrivate(filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity()); e != nil {
				t.Fatal(e)
			}
			sampler, backend, _, _ := resourceFixture()
			sampler.wallClock = resourceNow
			epoch := time.Now()
			sampler.clock = func() float64 { return time.Since(epoch).Seconds() }
			mustHost(t, sampler)
			backend.raw["cpuTicks"] = []any{110, 100, 290, 100}
			controller, e := NewController(g, sampler, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { controller.Close() }()
			ended := time.Now()
			obj(snapshot["tasks"])["2"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Done": Object{"start": ended.Add(-time.Second).UTC().Format(time.RFC3339Nano), "end": ended.UTC().Format(time.RFC3339Nano), "result": "Success"}}}
			writeSchedulerSnapshot(t, g, snapshot)
			receipt := Object{"task_id": 2, "token": value, "pgid": 400, "boot_uuid": "fixture-boot", "members": backend.members, "executionStartedAt": resourceNow()}
			if e = os.MkdirAll(g.Slot, 0700); e != nil {
				t.Fatal(e)
			}
			if e = WritePrivate(JobMarkerPath(g, receipt), receipt); e != nil {
				t.Fatal(e)
			}
			if e = WritePrivate(g.ReceiptPath(2), receipt); e != nil {
				t.Fatal(e)
			}
			backend.usages[101]["memoryBytes"] = uint64(20 << 30)
			for range 4 {
				time.Sleep(time.Millisecond)
				state, e := controller.Tick()
				if e != nil {
					t.Fatal(e)
				}
				if controller.scopesChecked.IsZero() {
					t.Fatal("Tick bypassed the expiring identity cache")
				}
				// Samples of a finished job stay out of its evidence, but it still holds this capacity.
				if held := metric(obj(obj(obj(state["jobs"])[value])["prediction"])["memoryBytes"]); held < 20<<30 {
					t.Fatalf("Admission reserved %v bytes for a job holding 20 GiB", held)
				}
			}
			persisted, e := ReadPrivate(filepath.Join(g.State, "resource-runs", value+".json"))
			if e != nil {
				t.Fatal(e)
			}
			if metric(persisted["samples"]) != 0 || text(persisted["machine"]) == "" {
				t.Fatalf("The persisted run must keep its identity and no samples of the finished job: %v", persisted)
			}
			if e = os.Remove(g.ReceiptPath(2)); e != nil {
				t.Fatal(e)
			}
			if restart {
				controller.Close()
				if controller, e = NewController(g, sampler, nil); e != nil {
					t.Fatal(e)
				}
			}
			if _, e = controller.Tick(); e != nil {
				t.Fatal(e)
			}
			if e = controller.store.connection(false, func(c profileSQL) error {
				rows, e := profileRows(c, "SELECT success FROM runs")
				if len(rows) != 1 || metric(rows[0]["success"]) != 0 {
					t.Fatalf("A job never sampled while running must record one incomplete run: %v", rows)
				}
				return e
			}); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestSchedulingPayloadMigrationRequiresAcknowledgedIdentity(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	value := strings.Repeat("1", 32)
	path, _ := g.PayloadPath(value)
	WritePrivate(path, Object{"token": value, "task_id": 2, "argv": []string{"go", "test"}, "cwd": t.TempDir(), "env": Object{}})
	if _, e := EnsureSchedulingIdentity(g, value, 1); e == nil {
		t.Fatal("Unacknowledged payload migrated")
	}
	payload, _ := ReadPrivate(path)
	payload["task_id"] = 1
	WritePrivate(path, payload)
	if identity, e := EnsureSchedulingIdentity(g, value, 1); e != nil || !validProfileIdentity(identity) {
		t.Fatalf("Acknowledged payload did not migrate: %v %v", identity, e)
	}
}
func TestResourceServiceFailurePublishesUnavailable(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	s := NewResourceSampler(".", &failingResourceBackend{})
	if e := serveScheduler(g, s, true); e == nil {
		t.Fatal("One-shot collection failure returned success")
	}
	value, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if e != nil || boolean(value["available"]) || value["host"] != nil {
		t.Fatalf("Failed service left usable heartbeat: %v %v", value, e)
	}
}

type failingResourceBackend struct{}

func (*failingResourceBackend) HostCounters() (Object, error) { return nil, fmt.Errorf("unavailable") }
func (*failingResourceBackend) Members(int) ([]Object, error) { return nil, fmt.Errorf("unavailable") }
func (*failingResourceBackend) Process(int, int) (Object, error) {
	return nil, fmt.Errorf("unavailable")
}

// A fast job removes its receipt between the controller's glob and its read.
// That used to fail the tick, so its learning evidence was lost.
func TestReceiptTokensSkipAReceiptThatVanishedAfterTheGlob(t *testing.T) {
	directory := t.TempDir()
	present := filepath.Join(directory, "1.json")
	value := token()
	if err := WritePrivate(present, Object{"task_id": 1, "token": value}); err != nil {
		t.Fatal(err)
	}
	tokens, err := receiptTokens([]string{filepath.Join(directory, "0.json"), present})
	if err != nil || len(tokens) != 1 || tokens[0] != value {
		t.Fatalf("vanished receipt failed the read: %q %v", tokens, err)
	}
	if err := os.WriteFile(filepath.Join(directory, "2.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := receiptTokens([]string{filepath.Join(directory, "2.json")}); err == nil {
		t.Fatal("a corrupt receipt was skipped like a vanished one")
	}
}
