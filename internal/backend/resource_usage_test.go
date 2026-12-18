//go:build unix

package backend

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ru_maxrss is bytes on macOS, so a real child reaped by wait4 reports its peak
// resident size in bytes and its CPU time in seconds.
func TestWorkerKeepsTheChildsExitUsageInBytesAndSeconds(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	value := strings.Repeat("3", 32)
	var usage *syscall.Rusage
	if e := runExecutableObserved([]string{"/bin/sh", "-c", "exit 0"}, t.TempDir(), map[string]string{}, os.Stdout, os.Stderr, &executableHooks{waited: func(cmd *exec.Cmd) {
		usage, _ = cmd.ProcessState.SysUsage().(*syscall.Rusage)
	}}); e != nil {
		t.Fatal(e)
	}
	if usage == nil {
		t.Fatal("no exit usage")
	}
	if runtime.GOOS == "darwin" && usage.Maxrss < 500_000 {
		t.Fatalf("macOS reports a shell's peak resident size in bytes, got %d", usage.Maxrss)
	}
	if maxrssBytes(1000, "darwin") != 1000 || maxrssBytes(1000, "linux") != 1024000 {
		t.Fatal("ru_maxrss is bytes on macOS and kilobytes elsewhere")
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if e := writeResourceUsage(g, value, &syscall.Rusage{Maxrss: 123456789, Utime: syscall.Timeval{Sec: 1, Usec: 500000}, Stime: syscall.Timeval{Usec: 250000}}); e != nil {
		t.Fatal(e)
	}
	saved, e := readResourceUsage(g, value)
	if e != nil || metric(saved["peakMemoryBytes"]) != 123456789 || metric(saved["cpuSeconds"]) != 1.75 {
		t.Fatalf("exit usage not kept in bytes and seconds: %v %v", saved, e)
	}
	if absent, e := readResourceUsage(g, strings.Repeat("4", 32)); absent != nil || e != nil {
		t.Fatalf("a job without exit usage: %v %v", absent, e)
	}
}

// A job too short for the sampler still leaves a successful run when the worker
// kept its exit usage, and the larger of the sampled and exit peaks is recorded.
func TestControllerRecordsShortJobsFromTheirExitUsage(t *testing.T) {
	for _, entry := range []struct {
		name      string
		usage     bool
		run       Object
		success   float64
		minMemory float64
		seconds   float64 // how long the job ran; one by default
		restarted bool    // the run was read back from disk by a new controller
	}{
		{name: "never sampled", usage: true, success: 1, minMemory: 200 << 20},
		{name: "sampled once", usage: true, run: Object{"samples": 1, "complete": true, "peakMemoryBytes": 50 << 20}, success: 1, minMemory: 200 << 20},
		{name: "sampled peak is larger", usage: true, run: Object{"samples": 1, "complete": true, "peakMemoryBytes": 3 << 30}, success: 1, minMemory: 3 << 30},
		{name: "run found after a controller restart stays incomplete", usage: true, restarted: true, run: Object{"samples": 1, "complete": true, "peakMemoryBytes": 50 << 20}, success: 0, minMemory: 200 << 20},
		{name: "censored run with exit usage stays incomplete", usage: true, run: Object{"samples": 1, "complete": false, "peakMemoryBytes": 50 << 20}, success: 0, minMemory: 200 << 20},
		{name: "run the sampler missed that was long stays incomplete", usage: true, seconds: 30, success: 0, minMemory: 200 << 20},
		{name: "long run seen once stays incomplete", usage: true, seconds: 30, run: Object{"samples": 1, "complete": true, "peakMemoryBytes": 50 << 20}, success: 0, minMemory: 200 << 20},
		{name: "sampled once without exit usage", run: Object{"samples": 1, "complete": true, "peakMemoryBytes": 50 << 20}, success: 0},
	} {
		t.Run(entry.name, func(t *testing.T) {
			g, snapshot := schedulerFixtureGate(t)
			value := strings.Repeat("5", 32)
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
			ran := time.Duration(max(entry.seconds, 1) * float64(time.Second))
			ended := time.Now().Add(-time.Second)
			obj(snapshot["tasks"])["1"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Done": Object{"start": ended.Add(-ran).UTC().Format(time.RFC3339Nano), "end": ended.UTC().Format(time.RFC3339Nano), "result": "Success"}}}
			writeSchedulerSnapshot(t, g, snapshot)
			if entry.run != nil {
				run := Object{"started": float64(ended.Add(-ran).UnixNano()) / 1e9, "sampledAt": float64(ended.UnixNano()) / 1e9, "boot": controller.boot, "machine": "opaque-capacity", "attempts": 1, "cpuSeconds": 0.1, "cpuCores": 0.1, "peakCpuCores": 0.1, "durationSeconds": ran.Seconds()}
				for key, v := range entry.run {
					run[key] = v
				}
				if entry.restarted {
					if e = WritePrivate(filepath.Join(g.State, "resource-runs", value+".json"), run); e != nil {
						t.Fatal(e)
					}
				} else {
					controller.runs[value] = run
				}
			}
			if entry.usage {
				if e = writeResourceUsage(g, value, &syscall.Rusage{Maxrss: 200 << 20, Utime: syscall.Timeval{Usec: 400000}}); e != nil {
					t.Fatal(e)
				}
			}
			if _, e = controller.Tick(); e != nil {
				t.Fatal(e)
			}
			if e = controller.store.connection(false, func(c profileSQL) error {
				rows, e := profileRows(c, "SELECT success, memory FROM runs")
				if len(rows) != 1 || metric(rows[0]["success"]) != entry.success || metric(rows[0]["memory"]) < entry.minMemory {
					t.Fatalf("recorded %v, want success %v and at least %v bytes", rows, entry.success, entry.minMemory)
				}
				return e
			}); e != nil {
				t.Fatal(e)
			}
			if _, e = os.Stat(resourceUsagePath(g, value)); !os.IsNotExist(e) {
				t.Fatalf("the exit usage was not consumed: %v", e)
			}
		})
	}
}

// A decision describes a waiting job. A job the queue started since the
// controller wrote its status does not keep the refusal it had.
func TestStatusDropsTheDecisionOfAJobThatHasStarted(t *testing.T) {
	refused := Object{"prediction": statusPrediction(), "observed": nil, "decision": Object{"allowed": false, "reason": "An unfamiliar job is next"}}
	scenario := statusScenario{name: "startedSinceTheLastTick", mode: "adaptive", resources: statusResources("adaptive", Object{statusRunningToken: refused, statusQueuedToken: refused}, Object{}), snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{
		"1": statusCommand(statusRunningToken, Object{"Running": Object{"start": "2026-10-18T21:07:00.000001+02:00"}}, 0),
		"2": statusCommand(statusQueuedToken, Object{"Queued": Object{}}, 0),
	}}}
	data, e := StatusData(prepareStatusScenario(t, scenario))
	if e != nil {
		t.Fatal(e)
	}
	for _, job := range data.Jobs {
		waiting := job.State == "queued"
		if (job.Resources.Decision != nil) != waiting {
			t.Fatalf("job %d (%s) decision %v", job.ID, job.State, fmt.Sprint(job.Resources.Decision))
		}
	}
}
