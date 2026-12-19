//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRealDaemonDrainFinishesQueuedJobsAndWaitsForCleanup(t *testing.T) {
	f := daemonAcceptance(t)
	first := f.launch("/bin/sh", "-c", `while [ ! -f release ]; do sleep .05; done; echo first >> order`)
	f.waitJobs(1)
	second := f.launch("/bin/sh", "-c", "echo second >> order")
	f.waitJobs(2)
	f.cli("drain").wait(t, 0)
	waiter := f.cli("drain", "--wait")
	waiter.stderrHas(t, "waiting for the queue to empty")
	waiter.stillRunning(t)
	if f.fileExists("order") {
		t.Fatal("the queued job started before its turn")
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waiter.wait(t, 0)
	if readText(t, filepath.Join(f.root, "order")) != "first\nsecond\n" {
		t.Fatalf("queued jobs did not both run at the limit: %q", readText(t, filepath.Join(f.root, "order")))
	}
	if entries, _ := os.ReadDir(f.gate.Receipts); len(entries) != 0 {
		t.Fatalf("wait returned before cleanup: %v", entries)
	}
	snapshot, err := f.gate.Snapshot()
	if err != nil || installRequireDrained(obj(snapshot["tasks"])) != nil {
		t.Fatalf("tasks remain: %v", err)
	}
	first.wait(t, 0)
	second.wait(t, 0)
	// With the queue empty, wait returns at once.
	f.cli("drain", "--wait").wait(t, 0)
}
