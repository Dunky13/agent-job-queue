//go:build unix

package backend

import (
	"os"
	"os/exec"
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
func TestRealDaemonBackgroundChildCannotOutliveLease(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", "sleep 60 & echo $! > background; echo final")
	if output := client.wait(t, 0); output != "final\n" {
		t.Fatal(output)
	}
	body, err := os.ReadFile(filepath.Join(f.root, "background"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(body)))
	cmd := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid))
	out, _ := cmd.Output()
	state := strings.TrimSpace(string(out))
	if state != "" && !strings.HasPrefix(state, "Z") {
		t.Fatal("background child survived released lease", pid, state)
	}
}
func TestRealDaemonLargeFinalOutputAndStdinEOF(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testHead, "-c", "150000", "/dev/zero")
	if output := client.wait(t, 0); len(output) != 150000 {
		t.Fatal("truncated final output", len(output))
	}
	client = f.launch(testShell, "-c", "if read -r value; then echo unexpected; exit 90; else echo EOF; fi")
	if output := client.wait(t, 0); output != "EOF\n" {
		t.Fatal(output)
	}
}
func TestRealDaemonLimitPreservesPausedJobAndQueue(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", "echo started > paused; while [ ! -f release ]; do sleep 0.1; done")
	fixtureUntil(t, 8*time.Second, func() bool { _, err := os.Stat(filepath.Join(f.root, "paused")); return err == nil })
	ids := f.taskIDs()
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	id := ids[0]
	if _, err := f.gate.QueueControl("pause-job", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 5*time.Second, func() bool {
		task, err := f.gate.Task(id)
		if err != nil {
			return false
		}
		name, _, err := TaskStatus(task)
		return err == nil && name == "Paused"
	})
	if _, err := f.gate.QueueControl("pause", nil); err != nil {
		t.Fatal(err)
	}
	if err := SetLimit(f.gate, 2); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if obj(obj(snapshot["groups"])["default"])["status"] != "Paused" {
		t.Fatal("limit resumed paused queue")
	}
	name, _, err := TaskStatus(obj(obj(snapshot["tasks"])[strconv.Itoa(id)]))
	if err != nil || name != "Paused" {
		t.Fatal("limit resumed paused job", err)
	}
	if _, err = f.gate.QueueControl("resume-job", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 0)
}
func TestRealDaemonLiteralArgumentsEnvironmentAndExit(t *testing.T) {
	f := daemonAcceptance(t)
	f.environment = append(f.environment, "QUEUE_LITERAL=private-value", "GOMAXPROCS=1", "GOMEMLIMIT=256MiB", "GOGC=75")
	client := f.launch(testShell, "-c", "printf '%s\\n' \"$PWD\" \"$QUEUE_LITERAL\" \"$1\" \"$GOMAXPROCS,$GOMEMLIMIT,$GOGC\"; exit 7", "fixture", "literal $HOME `id`; space")
	expected := f.root + "\nprivate-value\nliteral $HOME `id`; space\n1,256MiB,75\n"
	if output := client.wait(t, 7); output != expected {
		t.Fatalf("literal forwarding: %q", output)
	}
	fixtureUntil(t, 4*time.Second, func() bool { _, err := os.Stat(f.gate.Slot); return os.IsNotExist(err) })
}
func TestRealDaemonPreservesPATHResolvedArgvZero(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch("sh", "-c", "printf '%s' \"$0\"")
	if output := client.wait(t, 0); output != "sh" {
		t.Fatalf("argv[0] rewritten: %q", output)
	}
}
func TestRealDaemonCancellationRemovesDescendants(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", "trap 'exit 130' INT HUP; sleep 60 & child=$!; echo $child > child; wait")
	var child int
	fixtureUntil(t, 8*time.Second, func() bool {
		body, err := os.ReadFile(filepath.Join(f.root, "child"))
		if err != nil {
			return false
		}
		child, _ = strconv.Atoi(strings.TrimSpace(string(body)))
		return child > 1
	})
	ids := f.taskIDs()
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	if err := Cancel(f.gate, ids[0]); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 130)
	fixtureUntil(t, 4*time.Second, func() bool {
		state := testProcessState(child)
		return state == "" || strings.HasPrefix(state, "Z")
	})
}
