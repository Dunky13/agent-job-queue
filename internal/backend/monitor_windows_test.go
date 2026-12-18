//go:build windows

package backend

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func fakeClocks(s *ResourceSampler) {
	now := 1000.0
	step := func() float64 { now += 0.5; return now }
	s.clock, s.wallClock = step, step
}

func TestWindowsHostResourceSample(t *testing.T) {
	sampler := NewResourceSampler(t.TempDir(), nil)
	fakeClocks(sampler)
	if _, err := sampler.Host(); err != nil {
		t.Fatal(err)
	}
	host, err := sampler.Host()
	if err != nil {
		t.Fatal(err)
	}
	total, _ := metricUint(host["totalMemoryBytes"])
	available, _ := metricUint(host["availableMemoryBytes"])
	disk, _ := metricUint(host["diskFreeBytes"])
	if total == 0 || available == 0 || available > total || disk == 0 || metric(host["cpuCores"]) < 1 || host["memoryPressure"] == "" {
		t.Fatalf("host sample %v", host)
	}
}

// A worker's resource group is its Job Object: the monitor lists its members by PID and creation time
// and reads their process counters. It runs in a child process, which joins a Job Object as a worker does.
func TestWindowsWorkerResourceGroupIsItsJobObject(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(exe, "fixture-monitor").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v: %s", err, out)
	}
}
