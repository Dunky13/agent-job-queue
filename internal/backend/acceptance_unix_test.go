//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRealDaemonLegacyOwnerAndWaitingCancellation(t *testing.T) {
	f := daemonAcceptance(t)
	if err := os.Mkdir(f.gate.Slot, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(f.gate.Slot, "owner")
	if err := os.WriteFile(owner, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := f.launch(testShell, "-c", "echo ran > first-ran")
	second := f.launch(testShell, "-c", "echo forbidden > second-ran")
	f.waitJobs(2)
	if err := second.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	second.wait(t, 143)
	if _, err := os.Stat(filepath.Join(f.root, "first-ran")); !os.IsNotExist(err) {
		t.Fatal("ran before external owner released")
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); !os.IsNotExist(err) {
		t.Fatal("cancelled waiter executed")
	}
	body, _ := os.ReadFile(owner)
	if string(body) != "external" {
		t.Fatal("changed external owner")
	}
	os.Remove(owner)
	os.Remove(f.gate.Slot)
	first.wait(t, 0)
}

// Cancel resends SIGINT until the job is done, so one can land after the command
// has ended. It must not kill the worker before it publishes the real status.
func TestRealDaemonWorkerSurvivesInterruptsWhilePublishing(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", `trap '' INT; echo $PPID > worker; while [ ! -f go ]; do sleep .01; done; exit 7`)
	var worker int
	f.untilClientRuns(client, 8*time.Second, func() bool {
		body, err := os.ReadFile(filepath.Join(f.root, "worker"))
		if err != nil {
			return false
		}
		worker, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		return worker > 1
	})
	go func() {
		// Stops at ESRCH, so it cannot reach a later process that reuses the pid.
		for signalProcess(worker, syscall.SIGINT) == nil {
			time.Sleep(100 * time.Microsecond)
		}
	}()
	if err := os.WriteFile(filepath.Join(f.root, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 7)
}
