//go:build unix

package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRealDaemonLaneConcurrencyUnderConcurrentAcquireRunAndStartNow(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("qa-plugin", `{"schemaVersion":1,"name":"qa-plugin","lanes":[{"name":"qa","label":"QA","concurrency":1,"priority":50,"sharesLimit":false}]}`)
	f.reloadPlugins()
	stopWatching := f.watchLane("qa")
	exclusive := filepath.Join(f.root, "qa-exclusive")
	holder := f.launch(testShell, "-c", "echo started > default-started; while [ ! -f release-default ]; do sleep 0.1; done")
	fixtureUntil(t, 8*time.Second, func() bool { return acceptanceFileExists(filepath.Join(f.root, "default-started")) })
	// A lane outside the global limit runs beside the default job at limit 1.
	script := fmt.Sprintf("mkdir %q || exit 99; echo $$ > \"$1\"; while [ ! -f \"$2\" ]; do sleep 0.05; done; rmdir %q", exclusive, exclusive)
	first := f.launchLane("qa", testShell, "-c", script, "lane", "first-started", "release-first")
	fixtureUntil(t, 8*time.Second, func() bool { return acceptanceFileExists(filepath.Join(f.root, "first-started")) })
	second := f.launchLane("qa", testShell, "-c", script, "lane", "second-started", "release-second")
	f.waitJobs(3)
	secondID := f.latestTask()
	if err := StartJob(f.gate, secondID); !errors.Is(err, errQueueLaneFull) {
		t.Fatalf("Start now exceeded the lane's concurrency: %v", err)
	}
	// Agents acquire leases concurrently while commands queue in the same lane.
	var wg sync.WaitGroup
	failures := make(chan string, 8)
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, lease, err := f.laneQuiet("acquire", "qa", "--owner-pid", strconv.Itoa(os.Getpid()), "--label", fmt.Sprintf("agent %d", i), "--timeout", "40")
			if err != nil || code != 0 {
				failures <- fmt.Sprintf("acquire %d: %d %v %v", i, code, lease, err)
				return
			}
			if err := os.Mkdir(exclusive, 0o700); err != nil {
				failures <- fmt.Sprintf("lease %v overlapped other lane work", lease["id"])
			} else {
				time.Sleep(150 * time.Millisecond)
				_ = os.Remove(exclusive)
			}
			if code, result, err := f.laneQuiet("release", strconv.Itoa(mustInteger(lease["id"])), "--owner-pid", strconv.Itoa(os.Getpid())); err != nil || code != 0 {
				failures <- fmt.Sprintf("release %d: %d %v %v", i, code, result, err)
			}
		}(i)
	}
	time.Sleep(300 * time.Millisecond)
	if acceptanceFileExists(filepath.Join(f.root, "second-started")) {
		t.Fatal("the second lane job started while the first held the lane")
	}
	acceptanceRelease(t, filepath.Join(f.root, "release-first"))
	first.wait(t, 0)
	fixtureUntil(t, 20*time.Second, func() bool { return acceptanceFileExists(filepath.Join(f.root, "second-started")) })
	acceptanceRelease(t, filepath.Join(f.root, "release-second"))
	second.wait(t, 0)
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
	acceptanceRelease(t, filepath.Join(f.root, "release-default"))
	holder.wait(t, 0)
	stopWatching()
}

func TestRealDaemonLanePriorityAgainstDefaultLane(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("lanes", `{"schemaVersion":1,"name":"lanes","lanes":[{"name":"high","concurrency":1,"priority":50},{"name":"low","concurrency":1,"priority":-10}]}`)
	f.reloadPlugins()
	holder := f.launch(testShell, "-c", "echo started > holder-started; while [ ! -f release ]; do sleep 0.1; done")
	fixtureUntil(t, 8*time.Second, func() bool { return acceptanceFileExists(filepath.Join(f.root, "holder-started")) })
	low := f.launchLane("low", testShell, "-c", "echo low >> order")
	f.waitJobs(2)
	plain := f.launch(testShell, "-c", "echo default >> order")
	f.waitJobs(3)
	high := f.launchLane("high", testShell, "-c", "echo high >> order")
	f.waitJobs(4)
	status, err := StatusData(f.gate)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	for _, job := range status.Jobs {
		if job.QueuePosition != nil {
			order = append(order, job.Lane)
		}
	}
	if strings.Join(order, ",") != "high,default,low" {
		t.Fatalf("status queue order: %v", order)
	}
	lanes := status.Lanes
	if len(lanes) != 3 || lanes[0].Name != "high" || lanes[1].Name != defaultLaneName || lanes[2].Name != "low" {
		t.Fatalf("lanes are not in priority order: %v", lanes)
	}
	acceptanceRelease(t, filepath.Join(f.root, "release"))
	holder.wait(t, 0)
	high.wait(t, 0)
	plain.wait(t, 0)
	low.wait(t, 0)
	body, err := os.ReadFile(filepath.Join(f.root, "order"))
	if err != nil || strings.Join(strings.Fields(string(body)), ",") != "high,default,low" {
		t.Fatalf("dispatch order: %q %v", body, err)
	}
}

func TestRealDaemonAdaptiveLeasesUseLaneReservations(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("devices", `{"schemaVersion":1,"name":"devices","lanes":[
  {"name":"mutex","concurrency":1,"sharesLimit":false},
  {"name":"fits","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":2048,"cpuPercent":100}},
  {"name":"heavy","concurrency":1,"sharesLimit":false,"reservation":{"memoryMiB":65536}}]}`)
	f.reloadPlugins()
	startAcceptanceController(t, f, "normal")
	if err := SetSchedulingMode(f.gate, "adaptive"); err != nil {
		t.Fatal(err)
	}
	owner := strconv.Itoa(os.Getpid())
	if code, lease := f.lane("acquire", "mutex", "--owner-pid", owner, "--timeout", "10"); code != 0 || lease["state"] != "held" {
		t.Fatalf("zero-reservation lease in adaptive mode: %d %v", code, lease)
	}
	if code, lease := f.lane("acquire", "fits", "--owner-pid", owner, "--timeout", "10"); code != 0 || lease["state"] != "held" {
		t.Fatalf("fitting reservation in adaptive mode: %d %v", code, lease)
	}
	code, heavy := f.lane("acquire", "heavy", "--owner-pid", owner, "--timeout", "1")
	if code != laneExitTimedOut {
		t.Fatalf("an oversized reservation was admitted: %d %v", code, heavy)
	}
	fixtureUntil(t, 5*time.Second, func() bool {
		status, err := StatusData(f.gate)
		if err != nil {
			return false
		}
		for _, job := range status.Jobs {
			if job.ID == mustInteger(heavy["id"]) {
				return job.Phase == "Lane reservation exceeds this machine's budget"
			}
		}
		return false
	})
	// Held leases are not unfamiliar workloads: an ordinary job still starts.
	started, release := filepath.Join(f.root, "job.started"), filepath.Join(f.root, "job.release")
	client := f.launch(acceptanceHoldingCommand(started, release)...)
	acceptanceWaitStarted(t, started)
	acceptanceRelease(t, release)
	client.wait(t, 0)
}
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
	unknown := f.launchLane("open", testTrue)
	unknown.wait(t, laneExitUsage)
	if !strings.Contains(unknown.errors.String(), "available lanes: default") {
		t.Fatalf("unknown lane message: %q", unknown.errors.String())
	}
}
