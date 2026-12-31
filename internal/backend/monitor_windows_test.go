//go:build windows

package backend

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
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
	// Swap is the page-file use the host sample reports, read again here (the units are the winproc test's). The page file
	// moves a little between the two reads, so the bound is generous. The old commit-charge figure fails it only where
	// commit charge exceeds physical use by more than the bound, which a runner need not do.
	swap, _ := metricUint(host["swapUsedBytes"])
	file, err := winproc.PageFileInUse()
	if err != nil {
		t.Fatal(err)
	}
	if diff := max(swap, file) - min(swap, file); diff > 64<<20 {
		t.Fatalf("swapUsedBytes %d is not the page file use %d", swap, file)
	}
}

// A worker's resource group is its Job Object: the monitor lists its members by PID and creation time
// and reads their process counters. It runs in a child process, which joins a Job Object as a worker does.
func TestWindowsWorkerResourceGroupIsItsJobObject(t *testing.T) { monitorChild(t) }

// The same sampling needs no administrator rights.
func TestWindowsWorkerResourceGroupIsItsJobObjectAsStandardUser(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child, err := wintest.Start(exe, []string{"fixture-monitor", "standard"}, os.Environ(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	out, _ := io.ReadAll(child.Stdout)
	if event, err := windows.WaitForSingleObject(child.Process, 30000); err != nil || event != windows.WAIT_OBJECT_0 {
		child.Kill()
		t.Fatalf("the child did not finish: %v %v", event, err)
	}
	var code uint32
	if err = windows.GetExitCodeProcess(child.Process, &code); err != nil || code != 0 || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("exit %d, %v: %s", code, err, out)
	}
}

func monitorChild(t *testing.T, args ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(exe, append([]string{"fixture-monitor"}, args...)...).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v: %s", err, out)
	}
}

// A group whose leader exits while its tools run stays reachable: the monitor holds what it opened while the
// leader ran, and the Job Object's name needs the leader's creation time.
func TestWindowsResourceGroupSurvivesItsLeaderExiting(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	leader := exec.Command(exe, "fixture-leader")
	stdin, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := leader.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = leader.Start(); err != nil {
		t.Fatal(err)
	}
	var line [64]byte
	n, err := out.Read(line[:])
	var leaderPID, descendantPID int
	if _, scanErr := fmt.Sscanf(string(line[:n]), "leader %d %d", &leaderPID, &descendantPID); err != nil || scanErr != nil {
		_ = leader.Process.Kill()
		t.Fatalf("the leader said %q", line[:n])
	}
	defer func() {
		if process, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(descendantPID)); openErr == nil {
			_ = windows.TerminateProcess(process, 1)
			_ = windows.CloseHandle(process)
		}
	}()
	backend, err := newPlatformResourceBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before, err := backend.Members(leaderPID)
	if err != nil || len(before) != 2 {
		t.Fatalf("members while the leader runs: %v, %v", before, err)
	}
	_ = stdin.Close()
	if err = leader.Wait(); err != nil {
		t.Fatal(err)
	}
	after, err := backend.Members(leaderPID)
	if err != nil || len(after) != 1 || after[0]["pid"] != descendantPID {
		t.Fatalf("members after the leader exited: %v, %v", after, err)
	}
	if _, err = backend.Process(descendantPID, leaderPID); err != nil {
		t.Fatalf("the descendant's counters after the leader exited: %v", err)
	}
	// The scheduler forgetting the group lets go of what the backend held, so the PIDs are no longer pinned.
	sampler := NewResourceSampler(t.TempDir(), backend)
	sampler.ForgetGroup(leaderPID)
	heldGroups.Lock()
	_, held := heldGroups.byPID[leaderPID]
	heldGroups.Unlock()
	if held {
		t.Fatal("the group is still held after the scheduler forgot it")
	}
}
