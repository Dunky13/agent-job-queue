package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

type laneClock struct{ now time.Time }

func (c *laneClock) advance(d time.Duration) { c.now = c.now.Add(d) }

func laneDaemonWith(t *testing.T, limit int, setup func(*Gate)) (*queueDaemon, *laneClock) {
	t.Helper()
	g := testGate(t)
	setup(g)
	s, err := openQueueStore(g.State, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	if _, err = s.db.Exec("UPDATE queue_settings SET parallel_limit=? WHERE id=1", limit); err != nil {
		t.Fatal(err)
	}
	d := newQueueDaemon(g, s)
	if _, err = d.resolveBoot(); err != nil {
		t.Fatal(err)
	}
	clock := &laneClock{now: time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)}
	d.now = func() time.Time { return clock.now }
	t.Cleanup(d.hooks.wait)
	return d, clock
}

func acquireTestLease(t *testing.T, d *queueDaemon, lane string, extra Object) Object {
	t.Helper()
	payload := Object{"token": token(), "lane": lane}
	if _, ok := extra["ttlSeconds"]; !ok {
		payload["ownerPid"] = os.Getpid()
	}
	for key, value := range extra {
		payload[key] = value
	}
	lease, err := d.control("lease-acquire", payload)
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

func leaseState(t *testing.T, d *queueDaemon, lease Object) Object {
	t.Helper()
	id, _ := integer(lease["id"])
	view, err := d.control("lease-status", Object{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func requireLeaseState(t *testing.T, d *queueDaemon, lease Object, state string) Object {
	t.Helper()
	view := leaseState(t, d, lease)
	if view["state"] != state {
		t.Fatalf("lease %v is %v, want %s: %v", lease["id"], view["state"], state, view)
	}
	return view
}

func heldInLane(t *testing.T, d *queueDaemon, lane string) int {
	t.Helper()
	jobs, err := d.store.unfinishedJobs()
	if err != nil {
		t.Fatal(err)
	}
	count := laneUsage(jobs)[lane]
	if count == nil {
		return 0
	}
	return count.occupied()
}

func TestLeaseOwnerIdentityRejectsReusedPID(t *testing.T) {
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	processes, err := leaseProcessSnapshot(boot)
	if err != nil {
		t.Fatal(err)
	}
	self := processes.Processes[os.Getpid()]
	owner := Object{"pid": os.Getpid(), "birth": self.Birth, "boot": boot}
	if !processes.alive(owner) {
		t.Fatal("the live owner was not recognised")
	}
	for name, changed := range map[string]Object{
		"different start time": {"pid": os.Getpid(), "birth": "Thu Jan  1 00:00:00 1970", "boot": boot},
		"different boot":       {"pid": os.Getpid(), "birth": self.Birth, "boot": "00000000-0000-0000-0000-000000000000"},
		"missing process":      {"pid": 1 << 30, "birth": self.Birth, "boot": boot},
	} {
		if processes.alive(changed) {
			t.Errorf("%s kept a lease alive", name)
		}
	}
	zombie := processes
	zombie.Processes = census.Table{os.Getpid(): {UID: self.UID, Birth: self.Birth, State: "Z"}}
	if zombie.alive(owner) {
		t.Error("a zombie owner kept a lease alive")
	}
	foreign := processes
	foreign.Processes = census.Table{os.Getpid(): {UID: self.UID + 1, Birth: self.Birth, State: "S"}}
	if foreign.alive(owner) {
		t.Error("another user's process kept a lease alive")
	}
}

func TestLaneCommandsRejectDaemonWithoutLanes(t *testing.T) {
	g := testGate(t)
	fakeQueue(t, g, testSnapshot(Object{}))
	var stdout, stderr bytes.Buffer
	if code := LaneMain(g, []string{"list", "--json"}, &stdout, &stderr); code != laneExitRefused || !strings.Contains(stdout.String(), "does not support lanes") {
		t.Fatalf("lane list on an older daemon: %d %q %q", code, stdout.String(), stderr.String())
	}
	var decoded Object
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil || decoded["schemaVersion"] != float64(1) {
		t.Fatalf("JSON error shape: %q %v", stdout.String(), err)
	}
	stdout.Reset()
	if code := PluginsMain(g, []string{"reload"}, &stdout, &stderr); code != laneExitRefused {
		t.Fatalf("plugins reload on an older daemon: %d", code)
	}
	code, err := RunInLaneOnDrain(g, []string{testTrue}, "", "qa", drainWait)
	if err != nil || code != laneExitUsage {
		t.Fatalf("run --lane on an older daemon: %d %v", code, err)
	}
	entries, _ := os.ReadDir(g.Jobs)
	if len(entries) != 0 {
		t.Fatal("a payload was written for a daemon without lanes")
	}
}

func TestLaneCommandUsageErrors(t *testing.T) {
	g := testGate(t)
	fakeQueue(t, g, Object{"tasks": Object{}, "groups": Object{"default": Object{"status": "Running", "parallel_tasks": 1}}, "lanes": Object{defaultLaneName: laneDefinition(defaultLane(1))}, "plugins": []Object{}})
	t.Setenv("AGENT_QUEUE_OWNER_PID", "")
	for _, args := range [][]string{{}, {"bogus"}, {"acquire"}, {"acquire", "qa"}, {"acquire", "qa", "--ttl", "10"}, {"acquire", "qa", "--owner-pid"}, {"acquire", "qa", "--owner-pid", "1", "--meta", "novalue"}, {"wait"}, {"wait", "x"}, {"status", "1", "--force"}, {"release", "-1"}, {"acquire", "missing", "--owner-pid", "2"}} {
		var stdout, stderr bytes.Buffer
		if code := LaneMain(g, args, &stdout, &stderr); code != laneExitUsage {
			t.Errorf("%v: exit %d, want 2 (%s%s)", args, code, stdout.String(), stderr.String())
		}
	}
	if code, err := RunInLaneOnDrain(g, []string{testTrue}, "", "missing", drainWait); err != nil || code != laneExitUsage {
		t.Fatalf("run --lane with an unknown lane: %d %v", code, err)
	}
	for _, args := range [][]string{{"run", "--lane"}, {"run", "--lane", "Bad Lane", "--", "true"}} {
		if code := Main(args); code != laneExitUsage {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	argv, label, lane, _, err := runLaneArguments([]string{"--lane", "qa", "--label=Check", "--", "sh", "--lane"}, true)
	if err != nil || lane != "qa" || label != "Check" || strings.Join(argv, " ") != "sh --lane" {
		t.Fatalf("run --lane arguments: %v %q %q %v", argv, label, lane, err)
	}
	if !commandHelp([]string{"run", "--lane", "qa", "--help"}) || commandHelp([]string{"run", "--lane", "--help", "sh"}) {
		t.Fatal("run --lane help detection")
	}
	if argv, _, _, _, err := runLaneArguments([]string{"--lane", "qa"}, false); err != nil || strings.Join(argv, " ") != "--lane qa" {
		t.Fatalf("plain run arguments changed: %v %v", argv, err)
	}
}

func TestStatusWithoutLanesReportsDefaultLaneOnly(t *testing.T) {
	g := testGate(t)
	fakeQueue(t, g, testSnapshot(Object{"3": Object{"status": Object{"Queued": Object{}}, "priority": 0, "path": g.State}}))
	data, err := StatusData(g)
	if err != nil {
		t.Fatal(err)
	}
	lanes := data.Lanes
	if len(lanes) != 1 || lanes[0].Name != defaultLaneName || lanes[0].Waiting != 1 || lanes[0].Plugin != nil || len(data.Plugins) != 0 {
		t.Fatalf("lanes for a daemon without lanes: %v %v", lanes, data.Plugins)
	}
	job := data.Jobs[0]
	if job.Lane != defaultLaneName || job.Kind != "command" || job.QueuePosition == nil || *job.QueuePosition != 1 {
		t.Fatalf("default job fields: %v", job)
	}
	if job.Lease != nil {
		t.Fatal("ordinary jobs gained a lease position")
	}
}
