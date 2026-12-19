package backend

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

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
