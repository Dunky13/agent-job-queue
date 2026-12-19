package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func (f *daemonFixture) writePlugin(name, manifest string) {
	f.t.Helper()
	directory := filepath.Join(pluginRoot(f.gate), name)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "plugin.json"), []byte(manifest), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *daemonFixture) reloadPlugins() Object {
	f.t.Helper()
	var stdout, stderr bytes.Buffer
	if code := PluginsMain(f.gate, []string{"reload", "--json"}, &stdout, &stderr); code != 0 {
		f.t.Fatalf("plugins reload: %d %s %s", code, stdout.String(), stderr.String())
	}
	var result Object
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		f.t.Fatal(err)
	}
	return result
}

func (f *daemonFixture) launchLane(lane string, args ...string) *queueClient {
	f.t.Helper()
	executable, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	client := &queueClient{done: make(chan error, 1)}
	client.command = exec.Command(executable, append([]string{"run", "--lane", lane, "--"}, args...)...)
	client.command.Env = f.environment
	client.command.Dir = f.root
	client.command.Stdout = &client.out
	client.command.Stderr = &client.errors
	ownTestProcess(client.command)
	if err = client.command.Start(); err != nil {
		f.t.Fatal(err)
	}
	go func() { client.done <- client.command.Wait(); close(client.done) }()
	f.clients = append(f.clients, client)
	return client
}

func (f *daemonFixture) lane(args ...string) (int, Object) {
	f.t.Helper()
	code, result, err := f.laneQuiet(args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return code, result
}

// laneQuiet is safe to call from goroutines other than the test's own.
func (f *daemonFixture) laneQuiet(args ...string) (int, Object, error) {
	var stdout, stderr bytes.Buffer
	gate := *f.gate
	code := LaneMain(&gate, append(args, "--json"), &stdout, &stderr)
	var result Object
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return code, nil, fmt.Errorf("lane %v: %d %q %q", args, code, stdout.String(), stderr.String())
	}
	return code, result, nil
}

func (f *daemonFixture) latestTask() int {
	f.t.Helper()
	latest := -1
	for _, id := range f.taskIDs() {
		latest = max(latest, id)
	}
	return latest
}

// watchLane fails the test if a lane ever reports more running jobs plus held
// leases than its concurrency.
func (f *daemonFixture) watchLane(name string) func() {
	f.t.Helper()
	stop := make(chan struct{})
	done := make(chan struct{})
	var violation atomic.Value
	// A Gate is not safe for concurrent use; the watcher polls with its own.
	gate := *f.gate
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			snapshot, err := gate.Snapshot()
			if err != nil {
				continue
			}
			lane := obj(obj(snapshot["lanes"])[name])
			running, _ := integer(lane["running"])
			held, _ := integer(lane["held"])
			concurrency, _ := integer(lane["concurrency"])
			if lane != nil && running+held > concurrency {
				violation.Store(fmt.Sprintf("lane %s had %d running and %d held with concurrency %d", name, running, held, concurrency))
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		if message, ok := violation.Load().(string); ok {
			f.t.Fatal(message)
		}
	}
}

func mustInteger(value any) int { n, _ := integer(value); return n }

func TestRealDaemonBrokenPluginsLeaveDefaultLaneWorking(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("typo", `{"schemaVersion":1,"name":"typo","lanes":[{"name":"qa","concurency":1}]}`)
	f.writePlugin("duplicate", `{"schemaVersion":1,"name":"duplicate","name":"duplicate","lanes":[{"name":"dup","concurrency":1}]}`)
	f.writePlugin("reserved", `{"schemaVersion":1,"name":"reserved","lanes":[{"name":"default","concurrency":8}]}`)
	f.writePlugin("collide-a", `{"schemaVersion":1,"name":"collide-a","lanes":[{"name":"same","concurrency":1}]}`)
	f.writePlugin("collide-b", `{"schemaVersion":1,"name":"collide-b","lanes":[{"name":"same","concurrency":2}]}`)
	f.writePlugin("writable", `{"schemaVersion":1,"name":"writable","lanes":[{"name":"open","concurrency":1}]}`)
	if err := os.Chmod(filepath.Join(pluginRoot(f.gate), "writable", "plugin.json"), 0o666); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(f.root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "plugin.json"), []byte(`{"schemaVersion":1,"name":"linked","lanes":[{"name":"linked","concurrency":1}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(pluginRoot(f.gate), "linked")); err != nil {
		t.Fatal(err)
	}
	result := f.reloadPlugins()
	plugins := list(result["plugins"])
	if len(plugins) != 7 {
		t.Fatalf("plugins: %v", plugins)
	}
	for _, raw := range plugins {
		plugin := obj(raw)
		if plugin["error"] == nil {
			t.Errorf("plugin %v loaded without an error: %v", plugin["name"], plugin)
		}
	}
	lanes := list(result["lanes"])
	if len(lanes) != 1 || obj(lanes[0])["name"] != defaultLaneName {
		t.Fatalf("a broken plugin added a lane: %v", lanes)
	}
	client := f.launch(testShell, "-c", "echo default works")
	if output := client.wait(t, 0); !strings.Contains(output, "default works") {
		t.Fatalf("default lane output: %q", output)
	}
	status, err := StatusData(f.gate)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Plugins) != 7 || len(status.Lanes) != 1 {
		t.Fatalf("status plugins and lanes: %v %v", status.Plugins, status.Lanes)
	}
	if code, _ := f.lane("acquire", "same", "--owner-pid", strconv.Itoa(os.Getpid())); code != laneExitUsage {
		t.Fatalf("acquired a disabled colliding lane: %d", code)
	}
	unknown := f.launchLane("open", "/usr/bin/true")
	unknown.wait(t, laneExitUsage)
	if !strings.Contains(unknown.errors.String(), "available lanes: default") {
		t.Fatalf("unknown lane message: %q", unknown.errors.String())
	}
}

func TestRealDaemonLeaseCLIWaitsOwnersAndStatus(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("qa-plugin", `{"schemaVersion":1,"name":"qa-plugin","lanes":[{"name":"qa","label":"QA","concurrency":1,"priority":50,"sharesLimit":false,"reservation":{"memoryMiB":4096,"cpuPercent":100}}]}`)
	f.reloadPlugins()
	owners := []*exec.Cmd{}
	for range 2 {
		owner := exec.Command("/bin/sleep", "60")
		if err := owner.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = owner.Process.Kill(); _ = owner.Wait() })
		owners = append(owners, owner)
	}
	firstOwner, secondOwner := strconv.Itoa(owners[0].Process.Pid), strconv.Itoa(owners[1].Process.Pid)
	code, first := f.lane("acquire", "qa", "--owner-pid", firstOwner, "--label", "QA session", "--meta", "ticket=WM-123", "--meta", "worktree=/tmp/example")
	if code != 0 || first["state"] != "held" || first["schemaVersion"] != float64(1) {
		t.Fatalf("first acquire: %d %v", code, first)
	}
	code, second := f.lane("acquire", "qa", "--owner-pid", secondOwner, "--timeout", "0")
	if code != laneExitTimedOut || second["state"] != "queued" || second["id"] == nil {
		t.Fatalf("bounded acquire: %d %v", code, second)
	}
	secondID := strconv.Itoa(mustInteger(second["id"]))
	code, third := f.lane("acquire", "qa", "--owner-pid", secondOwner, "--no-wait")
	if code != 0 || third["state"] != "queued" || third["position"] != float64(2) {
		t.Fatalf("no-wait acquire: %d %v", code, third)
	}
	for range 2 {
		if code, waited := f.lane("wait", secondID, "--timeout", "1"); code != laneExitTimedOut || waited["position"] != float64(1) {
			t.Fatalf("bounded wait lost its position: %d %v", code, waited)
		}
	}
	status, err := StatusData(f.gate)
	if err != nil {
		t.Fatal(err)
	}
	var held *wire.Job
	for index, job := range status.Jobs {
		if job.ID == mustInteger(first["id"]) {
			held = &status.Jobs[index]
		}
	}
	if held == nil || held.Kind != "lease" || held.Lane != "qa" || held.State != "held" || held.Title != "QA session" || held.LogPath != "" || held.ExitCode != nil || held.OwnerAlive == nil || !*held.OwnerAlive || held.Meta["ticket"] != "WM-123" || !held.CanCancel || held.CanStart {
		t.Fatalf("held lease in status: %v", held)
	}
	queue := status.Queue
	if queue.Running != 1 || queue.Waiting != 2 {
		t.Fatalf("queue summary: %v", queue)
	}
	qa := status.Lanes[0]
	if qa.Name != "qa" || qa.Held != 1 || qa.Waiting != 2 || qa.Plugin == nil || *qa.Plugin != "qa-plugin" || qa.SharesLimit {
		t.Fatalf("lane summary: %v", qa)
	}
	if code, refused := f.lane("release", secondID); code != laneExitRefused || !strings.Contains(text(refused["error"]), "--force") {
		t.Fatalf("release without owner: %d %v", code, refused)
	}
	if err := owners[0].Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = owners[0].Wait()
	if code, granted := f.lane("wait", secondID, "--timeout", "15"); code != 0 || granted["state"] != "held" {
		t.Fatalf("lease after the holder exited: %d %v", code, granted)
	}
	firstID := strconv.Itoa(mustInteger(first["id"]))
	if code, gone := f.lane("status", firstID); code != 0 || gone["state"] != "expired" || gone["reason"] != "owner-exited" || gone["ownerAlive"] != false {
		t.Fatalf("lease of an exited owner: %d %v", code, gone)
	}
	if code, gone := f.lane("wait", firstID, "--timeout", "1"); code != laneExitRefused || gone["state"] != "expired" {
		t.Fatalf("wait on an expired lease: %d %v", code, gone)
	}
	if code, renewed := f.lane("renew", secondID); code != 0 || renewed["state"] != "held" {
		t.Fatalf("renew without a TTL: %d %v", code, renewed)
	}
	if code, released := f.lane("release", secondID, "--owner-pid", secondOwner); code != 0 || released["state"] != "released" {
		t.Fatalf("owner release: %d %v", code, released)
	}
	thirdID := strconv.Itoa(mustInteger(third["id"]))
	if code, _ := f.lane("wait", thirdID, "--timeout", "10"); code != 0 {
		t.Fatalf("third lease was not granted: %d", code)
	}
	if code, forced := f.lane("release", thirdID, "--force"); code != 0 || forced["state"] != "released" {
		t.Fatalf("forced release: %d %v", code, forced)
	}
	if code, lanes := f.lane("list"); code != 0 || len(list(lanes["lanes"])) != 2 {
		t.Fatalf("lane list: %d %v", code, lanes)
	}
}
