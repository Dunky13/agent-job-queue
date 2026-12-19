//go:build unix

package backend

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// scopedDaemon holds finished jobs whose end times run against their IDs: job 1
// waited longest and ended last. Job 4 is still queued.
func scopedDaemon(t *testing.T) *queueDaemon {
	t.Helper()
	d, _ := laneDaemon(t, 2, nil)
	d.g.queueControl = func(op string, payload Object) (Object, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.control(op, payload)
	}
	for id, end := range map[int]string{1: "2026-10-01T10:00:03Z", 2: "2026-10-01T10:00:01Z", 3: "2026-10-01T10:00:02Z"} {
		scopedRow(t, d, id, "done", Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": end, "result": "Success"}})
	}
	scopedRow(t, d, 4, "queued", Object{"Queued": Object{"enqueued_at": "2026-10-01T10:00:00Z"}})
	return d
}

func statusListsJobsThatFinishedLast(t *testing.T, scoped bool) {
	t.Helper()
	d, _ := laneDaemon(t, 2, nil)
	d.g.queueControl = func(op string, payload Object) (Object, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if !scoped {
			payload = nil
		}
		return d.control(op, payload)
	}
	// Job 1 waited through every later job and ended after them all.
	scopedRow(t, d, 1, "done", Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": "2026-10-02T10:00:00Z", "result": "Success"}})
	total := recentDoneJobs + 10
	for id := 2; id <= total; id++ {
		end := fmt.Sprintf("2026-10-01T10:%02d:00Z", id)
		scopedRow(t, d, id, "done", Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": end, "result": "Success"}})
	}
	scopedRow(t, d, total+1, "queued", Object{"Queued": Object{"enqueued_at": "2026-10-01T10:00:00Z"}})
	status, err := StatusData(d.g)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int{}
	for _, job := range status.Jobs {
		ids = append(ids, job.ID)
	}
	want := []int{total + 1, 1}
	for id := total; len(want) < recentDoneJobs+1; id-- {
		want = append(want, id)
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("status listed %v, want %v", ids, want)
	}
}

// Before the scheduler window left out leases, 30 finished leases hid a command
// from it: the run lost its final record, or every tick read all history.
func TestSchedulerWindowIgnoresFinishedLeases(t *testing.T) {
	d, _ := laneDaemon(t, 2, nil)
	d.g.queueControl = func(op string, payload Object) (Object, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.control(op, payload)
	}
	finished := func(minute int) Object {
		return Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": fmt.Sprintf("2026-10-01T10:%02d:00Z", minute), "result": "Success"}}
	}
	scopedRow(t, d, 1, "done", finished(0))
	for id := 2; id <= recentDoneJobs+1; id++ {
		scopedTask(t, d, id, "done", Object{"kind": "lease", "status": finished(id)})
	}
	sampler, _, _, _ := resourceFixture()
	controller, err := NewController(d.g, sampler, nil)
	if err != nil {
		t.Fatal(err)
	}
	control, full := d.g.queueControl, 0
	d.g.queueControl = func(op string, payload Object) (Object, error) {
		if payload == nil {
			full++
		}
		return control(op, payload)
	}
	controller.runs[fmt.Sprintf("%032d", 1)] = Object{}
	snapshot, err := controller.queueView()
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshotIDs(t, snapshot); !reflect.DeepEqual(got, []int{1}) || full != 0 {
		t.Fatalf("window listed %v after %d full reads", got, full)
	}
	// Status counts leases, as it always has.
	if snapshot, err = d.g.RecentSnapshot(recentDoneJobs); err != nil {
		t.Fatal(err)
	}
	if got := snapshotIDs(t, snapshot); slices.Contains(got, 1) || len(got) != recentDoneJobs {
		t.Fatalf("status window listed %v", got)
	}
}

// A finished row with no end time disagrees with its phase. However old it is, the
// readers that recent scopes serve still see it instead of hiding the disagreement.
func TestRecentScopeKeepsAFinishedRowWithNoEndTime(t *testing.T) {
	for _, entry := range []struct {
		name   string
		fields Object
		fails  bool
	}{
		{"running status", Object{"status": Object{"Running": Object{"start": "2026-10-01T10:00:00Z"}}}, false},
		{"no status", Object{}, true},
	} {
		t.Run(entry.name, func(t *testing.T) {
			d, _ := laneDaemon(t, 2, nil)
			d.g.queueControl = func(op string, payload Object) (Object, error) {
				d.mu.Lock()
				defer d.mu.Unlock()
				return d.control(op, payload)
			}
			scopedTask(t, d, 1, "done", entry.fields)
			for id := 2; id <= recentDoneJobs+2; id++ {
				scopedRow(t, d, id, "done", Object{"Done": Object{"start": "2026-10-01T10:00:00Z", "end": fmt.Sprintf("2026-10-01T10:%02d:00Z", id), "result": "Success"}})
			}
			status, err := StatusData(d.g)
			if entry.fails {
				if err == nil {
					t.Fatal("status hid an unreadable row")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(status.Jobs, func(job wire.Job) bool { return job.ID == 1 }) {
				t.Fatalf("status hid job 1: %v", status.Jobs)
			}
		})
	}
}
func TestSnapshotScopeSelectsRows(t *testing.T) {
	d := scopedDaemon(t)
	for _, entry := range []struct {
		name    string
		payload Object
		want    []int
	}{
		{"unscoped reads all history", nil, []int{1, 2, 3, 4}},
		{"active leaves out finished jobs", Object{"recentDone": 0}, []int{4}},
		{"recent follows end time, not ID", Object{"recentDone": 2}, []int{1, 3, 4}},
		{"one job outside the recent window", Object{"id": 2}, []int{2}},
		{"unknown job", Object{"id": 99}, []int{}},
		{"negative job", Object{"id": -1}, []int{}},
	} {
		t.Run(entry.name, func(t *testing.T) {
			snapshot, err := d.g.QueueControl("snapshot", entry.payload)
			if err != nil {
				t.Fatal(err)
			}
			if got := snapshotIDs(t, snapshot); !reflect.DeepEqual(got, entry.want) {
				t.Fatalf("tasks %v, want %v", got, entry.want)
			}
			// Every scope keeps what callers read besides tasks.
			if defaultGroup(snapshot)["status"] == nil || obj(snapshot["lanes"])[defaultLaneName] == nil || snapshot["plugins"] == nil {
				t.Fatalf("scoped snapshot lost settings, lanes or plugins: %v", snapshot)
			}
		})
	}
}

func TestSnapshotScopeRefusesInvalidValues(t *testing.T) {
	d := scopedDaemon(t)
	for _, payload := range []Object{{"id": "one"}, {"id": 1.5}, {"recentDone": "many"}, {"recentDone": -1}} {
		if snapshot, err := d.g.QueueControl("snapshot", payload); err == nil {
			t.Fatalf("%v answered %v", payload, snapshot)
		}
	}
}

func TestQueueMutationReplyLeavesOutHistory(t *testing.T) {
	d := scopedDaemon(t)
	snapshot, err := d.g.QueueControl("cancel", Object{"id": 4})
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshotIDs(t, snapshot); !reflect.DeepEqual(got, []int{4}) {
		t.Fatalf("reply listed %v", got)
	}
	if snapshot, err = d.g.QueueControl("plugins-reload", Object{}); err != nil {
		t.Fatal(err)
	}
	if got := snapshotIDs(t, snapshot); !reflect.DeepEqual(got, []int{4}) {
		t.Fatalf("reload reply listed %v", got)
	}
}

// Every waiting run client polls Task, and a full snapshot there cost a whole core.
func TestPollingReadsOnlyWhatItNeeds(t *testing.T) {
	d := scopedDaemon(t)
	control := d.g.queueControl
	listed := []int{}
	d.g.queueControl = func(op string, payload Object) (Object, error) {
		reply, err := control(op, payload)
		listed = snapshotIDs(t, reply)
		return reply, err
	}
	if _, err := d.g.Task(2); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(listed, []int{2}) {
		t.Fatalf("Task read %v", listed)
	}
	if _, err := LeaseCapacity(d.g); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(listed, []int{4}) {
		t.Fatalf("LeaseCapacity read %v", listed)
	}
}

func TestGateTaskFindsAnyRetainedJob(t *testing.T) {
	d := scopedDaemon(t)
	task, err := d.g.Task(2)
	if err != nil {
		t.Fatal(err)
	}
	if name, _, err := TaskStatus(task); err != nil || name != "Done" {
		t.Fatalf("finished job read as %q: %v", name, err)
	}
	if task, err = d.g.Task(99); err != nil || task != nil {
		t.Fatalf("unknown job read as %v: %v", task, err)
	}
}

// A daemon that predates scopes ignores them and answers with all history.
func TestGateReadsAnUnscopedDaemon(t *testing.T) {
	d := scopedDaemon(t)
	d.g.queueControl = func(op string, _ Object) (Object, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.control(op, nil)
	}
	task, err := d.g.Task(4)
	if err != nil {
		t.Fatal(err)
	}
	if name, _, err := TaskStatus(task); err != nil || name != "Queued" {
		t.Fatalf("job read as %q: %v", name, err)
	}
	if task, err = d.g.Task(99); err != nil || task != nil {
		t.Fatalf("unknown job read as %v: %v", task, err)
	}
}

func TestStatusListsJobsThatFinishedLastEvenWithOldIDs(t *testing.T) {
	for _, scoped := range []bool{true, false} {
		t.Run(fmt.Sprintf("scoped=%v", scoped), func(t *testing.T) {
			statusListsJobsThatFinishedLast(t, scoped)
		})
	}
}
