package backend

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func moveFixture(t *testing.T) (*queueDaemon, []Object, Object) {
	t.Helper()
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`, `{"name":"other","concurrency":1}`)})
	leases := []Object{}
	for range 5 { // leases[0] is held, leases[1:] wait in qa
		leases = append(leases, acquireTestLease(t, d, "qa", nil))
	}
	acquireTestLease(t, d, "other", nil) // holds the other lane
	return d, leases, acquireTestLease(t, d, "other", nil)
}

func moveOp(t *testing.T, d *queueDaemon, id, target Object, position string) error {
	t.Helper()
	a, _ := integer(id["id"])
	b, _ := integer(target["id"])
	_, err := d.control("move", Object{"id": a, "target": b, "position": position})
	return err
}

func waitingOrder(t *testing.T, d *queueDaemon, leases []Object) []int {
	t.Helper()
	order := make([]int, len(leases))
	for _, lease := range leases {
		view := leaseState(t, d, lease)
		position, _ := integer(view["position"])
		id, _ := integer(lease["id"])
		if position > 0 {
			order[position-1] = id
		}
	}
	return order
}

func TestMoveBeforeAndAfterKeepsOtherOrder(t *testing.T) {
	d, l, _ := moveFixture(t)
	w := l[1:] // waiting: w0 w1 w2 w3
	id := func(o Object) int { v, _ := integer(o["id"]); return v }
	if err := moveOp(t, d, w[3], w[1], "before"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[0]) || got[1] != id(w[3]) || got[2] != id(w[1]) || got[3] != id(w[2]) {
		t.Fatalf("before: %v", got)
	}
	if err := moveOp(t, d, w[0], w[2], "after"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[3]) || got[1] != id(w[1]) || got[2] != id(w[2]) || got[3] != id(w[0]) {
		t.Fatalf("after: %v", got)
	}
	if err := moveOp(t, d, w[1], w[3], "before"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[1]) || got[1] != id(w[3]) || got[2] != id(w[2]) || got[3] != id(w[0]) {
		t.Fatalf("to front: %v", got)
	}
	requireLeaseState(t, d, l[0], "held")
}

func TestMoveRefusals(t *testing.T) {
	d, l, other := moveFixture(t)
	held, waiting := l[0], l[1]
	for name, c := range map[string]struct {
		id, target Object
		want       string
	}{
		"self":         {waiting, waiting, "itself"},
		"cross lane":   {waiting, other, "different lane"},
		"held target":  {waiting, held, "move target"},
		"held subject": {held, waiting, "reordered"},
	} {
		if err := moveOp(t, d, c.id, c.target, "before"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	id, _ := integer(waiting["id"])
	if _, err := d.control("move", Object{"id": id, "target": 99999, "position": "after"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("unknown target: %v", err)
	}
	if _, err := d.control("move", Object{"id": 99999, "target": id, "position": "after"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Error("unknown id accepted")
	}
	if _, err := d.control("move", Object{"id": id, "target": id + 1, "position": "beside"}); err == nil {
		t.Error("bad position accepted")
	}
	if got := waitingOrder(t, d, l[1:]); got[0] != id {
		t.Fatalf("refusals changed the order: %v", got)
	}
}

func TestMoveAtPriorityLimits(t *testing.T) {
	d, l, _ := moveFixture(t)
	w := l[1:]
	prio := func(o Object, p int) {
		id, _ := integer(o["id"])
		if _, err := d.control("priority", Object{"id": id, "priority": p}); err != nil {
			t.Fatal(err)
		}
	}
	prio(w[0], math.MaxInt32)
	prio(w[1], math.MaxInt32)
	prio(w[2], math.MinInt32)
	prio(w[3], math.MinInt32)
	// No gap above the front pair, so the lane is renumbered within bounds.
	if err := moveOp(t, d, w[3], w[0], "before"); err != nil {
		t.Fatal(err)
	}
	id := func(o Object) int { v, _ := integer(o["id"]); return v }
	if got := waitingOrder(t, d, w); got[0] != id(w[3]) || got[1] != id(w[0]) || got[2] != id(w[1]) || got[3] != id(w[2]) {
		t.Fatalf("limit move: %v", got)
	}
	if err := moveOp(t, d, w[3], w[2], "after"); err != nil {
		t.Fatal(err)
	}
	if got := waitingOrder(t, d, w); got[0] != id(w[0]) || got[3] != id(w[3]) {
		t.Fatalf("move to back: %v", got)
	}
	jobs, _ := d.store.jobs()
	for _, j := range jobs {
		if p, _ := integer(j.task["priority"]); ValidatePriority(p) != nil {
			t.Fatalf("invalid priority %d", p)
		}
	}
}

func TestMoveDoesNotTouchOtherLane(t *testing.T) {
	d, l, other := moveFixture(t)
	otherID, _ := integer(other["id"])
	before, _ := d.store.job(otherID)
	if err := moveOp(t, d, l[4], l[1], "before"); err != nil {
		t.Fatal(err)
	}
	after, _ := d.store.job(otherID)
	if before.task["priority"] != after.task["priority"] {
		t.Fatal("move changed another lane")
	}
}

func TestMoveCommandLineValidation(t *testing.T) {
	testGate(t)
	for _, args := range [][]string{{"move", "1"}, {"move", "1", "--near", "2"}, {"move", "x", "--before", "2"}, {"move", "1", "--before", "-2"}} {
		if code := Main(args); code != exitUsage {
			t.Errorf("%v exited %d, want %d", args, code, exitUsage)
		}
	}
}

// help must answer without a daemon: Overwatch probes for it.
func TestMoveHelpNeedsNoDaemon(t *testing.T) {
	testGate(t)
	for _, args := range [][]string{{"move", "--help"}, {"move", "-h"}, {"move", "1", "--before", "2", "--help"}} {
		if code := Main(args); code != 0 {
			t.Errorf("%v exited %d, want 0", args, code)
		}
	}
	if !strings.Contains(usage, "move JOB_ID --before|--after TARGET_ID") {
		t.Error("usage does not describe move")
	}
}

// moveTestCommand inserts a command row directly, in the given lane and phase.
func moveTestCommand(t *testing.T, d *queueDaemon, id int, lane string, priority int, status string) {
	t.Helper()
	value := strings.Repeat(string(rune('a'+id%26)), 31) + string(rune('a'+id/26))
	task := Object{"token": value, "priority": priority, "created_at": queueNow(), "status": Object{status: Object{}}, "logPath": filepath.Join(d.g.State, "logs", strconv.Itoa(id)+".log")}
	if lane != "" {
		task["lane"] = lane
	}
	phase := "queued"
	if status == "Running" {
		phase = "running"
	}
	data, err := queueJSON(task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.store.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase) VALUES(?,?,?,'',?)", id, value, data, phase); err != nil {
		t.Fatal(err)
	}
}

func moveTestPriorities(t *testing.T, d *queueDaemon) map[int]int {
	t.Helper()
	jobs, err := d.store.jobs()
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]int{}
	for _, j := range jobs {
		out[j.id], _ = integer(j.task["priority"])
	}
	return out
}

func moveTestOp(t *testing.T, d *queueDaemon, id, target int, position string) error {
	t.Helper()
	_, err := d.control("move", Object{"id": id, "target": target, "position": position})
	return err
}

func sameMap(a, b map[int]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestMoveCommandsInDefaultLaneShiftOnlyWhatMustChange(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	// e(1) a(0) b(0) c(0) in the default lane, plus a stashed item and another lane.
	moveTestCommand(t, d, 1, "", 1, "Queued")
	moveTestCommand(t, d, 2, "", 0, "Queued")
	moveTestCommand(t, d, 3, "", 0, "Stashed")
	moveTestCommand(t, d, 4, "", 0, "Queued")
	moveTestCommand(t, d, 5, "elsewhere", 0, "Queued")
	moveTestCommand(t, d, 6, "elsewhere", 7, "Queued")
	if err := moveTestOp(t, d, 4, 3, "before"); err != nil {
		t.Fatal(err)
	}
	want := map[int]int{1: 1, 2: 0, 3: -1, 4: 0, 5: 0, 6: 7}
	if got := moveTestPriorities(t, d); !sameMap(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// Moving a stashed item to the front writes only that item.
	if err := moveTestOp(t, d, 3, 1, "before"); err != nil {
		t.Fatal(err)
	}
	want = map[int]int{1: 1, 2: 0, 3: 2, 4: 0, 5: 0, 6: 7}
	if got := moveTestPriorities(t, d); !sameMap(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMoveStrictGapAvoidsTies(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", 10, "Queued")
	moveTestCommand(t, d, 2, "", 0, "Queued")
	moveTestCommand(t, d, 3, "", 5, "Queued")
	if err := moveTestOp(t, d, 3, 2, "before"); err != nil {
		t.Fatal(err)
	}
	if got := moveTestPriorities(t, d); got[3] != 5 || got[1] != 10 || got[2] != 0 {
		t.Fatalf("an item with a strict gap changed needlessly: %v", got)
	}
	moveTestCommand(t, d, 4, "", 100, "Queued")
	if err := moveTestOp(t, d, 4, 1, "after"); err != nil {
		t.Fatal(err)
	}
	if got := moveTestPriorities(t, d); got[4] >= 10 || got[4] <= 5 {
		t.Fatalf("expected a priority strictly between neighbours: %v", got)
	}
}

func TestMoveRenumbersBothDirectionsAndLimits(t *testing.T) {
	// Bottom limit: the follower cannot shift down, so the leader shifts up.
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", math.MinInt32, "Queued")
	moveTestCommand(t, d, 2, "", math.MinInt32, "Queued")
	moveTestCommand(t, d, 3, "", math.MinInt32, "Queued")
	moveTestCommand(t, d, 9, "elsewhere", math.MinInt32, "Queued")
	if err := moveTestOp(t, d, 3, 2, "before"); err != nil {
		t.Fatal(err)
	}
	if got := moveTestPriorities(t, d); got[9] != math.MinInt32 || got[2] != math.MinInt32 {
		t.Fatalf("an untouched item or another lane changed: %v", got)
	}
	// 2 cannot shift below the floor, so 1 and 3 go up instead.
	order := func(d *queueDaemon, ids ...int) {
		t.Helper()
		p := moveTestPriorities(t, d)
		for i := 1; i < len(ids); i++ {
			a, b := ids[i-1], ids[i]
			if p[a] < p[b] || p[a] == p[b] && a > b {
				t.Fatalf("order %v violated: %v", ids, p)
			}
		}
	}
	order(d, 1, 3, 2)
	// Top limit: moving 4 to the very front of items stuck at the ceiling.
	moveTestCommand(t, d, 4, "", 0, "Queued")
	moveTestCommand(t, d, 5, "", math.MaxInt32, "Queued")
	moveTestCommand(t, d, 6, "", math.MaxInt32, "Queued")
	if err := moveTestOp(t, d, 4, 6, "before"); err != nil {
		t.Fatal(err)
	}
	order(d, 5, 4, 6)
	for _, v := range moveTestPriorities(t, d) {
		if ValidatePriority(v) != nil {
			t.Fatalf("invalid priority %d", v)
		}
	}
	if got := moveTestPriorities(t, d); got[9] != math.MinInt32 {
		t.Fatalf("another lane changed: %v", got)
	}
}

func TestMoveMixedLaneAndRunningRefusals(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	held := acquireTestLease(t, d, "qa", nil)
	lease := acquireTestLease(t, d, "qa", nil)
	moveTestCommand(t, d, 50, "qa", 0, "Queued")
	moveTestCommand(t, d, 51, "qa", 0, "Running")
	moveTestCommand(t, d, 52, "", 0, "Running")
	moveTestCommand(t, d, 53, "", 0, "Queued")
	leaseID, _ := integer(lease["id"])
	heldID, _ := integer(held["id"])
	if err := moveTestOp(t, d, 50, leaseID, "before"); err != nil {
		t.Fatal(err)
	}
	if view := requireLeaseState(t, d, lease, "queued"); view["position"] != 2 {
		t.Fatalf("a command moved before a lease in a mixed lane: %v", view)
	}
	before := moveTestPriorities(t, d)
	for _, c := range [][2]int{{51, 50}, {50, 51}, {52, 53}, {53, 52}, {heldID, 50}} {
		if err := moveTestOp(t, d, c[0], c[1], "after"); err == nil {
			t.Errorf("move %v accepted", c)
		}
	}
	if got := moveTestPriorities(t, d); !sameMap(got, before) {
		t.Fatalf("a refusal changed priorities: %v -> %v", before, got)
	}
}

func TestMoveInvalidStoredPriorityFailsFast(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", 0, "Queued")
	moveTestCommand(t, d, 2, "", 0, "Queued")
	if _, err := d.store.db.Exec(`UPDATE queue_jobs SET task=json_set(task,'$.priority','x') WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := moveTestOp(t, d, 2, 1, "before"); err == nil || !strings.Contains(err.Error(), "invalid priority") {
		t.Fatalf("move: %v", err)
	}
	if _, err := d.control("next", Object{"id": 2}); err == nil || !strings.Contains(err.Error(), "invalid priority") {
		t.Fatalf("next: %v", err)
	}
}

func TestSaveTasksRollsBackEveryRow(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", 0, "Queued")
	moveTestCommand(t, d, 2, "", 0, "Queued")
	a, _ := d.store.job(1)
	b, _ := d.store.job(2)
	a.task["priority"] = 5
	b.task["priority"] = 6
	b.token = "stale" // the second guarded UPDATE misses
	if err := d.store.saveTasks([]queueJob{a, b}); !errors.Is(err, errQueueChanged) {
		t.Fatalf("got %v, want errQueueChanged", err)
	}
	if got := moveTestPriorities(t, d); got[1] != 0 || got[2] != 0 {
		t.Fatalf("a failed batch left a partial order: %v", got)
	}
}

func TestNextAndLastAreNoOpsAtTheEndsAndSurviveTheCeiling(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", 0, "Queued")
	moveTestCommand(t, d, 2, "", 0, "Queued")
	moveTestCommand(t, d, 3, "", 0, "Queued")
	moveTestCommand(t, d, 9, "elsewhere", 0, "Queued")
	want := map[int]int{1: 0, 2: 0, 3: 0, 9: 0}
	for _, c := range []struct {
		op string
		id int
	}{{"next", 1}, {"last", 3}, {"next", 1}, {"last", 3}} {
		result, err := d.control(c.op, Object{"id": c.id})
		if err != nil || mustInteger(result["priority"]) != 0 {
			t.Fatalf("%s %d: %v %v", c.op, c.id, result, err)
		}
		if got := moveTestPriorities(t, d); !sameMap(got, want) {
			t.Fatalf("%s %d changed priorities: %v", c.op, c.id, got)
		}
	}
	// Re-applying an order does not creep.
	for range 3 {
		if _, err := d.control("next", Object{"id": 3}); err != nil {
			t.Fatal(err)
		}
	}
	if got := moveTestPriorities(t, d); got[3] != 1 || got[1] != 0 || got[2] != 0 || got[9] != 0 {
		t.Fatalf("next crept or touched others: %v", got)
	}
	// A waiting item at the ceiling must not block next on another item.
	if _, err := d.control("priority", Object{"id": 1, "priority": math.MaxInt32}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.control("next", Object{"id": 2}); err != nil {
		t.Fatalf("next beside a job at the ceiling: %v", err)
	}
	got := moveTestPriorities(t, d)
	if got[2] != math.MaxInt32 || got[1] != math.MaxInt32-1 || got[3] != 1 || got[9] != 0 {
		t.Fatalf("ceiling shift touched more than the head: %v", got)
	}
}

func TestNextAndLastMoveSeveralJobsAtOnce(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	for _, id := range []int{1, 2, 3, 4} {
		moveTestCommand(t, d, id, "", 0, "Queued")
	}
	moveTestCommand(t, d, 8, "elsewhere", 0, "Queued")
	moveTestCommand(t, d, 9, "elsewhere", 0, "Stashed")
	if _, err := d.control("next", Object{"ids": []any{4, 9, 3}}); err != nil {
		t.Fatal(err)
	}
	// Each lane's jobs lead their own lane, in the order they had.
	order := func(lane string) []int {
		t.Helper()
		waiting, _, err := d.laneWaiting(lane)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]int, len(waiting))
		for index, job := range waiting {
			ids[index] = job.id
		}
		return ids
	}
	if got, other := order(defaultLaneName), order("elsewhere"); !slices.Equal(got, []int{3, 4, 1, 2}) || !slices.Equal(other, []int{9, 8}) {
		t.Fatalf("next: %v %v", got, other)
	}
	if _, err := d.control("last", Object{"ids": []any{3, 1}}); err != nil {
		t.Fatal(err)
	}
	if got := order(defaultLaneName); !slices.Equal(got, []int{4, 2, 3, 1}) {
		t.Fatalf("last: %v", got)
	}
	// One job that cannot move refuses the whole list.
	moveTestCommand(t, d, 10, "", 0, "Running")
	want := moveTestPriorities(t, d)
	for name, ids := range map[string]any{"running": []any{1, 10}, "unknown": []any{1, 77}, "empty": []any{}, "not a list": 1, "negative": []any{1, -1}} {
		if _, err := d.control("next", Object{"ids": ids}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got := moveTestPriorities(t, d); !sameMap(got, want) {
			t.Errorf("%s: a refused move changed priorities: %v", name, got)
		}
	}
}

func TestMoveKeepsValueWhenOrderAlreadyHolds(t *testing.T) {
	d, _ := laneDaemon(t, 8, nil)
	moveTestCommand(t, d, 1, "", 5, "Queued")
	moveTestCommand(t, d, 2, "", 5, "Queued")
	moveTestCommand(t, d, 3, "", 0, "Queued")
	before := moveTestPriorities(t, d)
	// 2 already sits right after 1 (tie, higher ID): nothing is written.
	if err := moveTestOp(t, d, 2, 1, "after"); err != nil {
		t.Fatal(err)
	}
	if got := moveTestPriorities(t, d); !sameMap(got, before) {
		t.Fatalf("a satisfied move wrote: %v", got)
	}
}

func TestMoveRefusalExitsWith125ThroughTheCLI(t *testing.T) {
	f := daemonAcceptance(t)
	f.launch(testShell, "-c", "touch ready; while [ ! -f release ]; do sleep .05; done")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "ready")); return err == nil })
	f.launch(testShell, "-c", "true")
	f.waitJobs(2)
	f.launch(testShell, "-c", "true")
	f.waitJobs(3)
	ids := f.taskIDs()
	slices.Sort(ids)
	running, a, b := ids[0], ids[1], ids[2]
	f.cli("move", strconv.Itoa(b), "--before", strconv.Itoa(a)).wait(t, 0)
	f.cli("move", strconv.Itoa(b), "--before", strconv.Itoa(running)).wait(t, 125)
	f.cli("move", strconv.Itoa(b), "--before", strconv.Itoa(b)).wait(t, 125)
	os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600)
}

func TestMoveHintsWhenTheDaemonPredatesIt(t *testing.T) {
	g := testGate(t)
	g.queueControl = func(string, Object) (Object, error) { return nil, errors.New("Unknown queue operation") }
	code, err := dispatch(g, []string{"move", "1", "--before", "2"})
	if err == nil || !strings.Contains(err.Error(), "restart the queue") {
		t.Fatalf("%d %v", code, err)
	}
}

// Pause and Resume of one job go to the daemon as its own operations, and a shell reading --json gets Go's sentence.
func TestPauseAndResumeJobAskTheDaemonForTheirOperation(t *testing.T) {
	g := testGate(t)
	var asked []string
	g.queueControl = func(operation string, payload Object) (Object, error) {
		asked = append(asked, fmt.Sprintf("%s %v", operation, payload["id"]))
		return Object{}, nil
	}
	for _, command := range []string{"pause-job", "resume-job"} {
		if code, err := dispatch(g, []string{command, "7", "--json"}); err != nil || code != 0 {
			t.Fatalf("%s: %d %v", command, code, err)
		}
	}
	if !slices.Equal(asked, []string{"pause-job 7", "resume-job 7"}) {
		t.Fatalf("the daemon was asked %v", asked)
	}
	g.queueControl = func(string, Object) (Object, error) {
		return nil, errors.New("Only active jobs can be paused or resumed")
	}
	if _, err := dispatch(g, []string{"pause-job", "7"}); err == nil || !strings.Contains(err.Error(), "Only active jobs") {
		t.Fatalf("a refusal did not reach the caller: %v", err)
	}
}
