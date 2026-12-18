//go:build windows

package backend

import (
	"os"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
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
// and reads their process counters.
func TestWindowsWorkerResourceGroupIsItsJobObject(t *testing.T) {
	job, err := winproc.CreateWorkerJob(winproc.WorkerJobName(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if err = job.AssignSelf(); err != nil {
		t.Fatalf("the test process cannot join a Job Object: %v", err)
	}
	birth, err := winproc.Birth(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	sampler := NewResourceSampler(t.TempDir(), nil)
	fakeClocks(sampler)
	expected := []Object{{"pid": os.Getpid(), "birth": birth}}
	if _, err = sampler.Group(os.Getpid(), expected); err != nil {
		t.Fatal(err)
	}
	group, err := sampler.Group(os.Getpid(), expected)
	if err != nil {
		t.Fatal(err)
	}
	if group["processCount"] != 1 || metric(group["memoryBytes"]) == 0 || group["complete"] != true {
		t.Fatalf("group sample %v", group)
	}
	if _, err = sampler.Group(os.Getpid(), []Object{{"pid": os.Getpid(), "birth": "Mon Jan 2 15:04:05.0000000 2006"}}); err == nil {
		t.Fatal("a group whose recorded creation time is not any member's was sampled")
	}
}
