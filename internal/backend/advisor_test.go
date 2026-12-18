//go:build unix

package backend

import (
	"bytes"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func TestAdviceRules(t *testing.T) {
	// Exactly on every raise threshold.
	raising := wire.AdviceSignals{FinishedJobs: 30, MinutesAtLimit: 120, FullShare: 0.20, WaitSeconds: 60}
	for _, tc := range []struct {
		name      string
		limit     int
		change    func(*wire.AdviceSignals)
		action    string
		otherApps bool
		reason    string
	}{
		{"every raise threshold met", 2, func(*wire.AdviceSignals) {}, "raise", false, "Raise the limit to 3"},
		{"no history", 0, func(*wire.AdviceSignals) {}, "keep", false, "No queue history yet"},
		{"29 jobs", 2, func(s *wire.AdviceSignals) { s.FinishedJobs = 29; s.Kills, s.QueueKills = 5, 5 }, "keep", false, "29 of 30 finished jobs"},
		{"119 minutes", 2, func(s *wire.AdviceSignals) { s.MinutesAtLimit = 119; s.QueuePressureShare = 1 }, "keep", false, "119 of 120 minutes"},
		{"full below a fifth", 2, func(s *wire.AdviceSignals) { s.FullShare = 0.19 }, "keep", false, "rarely wait"},
		{"wait below a minute", 2, func(s *wire.AdviceSignals) { s.WaitSeconds = 59 }, "keep", false, "rarely wait"},
		{"pressure just under the raise bound", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.019 }, "raise", false, ""},
		{"queue pressure blocks a raise", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.02 }, "keep", false, "some memory pressure"},
		{"the two pressures add up", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.01; s.OtherPressureShare = 0.01 }, "keep", false, "some memory pressure"},
		{"one kill blocks a raise", 2, func(s *wire.AdviceSignals) { s.Kills, s.QueueKills = 1, 1 }, "keep", false, "a killed job."},
		{"one kill under other apps blocks a raise", 2, func(s *wire.AdviceSignals) { s.Kills = 1 }, "keep", false, "caused by other apps"},
		{"two queue kills lower", 2, func(s *wire.AdviceSignals) { s.Kills, s.QueueKills = 2, 2 }, "lower", false, "2 jobs were killed"},
		{"kills under other apps never lower", 2, func(s *wire.AdviceSignals) { s.Kills, s.QueueKills = 3, 1 }, "keep", true, "2 jobs were killed under memory pressure caused by other apps"},
		{"queue pressure below a tenth", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.099 }, "keep", false, ""},
		{"queue pressure lowers", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.10 }, "lower", false, "Lower the limit to 1: queue jobs"},
		{"other pressure below a tenth", 2, func(s *wire.AdviceSignals) { s.OtherPressureShare = 0.099 }, "keep", false, "some memory pressure"},
		{"other apps never lower", 2, func(s *wire.AdviceSignals) { s.OtherPressureShare = 1 }, "keep", true, "caused by other apps"},
		{"both kinds of pressure", 2, func(s *wire.AdviceSignals) { s.QueuePressureShare = 0.2; s.OtherPressureShare = 0.2 }, "lower", true, "queue jobs"},
		{"nothing above the largest limit", MaxParallel, func(*wire.AdviceSignals) {}, "keep", false, "the highest"},
		{"nothing below one", 1, func(s *wire.AdviceSignals) { s.Kills, s.QueueKills = 2, 2 }, "keep", false, "the lowest"},
		{"one can be raised", 1, func(*wire.AdviceSignals) {}, "raise", false, "to 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signals := raising
			tc.change(&signals)
			got := adviseQueue(tc.limit, signals)
			if got.Action != tc.action || got.OtherAppsPressure != tc.otherApps || !strings.Contains(got.Reason, tc.reason) || valueOf(got.Limit) != tc.limit || (got.Limit == nil) != (tc.limit == 0) {
				t.Fatalf("got %q other apps %v, limit %v: %s", got.Action, got.OtherAppsPressure, valueOf(got.Limit), got.Reason)
			}
		})
	}
}

// adviceNow is a fixed clock, so fixtures do not move.
const adviceNow = 1_790_000_000.0

// adviceMinute records the minute that started n minutes before adviceNow.
func adviceMinute(t *testing.T, store *ProfileStore, n int, m hostMinute) {
	t.Helper()
	m.sampled = adviceNow - float64(n)*60
	if m.limit == 0 {
		m.limit = 2
	}
	if m.pressure == "" {
		m.pressure = "normal"
	}
	if m.mode == "" {
		m.mode = "fixed"
	}
	if e := store.RecordHostMinute(m); e != nil {
		t.Fatal(e)
	}
}

// adviceRun records a finished job that started n minutes before adviceNow and
// ran within that minute.
func adviceRun(t *testing.T, store *ProfileStore, token string, n int, wait float64, code int, cancelled bool) {
	t.Helper()
	started := adviceNow - float64(n)*60
	metrics := Object{"memoryBytes": GiB, "cpuCores": 1.0, "cpuSeconds": 1.0, "durationSeconds": 10, "sampledAt": started + 10, "started": started, "created": started - wait, "cancelled": cancelled}
	if e := store.Record(token, fixtureIdentity(), "fixture-machine", metrics, true, &code); e != nil {
		t.Fatal(e)
	}
}

// adviceHistory is a week at limit 2: 100 idle minutes, 100 with one job, 160
// at the limit of which 40 had a job waiting, and 40 jobs that waited 1 to 40
// seconds times scale. On a 16 GiB Mac each pressured minute held queueMemory.
func adviceHistory(t *testing.T, mode string, pressured int, queueMemory int64, scale float64) *ProfileStore {
	t.Helper()
	store := fixtureProfileStore(t)
	for n := range 360 {
		minute := hostMinute{available: 8 * GiB, mode: mode}
		switch {
		case n < 100:
		case n < 200:
			minute.occupied = 1
		default:
			minute.occupied = 2
			if mode == "adaptive" && n%2 == 0 {
				minute.occupied = 4 // Extras above the floor.
			}
			if n < 240 {
				minute.waiting = 1
			}
			if n >= 360-pressured {
				minute.pressure, minute.queueMemory = "warning", queueMemory
			}
		}
		adviceMinute(t, store, 360-n, minute)
	}
	for i := range 40 {
		adviceRun(t, store, fmt.Sprintf("job-%d", i), 160-i, scale*float64(i+1), 0, false)
	}
	return store
}

func mustAdvice(t *testing.T, store *ProfileStore) wire.Advice {
	t.Helper()
	advice, e := store.Advice(16*GiB, adviceNow)
	if e != nil {
		t.Fatal(e)
	}
	return advice
}

func TestAdviceSignals(t *testing.T) {
	for _, mode := range []string{"fixed", "adaptive"} {
		t.Run(mode, func(t *testing.T) {
			calm := mustAdvice(t, adviceHistory(t, mode, 0, 0, 10))
			want := wire.AdviceSignals{FinishedJobs: 40, MinutesAtLimit: 160, FullShare: 40.0 / 260, WaitSeconds: 300}
			if calm.Signals != want || calm.Action != "keep" || valueOf(calm.Limit) != 2 {
				t.Fatalf("calm: %q %+v", calm.Action, calm.Signals)
			}
			// 4 GiB is a quarter of this Mac: the queue's own pressure.
			queue := mustAdvice(t, adviceHistory(t, mode, 32, 4*GiB, 10))
			if queue.Action != "lower" || queue.OtherAppsPressure || queue.Signals.QueuePressureShare != 0.2 || queue.Signals.OtherPressureShare != 0 {
				t.Fatalf("queue pressure: %q %+v", queue.Action, queue.Signals)
			}
			other := mustAdvice(t, adviceHistory(t, mode, 32, 4*GiB-1, 10))
			if other.Action != "keep" || !other.OtherAppsPressure || other.Signals.OtherPressureShare != 0.2 || other.Signals.QueuePressureShare != 0 || !strings.Contains(other.Reason, "other apps") {
				t.Fatalf("other apps: %q %+v", other.Action, other.Signals)
			}
		})
	}
}

// Below a quarter of the Mac, queue jobs still count when they hold half of the
// memory in use, and the swap brake counts as pressure.
func TestAdvicePressureShareOfUsedMemory(t *testing.T) {
	store := fixtureProfileStore(t)
	for n := range 10 {
		minute := hostMinute{available: 12 * GiB, occupied: 2, queueMemory: 2 * GiB}
		switch n {
		case 0:
			minute.brake = true
		case 1:
			minute.pressure = "critical"
		case 2:
			minute.pressure, minute.queueMemory = "warning", 2*GiB-1
		case 3:
			minute.pressure, minute.occupied = "warning", 1 // Not at the limit.
		case 4:
			// A quarter of the Mac, though under half of the 14 GiB in use.
			minute.pressure, minute.available, minute.queueMemory = "warning", 2*GiB, 4*GiB
		}
		adviceMinute(t, store, n+1, minute)
	}
	signals := mustAdvice(t, store).Signals
	if signals.MinutesAtLimit != 9 || math.Abs(signals.QueuePressureShare-3.0/9) > 1e-9 || math.Abs(signals.OtherPressureShare-1.0/9) > 1e-9 {
		t.Fatalf("shares: %+v", signals)
	}
}

func TestAdviceCountsOnlyWhatHappenedAtThisLimitThisWeek(t *testing.T) {
	store := fixtureProfileStore(t)
	const week = 7 * 24 * 60
	// Each job ran in its own minute; the latest minute sets the limit, 2.
	for _, m := range []struct {
		age    int
		minute hostMinute
	}{
		{week + 5, hostMinute{occupied: 2, pressure: "warning"}},
		{40, hostMinute{limit: 3, occupied: 3, pressure: "warning"}},
		// The queue kill here rests on the quarter of the Mac alone.
		{30, hostMinute{occupied: 2, pressure: "warning", available: 2 * GiB, queueMemory: 4 * GiB}},
		{20, hostMinute{occupied: 2}},
		{15, hostMinute{occupied: 2, brake: true, available: 8 * GiB, queueMemory: 4*GiB - 1}},
		{10, hostMinute{occupied: 2, pressure: "critical"}},
	} {
		adviceMinute(t, store, m.age, m.minute)
	}
	adviceRun(t, store, "killed", 30, 100, 137, false)
	adviceRun(t, store, "killed again", 10, 200, 137, false)
	adviceRun(t, store, "cancelled by force", 10, 1, 137, true)
	adviceRun(t, store, "failed", 10, 1, 1, false)
	adviceRun(t, store, "killed with the brake on", 15, 1, 137, false)
	adviceRun(t, store, "killed without pressure", 20, 1, 137, false)
	adviceRun(t, store, "killed at another limit", 40, 900, 137, false)
	adviceRun(t, store, "killed last week", week+5, 900, 137, false)
	got := mustAdvice(t, store)
	if valueOf(got.Limit) != 2 || got.Signals.Kills != 3 || got.Signals.QueueKills != 1 || got.Signals.FinishedJobs != 6 || got.Signals.MinutesAtLimit != 4 || got.Signals.WaitSeconds != 100 {
		t.Fatalf("signals: %v %+v", valueOf(got.Limit), got.Signals)
	}
}

func TestAdviceWithoutHistory(t *testing.T) {
	run := func(g *Gate) string {
		var out bytes.Buffer
		if e := AdviceMain(g, []string{"--json"}, &out); e != nil {
			t.Fatal(e)
		}
		return out.String()
	}
	const none = `{"action":"keep","limit":null,"hint":"","otherAppsPressure":false,`
	g, _ := schedulerFixtureGate(t)
	if got := run(g); !strings.HasPrefix(got, none) || !strings.Contains(got, "memory size is not known") {
		t.Fatal(got)
	}
	// A store an earlier build wrote has no host history.
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	mustWrite(t, filepath.Join(g.State, "resource-status.json"), Object{"host": fixtureResourceHost()})
	if e = store.connection(true, func(c profileSQL) error {
		return profileExec(c, "DROP TABLE host_minutes;DROP TABLE run_details")
	}); e != nil {
		t.Fatal(e)
	}
	if got := run(g); !strings.HasPrefix(got, none) || !strings.Contains(got, "No queue history yet") {
		t.Fatal(got)
	}
	var out bytes.Buffer
	if e = AdviceMain(g, []string{"--apply"}, &out); e == nil {
		t.Fatal("an unknown argument was accepted")
	}
}

// Wait ignores lanes outside the limit, and a forced cancel is not a kill.
func TestControllerRecordsOnlyWhatAdviceMayCount(t *testing.T) {
	g, snapshot, controller := laneControllerFixture(t, Object{"qa": fixtureLane("qa", 1, 0, 0, false, 0)}, true)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for id, extra := range map[string]Object{"1": {"lane": "qa"}, "2": {"cancelled": true}} {
		value := strings.Repeat(id, 32)
		mustWrite(t, filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity())
		mustWrite(t, filepath.Join(g.State, "resource-runs", value+".json"), Object{"started": resourceNow() - 10, "sampledAt": resourceNow(), "boot": controller.boot, "samples": 3, "complete": true, "machine": "opaque-capacity", "peakMemoryBytes": GiB, "peakCpuCores": 1.0, "cpuSeconds": 5.0, "durationSeconds": 10.0})
		task := Object{"command": "agent-heavy execute " + value, "status": Object{"Done": Object{"end": now, "result": "Killed"}}, "created_at": now, "priority": 0}
		for key, v := range extra {
			task[key] = v
		}
		obj(snapshot["tasks"])[id] = task
	}
	writeSchedulerSnapshot(t, g, snapshot)
	if _, e := controller.Tick(); e != nil {
		t.Fatal(e)
	}
	if e := controller.store.connection(false, func(c profileSQL) error {
		row, e := profileRow(c, "SELECT COUNT(*) AS runs, COUNT(created) AS created, COUNT(code) AS codes, SUM(created IS NULL AND code=137) AS outside FROM run_details")
		if e == nil && (metric(row["runs"]) != 2 || metric(row["created"]) != 1 || metric(row["codes"]) != 1 || metric(row["outside"]) != 1) {
			e = fmt.Errorf("run details: %v", row)
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}

func TestHeldLeaseReservationIsQueueMemory(t *testing.T) {
	g, snapshot, controller := laneControllerFixture(t, Object{"qa": fixtureLane("qa", 1, 0, 1, true, 2048)}, true)
	obj(snapshot["tasks"])["1"] = Object{"kind": "lease", "lane": "qa", "label": "QA", "priority": 0, "status": Object{"Running": Object{"start": time.Now().UTC().Format(time.RFC3339Nano)}}}
	writeSchedulerSnapshot(t, g, snapshot)
	if _, e := controller.Tick(); e != nil {
		t.Fatal(e)
	}
	if e := controller.store.connection(false, func(c profileSQL) error {
		row, e := profileRow(c, "SELECT queue_memory_max AS memory FROM host_minutes")
		if e == nil && (row == nil || metric(row["memory"]) != 2*GiB) {
			e = fmt.Errorf("host minute: %v", row)
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}
