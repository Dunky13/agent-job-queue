package backend

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func scopedRow(t *testing.T, d *queueDaemon, id int, phase string, status Object) {
	t.Helper()
	scopedTask(t, d, id, phase, Object{"status": status})
}

func scopedTask(t *testing.T, d *queueDaemon, id int, phase string, fields Object) {
	t.Helper()
	value := fmt.Sprintf("%032d", id)
	fields["label"], fields["token"], fields["created_at"], fields["priority"] = "scoped", value, "2026-10-01T10:00:00Z", 0
	task, err := queueJSON(fields)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.store.db.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(?,?,?,?)", id, value, task, phase); err != nil {
		t.Fatal(err)
	}
}

func snapshotIDs(t *testing.T, snapshot Object) []int {
	t.Helper()
	ids := []int{}
	for key := range obj(snapshot["tasks"]) {
		id, err := strconv.Atoi(key)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func TestControllerReadsHistoryOnlyForARunOutsideTheWindow(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	sampler, _, _, _ := resourceFixture()
	controller, err := NewController(g, sampler, nil)
	if err != nil {
		t.Fatal(err)
	}
	recent, old := strings.Repeat("a", 32), strings.Repeat("b", 32)
	done := Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": "2026-10-01T10:00:01Z", "result": "Success"}}
	settings := Object{"default": Object{"parallel_tasks": 2, "status": "Running"}}
	full := 0
	g.queueControl = func(operation string, payload Object) (Object, error) {
		tasks := Object{"1": Object{"token": recent, "status": done}}
		if payload["recentDone"] == nil {
			full++
			tasks["2"] = Object{"token": old, "status": done}
		}
		return Object{"tasks": tasks, "groups": settings}, nil
	}
	controller.runs[recent] = Object{}
	snapshot, err := controller.queueView()
	if err != nil {
		t.Fatal(err)
	}
	if full != 0 || len(obj(snapshot["tasks"])) != 1 {
		t.Fatalf("a run inside the window read history: %d reads, %v", full, snapshot)
	}
	controller.runs[old] = Object{}
	if snapshot, err = controller.queueView(); err != nil {
		t.Fatal(err)
	}
	if full != 1 || obj(snapshot["tasks"])["2"] == nil {
		t.Fatalf("a run outside the window was not found: %d reads, %v", full, snapshot)
	}
	// A finalized run owes nothing, so leaving the window costs no history read.
	controller.finalized[old] = true
	if _, err = controller.queueView(); err != nil {
		t.Fatal(err)
	}
	if full != 1 {
		t.Fatalf("a finalized run read history: %d reads", full)
	}
}

// One tick owes a run outside the window its final record. No later tick reads
// history for it.
func TestTickRecordsARunOutsideTheWindowOnce(t *testing.T) {
	g, snapshot := schedulerFixtureGate(t)
	sampled, waiting := strings.Repeat("1", 32), strings.Repeat("2", 32)
	for _, value := range []string{sampled, waiting} {
		if err := WritePrivate(filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity()); err != nil {
			t.Fatal(err)
		}
	}
	finished := time.Now().UTC().Add(-time.Second)
	done := func(at time.Time) Object {
		end := at.Format(time.RFC3339Nano)
		return Object{"Done": Object{"start": end, "end": end, "result": "Success"}}
	}
	created := finished.Format(time.RFC3339Nano)
	tasks := obj(snapshot["tasks"])
	tasks["1"] = Object{"command": "agent-heavy execute " + sampled, "status": done(finished), "created_at": created, "priority": 0}
	tasks["2"] = Object{"command": "agent-heavy execute " + waiting, "status": Object{"Stashed": Object{}}, "created_at": created, "priority": 0}
	// These commands finished after the sampled run and fill the window.
	for id := 3; id < 3+recentDoneJobs; id++ {
		tasks[strconv.Itoa(id)] = Object{"command": "agent-heavy execute " + fmt.Sprintf("%032d", id), "status": done(finished.Add(time.Duration(id) * time.Millisecond)), "created_at": created, "priority": 0}
	}
	writeSchedulerSnapshot(t, g, snapshot)
	control, full := g.queueControl, 0
	g.queueControl = func(operation string, payload Object) (Object, error) {
		reply, err := control(operation, payload)
		if operation == "snapshot" && err == nil {
			if payload["recentDone"] == nil {
				full++
			} else {
				delete(obj(reply["tasks"]), "1")
			}
		}
		return reply, err
	}
	s, b, now, _ := resourceFixture()
	s.wallClock = resourceNow
	epoch := time.Now()
	s.clock = func() float64 { return time.Since(epoch).Seconds() }
	mustHost(t, s)
	*now += 2
	b.raw["cpuTicks"] = []any{110, 100, 290, 100}
	controller, err := NewController(g, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	at := float64(finished.UnixNano()) / 1e9
	controller.runs[sampled] = Object{"started": at - 10, "sampledAt": at, "peakMemoryBytes": 32 * GiB, "peakCpuCores": 2.0, "cpuSeconds": 20.0, "durationSeconds": 10.0, "samples": 3, "complete": true, "boot": controller.boot, "machine": "opaque-capacity"}
	state, err := controller.Tick()
	if err != nil {
		t.Fatal(err)
	}
	// The waiting job shares the workload, so its prediction shows the run was recorded.
	if memory := metric(obj(obj(obj(state["jobs"])[waiting])["prediction"])["memoryBytes"]); full != 1 || memory < 32*GiB {
		t.Fatalf("first tick: %d full reads, predicted %v bytes", full, memory)
	}
	if controller.runs[sampled] != nil {
		t.Fatalf("first tick kept the run: %v", controller.runs[sampled])
	}
	*now += 2
	b.raw["cpuTicks"] = []any{120, 100, 480, 100}
	if _, err = controller.Tick(); err != nil {
		t.Fatal(err)
	}
	if full != 1 {
		t.Fatalf("second tick read history: %d full reads", full)
	}
}

func TestRecentScopesReadIndexesInsteadOfHistory(t *testing.T) {
	_, s := edgeQueueStore(t)
	for _, filter := range []string{queueRecentJobs, queueRecentCommands} {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN SELECT "+queueColumns+" FROM queue_jobs"+filter+" ORDER BY id", 1)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		plan := []string{}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err = rows.Close(); err != nil {
			t.Fatal(err)
		}
		text := strings.Join(plan, "\n")
		// A bare table scan would parse the JSON of every finished job.
		if slices.Contains(plan, "SCAN queue_jobs") || strings.Count(text, "queue_jobs_ended") != 2 || strings.Contains(text, "TEMP B-TREE FOR ORDER BY") {
			t.Fatalf("plan for %q:\n%s", filter, text)
		}
	}
}

// An older daemon's store stays at version 2, so the index arrives beside it.
func TestDaemonAddsTheEndTimeIndexToAnExistingStore(t *testing.T) {
	g, s := edgeQueueStore(t)
	insert := func(s *queueStore, id int, task string) {
		t.Helper()
		if _, err := s.db.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(?,?,?,'done')", id, fmt.Sprintf("%032d", id), task); err != nil {
			t.Fatal(err)
		}
	}
	indexes := func(s *queueStore) (count int) {
		t.Helper()
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='queue_jobs_ended'").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if _, err := s.db.Exec("DROP INDEX queue_jobs_ended"); err != nil {
		t.Fatal(err)
	}
	insert(s, 1, "not JSON")
	s.close()
	for _, create := range []bool{false, true} {
		reopened, err := openQueueStore(g.State, create)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.close()
		if got := indexes(reopened); (got == 1) != create {
			t.Fatalf("create=%v left %d end time indexes", create, got)
		}
		s = reopened
	}
	// A worker of an older build writes with no knowledge of the index, and a
	// damaged row still reaches the reader that refuses it.
	insert(s, 2, `{"status":{"Done":{"end":"2026-10-01T10:00:00Z"}}}`)
	insert(s, 3, "not JSON either")
	if _, err := s.readJobs(queueRecentJobs, 1); err == nil {
		t.Fatal("a damaged finished row was left out of the recent scope")
	}
}

func TestDaemonRebuildsAnOutdatedEndTimeIndex(t *testing.T) {
	g, s := edgeQueueStore(t)
	if _, err := s.db.Exec("DROP INDEX queue_jobs_ended; CREATE INDEX queue_jobs_ended ON queue_jobs(id) WHERE phase='done'"); err != nil {
		t.Fatal(err)
	}
	s.close()
	reopened, err := openQueueStore(g.State, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	var index string
	if err = reopened.db.QueryRow("SELECT sql FROM sqlite_schema WHERE name='queue_jobs_ended'").Scan(&index); err != nil || index != queueEndedIndex {
		t.Fatalf("index %q: %v", index, err)
	}
}

func TestDaemonStartsWithoutTheEndTimeIndex(t *testing.T) {
	g, s := edgeQueueStore(t)
	// A table holding the name makes the build fail.
	if _, err := s.db.Exec("DROP INDEX queue_jobs_ended; CREATE TABLE queue_jobs_ended(id)"); err != nil {
		t.Fatal(err)
	}
	s.close()
	logged := captureStderr(t)
	reopened, err := openQueueStore(g.State, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	if _, err = reopened.snapshotOf(queueRecentJobs, 1); err != nil {
		t.Fatal(err)
	}
	waitForText(t, logged, "Finished-job index was not built")
}
