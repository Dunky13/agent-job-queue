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

// A harness that SIGKILLs a waiting caller leaves its job running. agent-heavy
// wait re-attaches to it, streams its whole output and returns its real exit
// status, and does so again once the job has finished. Stopping a wait never
// cancels the job.
func TestRealDaemonWaitReattachesToARunningAndAFinishedJob(t *testing.T) {
	f := daemonAcceptance(t)
	caller := f.launch("/bin/sh", "-c", `echo early; while [ ! -f release ]; do sleep .05; done; echo late; exit 7`)
	caller.stderrHas(t, "re-attaches")
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(caller.out.String(), "early") })
	id := strconv.Itoa(f.latestTask())
	if !strings.Contains(caller.errors.String(), "agent-heavy wait "+id) {
		t.Fatalf("the caller must print how to re-attach: %q", caller.errors.String())
	}
	if err := caller.command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-caller.done
	stopped := f.cli("wait", id)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(stopped.out.String(), "early") })
	if err := stopped.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-stopped.done
	task := mustTask(t, f.gate, f.latestTask())
	if name, _, err := TaskStatus(task); err != nil || name != "Running" {
		t.Fatalf("stopping a wait must leave the job running: %q %v", name, err)
	}
	waiter := f.cli("wait", id)
	fixtureUntil(t, 8*time.Second, func() bool { return strings.Contains(waiter.out.String(), "early") })
	waiter.stillRunning(t)
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := waiter.wait(t, 7); out != "early\nlate\n" {
		t.Fatalf("re-attached output: %q", out)
	}
	if out := f.cli("wait", id).wait(t, 7); out != "early\nlate\n" {
		t.Fatalf("output of the finished job: %q", out)
	}
	// A command line the CLI cannot parse exits 2, unlike a queue failure.
	for _, args := range [][]string{{"wait"}, {"wait", "x"}, {"wait", "1", "2"}, {"status", "--yaml"}, {"limit"}} {
		if usage := f.cli(args...); usage.wait(t, exitUsage) != "" || !strings.Contains(usage.errors.String(), "agent-heavy: ") {
			t.Fatalf("%v: %q", args, usage.errors.String())
		}
	}
	if missing := f.cli("wait", "999"); missing.wait(t, 125) != "" || !strings.Contains(missing.errors.String(), "does not exist") {
		t.Fatalf("waiting for a missing job: %q", missing.errors.String())
	}
}
