//go:build unix

package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
func TestRealDaemonOnDrainDirectForwardsSignals(t *testing.T) {
	f := daemonAcceptance(t)
	f.cli("drain").wait(t, 0)
	client := f.launchOnDrain("direct", testShell, "-c", `trap 'echo term > term; exit 3' TERM; echo ready > ready; while :; do sleep 0.05; done`)
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("ready") })
	if err := client.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 3)
	if !f.fileExists("term") {
		t.Fatal("the signal did not reach the command")
	}
}

func TestRealDaemonDrainWaitNamesHeldLeaseExpiresAndStopsOnSignal(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("qa-plugin", `{"schemaVersion":1,"name":"qa-plugin","lanes":[{"name":"qa","label":"QA","concurrency":1,"priority":50,"sharesLimit":false,"reservation":{"memoryMiB":4096,"cpuPercent":100}}]}`)
	f.reloadPlugins()
	owner := startSleeper(t)
	code, lease := f.lane("acquire", "qa", "--owner-pid", strconv.Itoa(owner.Process.Pid))
	if code != 0 || lease["state"] != "held" {
		t.Fatalf("acquire: %d %v", code, lease)
	}
	expiring := f.cli("drain", "--for", "2s", "--wait")
	expiring.wait(t, 1)
	if !strings.Contains(expiring.errors.String(), "intake has reopened") || !strings.Contains(expiring.errors.String(), "held lease "+strconv.Itoa(mustInteger(lease["id"]))+" (lane qa)") {
		t.Fatalf("expiry message: %q", expiring.errors.String())
	}
	waiter := f.cli("drain", "--wait")
	waiter.stderrHas(t, "waiting for the queue to empty")
	if err := waiter.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waiter.wait(t, 128+int(syscall.SIGTERM))
	if !drainHolds(f.gate) || !strings.Contains(waiter.errors.String(), "drain stays in place") {
		t.Fatalf("a signal must leave the drain in place: %q", waiter.errors.String())
	}
}

func TestRunInLaneOnDrainRaceAppliesThePolicy(t *testing.T) {
	run := func(g *Gate, policy string) (int, error) {
		return RunInLaneOnDrain(g, []string{"/usr/bin/true"}, "", "", policy)
	}
	t.Run("wait", func(t *testing.T) {
		r := &raceScenario{reopen: true}
		g := r.gate(t)
		code, err := run(g, drainWait)
		if code != 0 || err != nil || r.submits != 2 {
			t.Fatalf("code=%d err=%v submits=%d", code, err, r.submits)
		}
	})
	t.Run("fail", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		code, err := run(g, drainFail)
		if code != drainExitFail || err != nil || r.submits != 1 || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
	})
	t.Run("direct", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		root := t.TempDir()
		script := `ls "$1" > "$3/during-jobs"; ls "$2" > "$3/during-workloads"; echo run >> "$3/count"; exit 4`
		code, err := RunInLaneOnDrain(g, []string{testShell, "-c", script, "fixture", g.Jobs, filepath.Join(g.State, "workloads"), root}, "", "", drainDirect)
		if code != 4 || err != nil || r.submits != 1 || readText(t, filepath.Join(root, "count")) != "run\n" || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
		if readText(t, filepath.Join(root, "during-jobs"))+readText(t, filepath.Join(root, "during-workloads")) != "" {
			t.Fatal("the submission files were still present while the command ran")
		}
	})
	t.Run("a paused queue after the wait runs the command outside the queue", func(t *testing.T) {
		r := &raceScenario{reopen: true, paused: true}
		g := r.gate(t)
		root := t.TempDir()
		code, err := RunInLaneOnDrain(g, []string{testShell, "-c", `echo run >> "$1/count"; exit 6`, "fixture", root}, "", "", drainWait)
		if code != 6 || err != nil || r.submits != 1 || readText(t, filepath.Join(root, "count")) != "run\n" || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
	})
	t.Run("a pause the daemon reports at submission runs the command outside the queue", func(t *testing.T) {
		r := &raceScenario{noDrain: true}
		g := r.gate(t)
		r.outcome = func(g *Gate, n int) error { return errQueuePaused }
		root := t.TempDir()
		code, err := RunInLaneOnDrain(g, []string{testShell, "-c", `echo run >> "$1/count"`, "fixture", root}, "", "", drainWait)
		if code != 0 || err != nil || r.submits != 1 || readText(t, filepath.Join(root, "count")) != "run\n" || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
	})
	t.Run("a paused queue still refuses a lane command", func(t *testing.T) {
		r := &raceScenario{noDrain: true}
		g := r.gate(t)
		g.queueControl = func(operation string, payload Object) (Object, error) {
			return Object{"groups": Object{"default": Object{"status": "Paused", "parallel_tasks": 1}}, "tasks": Object{}}, nil
		}
		root := t.TempDir()
		code, err := RunInLaneOnDrain(g, []string{testShell, "-c", "echo forbidden > " + filepath.Join(root, "ran")}, "", "qa", drainWait)
		if code != 125 || !errors.Is(err, errQueuePaused) || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v left=%v", code, err, leftovers(g))
		}
		if _, err = os.Stat(filepath.Join(root, "ran")); !os.IsNotExist(err) {
			t.Fatal("a lane command ran outside the queue")
		}
	})
	t.Run("an invalid drain file refused by the daemon fails closed and cleans up", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		r.outcome = func(g *Gate, n int) error {
			mustWrite(t, drainPath(g), Object{"until": "garbage"})
			return queueCodedError(errQueueDraining, "Queue is draining; no new work is accepted: Invalid drain file")
		}
		code, err := run(g, drainWait)
		if code != 125 || err == nil || !strings.Contains(err.Error(), "Invalid drain file") || r.submits != 1 || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
	})
	t.Run("a transport loss during a drain keeps retrying and attaches when the job was committed", func(t *testing.T) {
		r := &raceScenario{attach: true}
		g := r.gate(t)
		r.outcome = lostThrough(3, nil)
		code, err := run(g, drainWait)
		if code != 0 || err != nil || r.submits != 4 {
			t.Fatalf("code=%d err=%v submits=%d", code, err, r.submits)
		}
	})
	t.Run("a draining refusal after a loss means nothing was committed and the hold continues", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		r.outcome = lostThrough(3, drainRefusal())
		stderr := captureStderr(t)
		type result struct {
			code int
			err  error
		}
		done := make(chan result, 1)
		go func() {
			code, err := run(g, drainWait)
			done <- result{code, err}
		}()
		// The ordinary notice appears only once the daemon answered with a refusal.
		waitForText(t, stderr, "no job created yet")
		if err := os.Remove(drainPath(g)); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-done:
			if got.code != 0 || got.err != nil || r.submits != 5 {
				t.Fatalf("code=%d err=%v submits=%d", got.code, got.err, r.submits)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the caller did not continue after the drain ended")
		}
		if !strings.Contains(stderr.String(), "outcome unknown") {
			t.Fatalf("the unknown outcome was never reported: %q", stderr.String())
		}
	})
	t.Run("an answer after a lost response never discards the files, drain or not", func(t *testing.T) {
		for _, noDrain := range []bool{true, false} {
			r := &raceScenario{noDrain: noDrain}
			g := r.gate(t)
			r.outcome = func(g *Gate, n int) error {
				if n == 1 {
					return errQueueTransportUnavailable
				}
				return &queueAnsweredError{"database is locked"}
			}
			if noDrain {
				code, err := run(g, drainWait)
				if code != 125 || err == nil || !strings.Contains(err.Error(), "database is locked") || !strings.Contains(err.Error(), "a job may already exist, check agent-heavy status") || len(leftovers(g)) == 0 {
					t.Fatalf("code=%d err=%v left=%v", code, err, leftovers(g))
				}
				continue
			}
			// With a drain the caller retries once the daemon answers, and still keeps the files.
			r.outcome = func(g *Gate, n int) error {
				if n <= 3 {
					return errQueueTransportUnavailable
				}
				return &queueAnsweredError{"database is locked"}
			}
			code, err := run(g, drainWait)
			if code != 125 || err == nil || !strings.Contains(err.Error(), "database is locked") || len(leftovers(g)) == 0 {
				t.Fatalf("drain: code=%d err=%v left=%v", code, err, leftovers(g))
			}
		}
	})
	t.Run("a coordination lock failure after a lost response says a job may exist and keeps the files", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		r.outcome = func(g *Gate, n int) error { return errQueueTransportUnavailable }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		g.controlContext = ctx
		stderr := captureStderr(t)
		type result struct {
			code int
			err  error
		}
		done := make(chan result, 1)
		go func() {
			code, err := run(g, drainWait)
			done <- result{code, err}
		}()
		waitForText(t, stderr, "submission outcome unknown")
		cancel()
		select {
		case got := <-done:
			if got.code != 125 || got.err == nil || !strings.Contains(got.err.Error(), "a job may already exist, check agent-heavy status") || len(leftovers(g)) == 0 {
				t.Fatalf("code=%d err=%v left=%v", got.code, got.err, leftovers(g))
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the caller did not end")
		}
	})
	t.Run("a refusal by the daemon leaves nothing behind but a lost response does", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		r.outcome = func(g *Gate, n int) error {
			return &queueAnsweredError{"Dedicated default queue must be Running; no command was submitted"}
		}
		if code, err := run(g, drainWait); code != 125 || err == nil || len(leftovers(g)) != 0 {
			t.Fatalf("answered: code=%d err=%v left=%v", code, err, leftovers(g))
		}
	})
	t.Run("fail and direct never act on an uncertain outcome", func(t *testing.T) {
		for _, policy := range []string{drainFail, drainDirect} {
			r := &raceScenario{}
			g := r.gate(t)
			r.outcome = lostThrough(3, nil)
			root := t.TempDir()
			code, err := RunInLaneOnDrain(g, []string{testShell, "-c", "echo forbidden > " + filepath.Join(root, "ran")}, "", "", policy)
			if code != 125 || !errors.Is(err, errQueueTransportUnavailable) || r.submits != 3 || len(leftovers(g)) == 0 {
				t.Fatalf("%s: code=%d err=%v submits=%d left=%v", policy, code, err, r.submits, leftovers(g))
			}
			if _, statErr := os.Stat(filepath.Join(root, "ran")); statErr == nil {
				t.Fatalf("%s ran a command after an uncertain submit", policy)
			}
		}
	})
	t.Run("a signal during preparation creates no job", func(t *testing.T) {
		r := &raceScenario{}
		g := r.gate(t)
		inner := g.queueControl
		probe := make(chan os.Signal, 1)
		signal.Notify(probe, syscall.SIGTERM)
		defer signal.Stop(probe)
		g.queueControl = func(operation string, payload Object) (Object, error) {
			if operation == "snapshot" {
				// RunInLaneOnDrain has registered its handler; the signal arrives while it prepares.
				if err := signalProcess(os.Getpid(), syscall.SIGTERM); err != nil {
					t.Error(err)
				}
				<-probe
			}
			return inner(operation, payload)
		}
		code, err := run(g, drainWait)
		if code != 128+int(syscall.SIGTERM) || err != nil || r.submits != 0 || len(leftovers(g)) != 0 {
			t.Fatalf("code=%d err=%v submits=%d left=%v", code, err, r.submits, leftovers(g))
		}
	})
}

func (f *daemonFixture) stopDaemon() {
	f.t.Helper()
	if err := f.daemon.Process.Signal(syscall.SIGTERM); err != nil {
		f.t.Fatal(err)
	}
	if err := f.daemon.Wait(); err != nil {
		f.t.Fatalf("daemon stop: %v", err)
	}
}

func TestRealDaemonDrainSignalEndsAWaitingCallerWithNothingBehind(t *testing.T) {
	f := daemonAcceptance(t)
	f.cli("drain").wait(t, 0)
	client := f.launch(testShell, "-c", "echo forbidden > ran")
	client.stderrHas(t, "waiting to submit, no job created yet")
	if err := client.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 128+int(syscall.SIGTERM))
	if len(f.taskIDs()) != 0 || len(leftovers(f.gate)) != 0 || f.fileExists("ran") {
		t.Fatalf("an interrupted wait left %v %v", f.taskIDs(), leftovers(f.gate))
	}
}

func TestRealDaemonDrainDetachesAnInterruptedCallerWithoutCancelling(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", `printf x >> "$1"; while [ ! -f "$2" ]; do sleep .05; done; exit 23`, "fixture", filepath.Join(f.root, "attempts"), filepath.Join(f.root, "release"))
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("attempts") })
	id := f.taskIDs()[0]
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	client.stderrHas(t, "(drain active); still waiting for job")
	if err := client.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 128+int(syscall.SIGTERM))
	if !strings.Contains(client.errors.String(), "detaching; job "+strconv.Itoa(id)+" stays in the queue, use agent-heavy cancel "+strconv.Itoa(id)+" (a running job keeps running)") {
		t.Fatalf("detach message: %q", client.errors.String())
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	queueRestartFixture(t, f)
	fixtureUntil(t, 10*time.Second, func() bool {
		task, err := f.gate.Task(id)
		if err != nil {
			return false
		}
		name, details, err := TaskStatus(task)
		if name != "Done" || err != nil {
			return false
		}
		code, err := ResultCode(details["result"])
		return err == nil && code == 23
	})
	if readText(t, filepath.Join(f.root, "attempts")) != "x" {
		t.Fatal("the detached job did not run exactly once")
	}
}

func TestRealDaemonOnDrainDirectOwnsItsSessionAndProcessGroup(t *testing.T) {
	f := daemonAcceptance(t)
	f.cli("drain").wait(t, 0)
	client := f.launchOnDrain("direct", testShell, "-c", `sleep 60 & echo $! > child; echo $$ > shell; ps -o pgid= -p $$ > pgid; ps -o stat= -p $$ > stat; echo ready > ready; wait`)
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("ready") })
	number := func(name string) int {
		value, err := strconv.Atoi(strings.TrimSpace(readText(t, filepath.Join(f.root, name))))
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	child, shell := number("child"), number("shell")
	if number("pgid") != shell || shell == client.command.Process.Pid {
		t.Fatalf("the direct command must lead its own process group: pgid=%d shell=%d caller=%d", number("pgid"), shell, client.command.Process.Pid)
	}
	// A new session has no controlling terminal, so a background tty access cannot
	// stop the command; ps marks the session leader with "s". There is no pty
	// helper in the repository, so this is the observable stand-in.
	if !strings.Contains(readText(t, filepath.Join(f.root, "stat")), "s") {
		t.Fatalf("the direct command must lead its own session: stat=%q", readText(t, filepath.Join(f.root, "stat")))
	}
	if err := client.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// The caller only returns once the command's descendants released its stdout.
	client.wait(t, 128+int(syscall.SIGTERM))
	fixtureUntil(t, 8*time.Second, func() bool { return errors.Is(signalProcess(child, 0), syscall.ESRCH) })
}

func TestRunInLaneOnDrainUncertainSubmitSaysSoAndKeepsItsFiles(t *testing.T) {
	r := &raceScenario{}
	g := r.gate(t)
	r.outcome = func(g *Gate, n int) error { return errQueueTransportUnavailable }
	stderr := captureStderr(t)
	type outcome struct {
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		code, err := RunInLaneOnDrain(g, []string{"/usr/bin/true"}, "", "", drainWait)
		done <- outcome{code, err}
	}()
	waitForText(t, stderr, "submission outcome unknown; retrying the same request when the queue returns")
	if strings.Contains(stderr.String(), "no job created yet") {
		t.Fatalf("an uncertain submit must not claim that no job exists: %q", stderr.String())
	}
	// The wait is running, so its signal handler is registered.
	if err := signalProcess(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.code != 128+int(syscall.SIGTERM) || result.err != nil {
			t.Fatalf("code=%d err=%v", result.code, result.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the uncertain wait did not end on a signal")
	}
	// captureStderr copies asynchronously, so a line printed before returning can still be on its way.
	waitForText(t, stderr, "the job may still exist, check agent-heavy status")
	if len(leftovers(g)) == 0 {
		t.Fatalf("the uncertain submit discarded its files: %q", stderr.String())
	}
}

func TestRealDaemonOnDrainDirectForwardsSIGQUIT(t *testing.T) {
	f := daemonAcceptance(t)
	f.cli("drain").wait(t, 0)
	// Go's default for SIGQUIT would end only the caller and strand the command.
	trapped := f.launchOnDrain("direct", testShell, "-c", `trap 'echo quit > quit; exit 9' QUIT; echo ready > ready; while :; do sleep 0.05; done`)
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("ready") })
	if err := trapped.command.Process.Signal(syscall.SIGQUIT); err != nil {
		t.Fatal(err)
	}
	trapped.wait(t, 9)
	if !f.fileExists("quit") {
		t.Fatal("the command never saw SIGQUIT")
	}
	// A command that does not handle it dies of it, and the caller reports that
	// the way it reports any signalled command.
	killed := f.launchOnDrain("direct", testShell, "-c", `echo ready2 > ready2; exec sleep 60`)
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("ready2") })
	if err := killed.command.Process.Signal(syscall.SIGQUIT); err != nil {
		t.Fatal(err)
	}
	killed.wait(t, 128+int(syscall.SIGQUIT))
}

// A job that finishes while the daemon is away has its result in the queue
// store. An interrupted caller reports that result and its output, not the
// interrupt, and does not say the job stays in the queue.
func TestRealDaemonDrainInterruptReportsAJobThatFinishedDuringTheGap(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", `printf x >> "$1"; while [ ! -f "$2" ]; do sleep .05; done; echo final-output; exit 23`, "fixture", filepath.Join(f.root, "attempts"), filepath.Join(f.root, "release"))
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("attempts") })
	id := f.taskIDs()[0]
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	client.stderrHas(t, "(drain active); still waiting for job")
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		s, err := openQueueStore(f.gate.State, false)
		if err != nil {
			return false
		}
		defer s.close()
		j, err := s.job(id)
		return err == nil && j.phase == "outcome" && j.outcome.Valid && j.outcome.Int64 == 23
	})
	if err := client.command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 23)
	if !strings.Contains(client.out.String(), "final-output") || !strings.Contains(client.errors.String(), "finished with exit status 23 (read from the queue store)") || strings.Contains(client.errors.String(), "stays in the queue") {
		t.Fatalf("out=%q err=%q", client.out.String(), client.errors.String())
	}
}

// A worker that exits after publishing its outcome can leave a descendant that
// ignores SIGINT. A signal that finds the group without a known member must not
// be sent, and must tell the caller to read the row again when the row moved.
func TestSignalOfAGroupWhoseWorkerFinishedReadsTheRowAgain(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	survivor := exec.Command("/bin/sleep", "60")
	ownTestProcess(survivor)
	if err := survivor.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = survivor.Process.Kill(); _ = survivor.Wait() })
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// The recorded worker is gone; only an unrecorded descendant leads the group.
	worker := Object{"pgid": survivor.Process.Pid, "pid": survivor.Process.Pid + 1_000_000, "boot_uuid": boot, "members": []Object{{"pid": survivor.Process.Pid + 1_000_000, "birth": "gone"}}}
	attempt := strings.Repeat("a", 32)
	value := strings.Repeat("b", 32)
	task := Object{"token": value, "priority": 0, "created_at": queueNow(), "status": Object{"Running": Object{}}, "logPath": filepath.Join(d.g.State, "logs", "9.log")}
	data, err := queueJSON(task)
	if err != nil {
		t.Fatal(err)
	}
	workerData, err := queueJSON(worker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.store.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase,worker) VALUES(9,?,?,?,'running',?)", value, data, attempt, workerData); err != nil {
		t.Fatal(err)
	}
	stale, err := d.store.job(9)
	if err != nil {
		t.Fatal(err)
	}
	// The row has not moved: the verification failure stands, and nothing is sent.
	if err = d.signal(stale, syscall.SIGINT); err == nil || errors.Is(err, errQueueChanged) {
		t.Fatalf("an unmoved row must keep the original error: %v", err)
	}
	// Another attempt took the row while the signal was being prepared.
	if _, err = d.store.db.Exec("UPDATE queue_jobs SET attempt=? WHERE id=9", strings.Repeat("c", 32)); err != nil {
		t.Fatal(err)
	}
	if err = d.signal(stale, syscall.SIGINT); !errors.Is(err, errQueueChanged) {
		t.Fatalf("a moved row must be read again: %v", err)
	}
	// The same worker publishes its outcome instead: nothing is left to signal.
	if _, err = d.store.db.Exec("UPDATE queue_jobs SET attempt=?, phase='outcome', outcome=0 WHERE id=9", attempt); err != nil {
		t.Fatal(err)
	}
	if err = d.signal(stale, syscall.SIGINT); err != nil {
		t.Fatalf("a settled row has nothing to signal: %v", err)
	}
	// Signals are delivered in order, so a SIGINT sent above would end it first.
	if err = survivor.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err = survivor.Wait(); !errors.As(err, &exit) {
		t.Fatalf("survivor exit: %v", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGTERM {
		t.Fatalf("a signal was sent to a group that could not be verified: %v", exit)
	}
}
func TestRealDaemonDrainKeepsCallerAttachedAcrossDaemonRestart(t *testing.T) {
	f := daemonAcceptance(t)
	client := f.launch(testShell, "-c", `printf x >> "$1"; while [ ! -f "$2" ]; do sleep .05; done; exit 23`, "fixture", filepath.Join(f.root, "attempts"), filepath.Join(f.root, "release"))
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("attempts") })
	id := f.taskIDs()[0]
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	client.stderrHas(t, "(drain active); still waiting for job")
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		s, err := openQueueStore(f.gate.State, false)
		if err != nil {
			return false
		}
		defer s.close()
		j, err := s.job(id)
		return err == nil && j.phase == "outcome" && j.outcome.Valid && j.outcome.Int64 == 23
	})
	client.stillRunning(t)
	queueRestartFixture(t, f)
	client.wait(t, 23)
	if readText(t, filepath.Join(f.root, "attempts")) != "x" {
		t.Fatalf("the command did not run exactly once: %q", readText(t, filepath.Join(f.root, "attempts")))
	}
	snapshot, err := f.gate.Snapshot()
	if err != nil || obj(obj(snapshot["groups"])["default"])["status"] != "Paused" {
		t.Fatalf("restart must pause: %v", err)
	}
}

// A restart with work running comes up paused by the restart, not by the
// operator, so both the default-lane and the lane caller keep waiting in the
// queue and run there after undrain.
func TestRealDaemonDrainQueuedCallersSurviveAPausedRestart(t *testing.T) {
	f := daemonAcceptance(t)
	f.writePlugin("lanes", `{"schemaVersion":1,"name":"lanes","lanes":[{"name":"qa","concurrency":1}]}`)
	f.reloadPlugins()
	first := f.launch(testShell, "-c", `printf x >> first-runs; while [ ! -f release ]; do sleep .05; done`)
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("first-runs") })
	second := f.launch(testShell, "-c", "printf y >> second-runs; exit 7")
	f.waitJobs(2)
	lane := f.launchLane("qa", testShell, "-c", "printf z >> lane-runs; exit 9")
	f.waitJobs(3)
	laneID := f.latestTask()
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	second.stderrHas(t, "(drain active); still waiting for job")
	lane.stderrHas(t, "(drain active); still waiting for job")
	if f.fileExists("second-runs") || f.fileExists("lane-runs") {
		t.Fatal("a queued command ran while the daemon was away")
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	queueRestartFixture(t, f)
	first.wait(t, 0)
	second.stderrHas(t, "paused itself after an unclean restart")
	lane.stderrHas(t, "paused itself after an unclean restart")
	task, err := f.gate.Task(laneID)
	name, _, statusErr := TaskStatus(task)
	if err != nil || statusErr != nil || name != "Queued" || f.queueStatus() != "Paused" || f.fileExists("lane-runs") || f.fileExists("second-runs") {
		t.Fatalf("the restarted queue must be paused with both jobs queued: queue=%v job=%q ran=%v/%v %v %v", f.queueStatus(), name, f.fileExists("second-runs"), f.fileExists("lane-runs"), err, statusErr)
	}
	second.stillRunning(t)
	lane.stillRunning(t)
	undrain := f.cli("undrain")
	undrain.wait(t, 0)
	if !strings.Contains(undrain.errors.String(), "paused itself after an unclean restart and is resumed") {
		t.Fatalf("undrain must say it ended the restart pause: %q", undrain.errors.String())
	}
	second.wait(t, 7)
	if notices := second.errors.String(); strings.Contains(notices, "outside the queue") {
		t.Fatalf("the default-lane job must run in the queue: %q", notices)
	}
	lane.wait(t, 9)
	if notices := lane.errors.String(); strings.Contains(notices, "outside the queue") {
		t.Fatalf("a lane job must run in the queue: %q", notices)
	}
	for file, want := range map[string]string{"first-runs": "x", "second-runs": "y", "lane-runs": "z"} {
		if got := readText(t, filepath.Join(f.root, file)); got != want {
			t.Fatalf("%s: the command must run exactly once: %q", file, got)
		}
	}
}

func TestRealDaemonDrainKeepsAWorkerWaitingForTheSlotAcrossRestart(t *testing.T) {
	f := daemonAcceptance(t)
	if err := os.Mkdir(f.gate.Slot, 0o700); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(f.gate.Slot, "owner")
	if err := os.WriteFile(owner, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := f.launch(testShell, "-c", "printf x >> ran; exit 8")
	f.waitJobs(1)
	id := f.taskIDs()[0]
	fixtureUntil(t, 8*time.Second, func() bool {
		receipt, err := f.gate.Receipt(id)
		return err == nil && receipt != nil && receipt["pgid"] == nil
	})
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	client.stderrHas(t, "(drain active); still waiting for job")
	if f.fileExists("ran") {
		t.Fatal("the command ran while the external owner held the slot")
	}
	queueRestartFixture(t, f)
	if err := os.Remove(owner); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.gate.Slot); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 8)
	if readText(t, filepath.Join(f.root, "ran")) != "x" {
		t.Fatal("the command did not run exactly once")
	}
}

func TestRealDaemonUndrainRefusesWhileTheDaemonIsAway(t *testing.T) {
	f := daemonAcceptance(t)
	f.cli("drain").wait(t, 0)
	f.stopDaemon()
	refused := f.cli("undrain")
	refused.wait(t, 1)
	if !drainHolds(f.gate) || !strings.Contains(refused.errors.String(), "--force") {
		t.Fatalf("undrain must keep the drain and say how to force it: %q", refused.errors.String())
	}
	f.cli("undrain", "--force").wait(t, 0)
	if drainHolds(f.gate) {
		t.Fatal("--force kept the drain")
	}
}

func TestRealDaemonDrainWaitLostDaemonNamesTheOpenDrain(t *testing.T) {
	f := daemonAcceptance(t)
	job := f.launch(testShell, "-c", "while [ ! -f release ]; do sleep .05; done")
	f.waitJobs(1)
	waiter := f.cli("drain", "--wait")
	waiter.stderrHas(t, "waiting for the queue to empty")
	f.stopDaemon()
	waiter.wait(t, 125)
	if !strings.Contains(waiter.errors.String(), "intake stays closed until") || !strings.Contains(waiter.errors.String(), "agent-heavy undrain") {
		t.Fatalf("message: %q", waiter.errors.String())
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	queueRestartFixture(t, f)
	job.wait(t, 0)
}

func TestRealDaemonIdleReportsTheDrainWaitCondition(t *testing.T) {
	f := daemonAcceptance(t)
	idle := func(want string) {
		t.Helper()
		if got := f.cli("idle", "--json").wait(t, 0); got != want+"\n" {
			t.Fatalf("idle: %q want %q", got, want)
		}
	}
	idle(`{"cleanupPending":0,"idle":true,"unfinished":0}`)
	job := f.launch(testShell, "-c", "while [ ! -f release ]; do sleep .05; done")
	f.waitJobs(1)
	// A running job holds its own receipt, so only idle and unfinished are fixed.
	if got := f.cli("idle", "--json").wait(t, 0); !strings.Contains(got, `"idle":false,"unfinished":1}`) {
		t.Fatalf("running job: %q", got)
	}
	if err := os.WriteFile(filepath.Join(f.root, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	job.wait(t, 0)
	f.cli("drain", "--wait").wait(t, 0)
	// A Done task is not enough while its cleanup receipt remains.
	mustWrite(t, f.gate.ReceiptPath(999), Object{"task_id": 999, "token": token()})
	idle(`{"cleanupPending":1,"idle":false,"unfinished":0}`)
	if err := os.Remove(f.gate.ReceiptPath(999)); err != nil {
		t.Fatal(err)
	}
	idle(`{"cleanupPending":0,"idle":true,"unfinished":0}`)
	f.cli("idle").wait(t, exitUsage) // a usage error, not a queue failure
	f.stopDaemon()
	if out := f.cli("idle", "--json").wait(t, 125); out != "" {
		t.Fatalf("a failed check printed %q", out)
	}
}

// A lost response that a refusal later proves uncommitted leaves nothing behind.
func TestLostThenRefusedDirectRunsOnceWithNoJob(t *testing.T) {
	f := daemonAcceptance(t)
	g := proxySubmit(f, func(attempt int, payload Object) (Object, error) {
		if attempt == 1 {
			holdDrain(t, f.gate)
			return nil, errQueueTransportUnavailable
		}
		return f.gate.QueueControl("submit", payload)
	})
	code, err := RunInLaneOnDrain(g, countedCommand(f.root), "", "", drainDirect)
	if code != 6 || err != nil {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got := readText(t, filepath.Join(f.root, "count")); got != "run\n" || len(f.taskIDs()) != 0 || len(leftovers(f.gate)) != 0 {
		t.Fatalf("executions=%q jobs=%v left=%v", got, f.taskIDs(), leftovers(f.gate))
	}
}

// The daemon refuses a real submission and the caller waits: its files must
// survive the wait, because the same token is submitted after the drain.
func TestRefusedSubmitKeepsItsFilesForTheRetry(t *testing.T) {
	f := daemonAcceptance(t)
	g := proxySubmit(f, func(attempt int, payload Object) (Object, error) {
		if attempt == 1 {
			holdDrain(t, f.gate)
		}
		return f.gate.QueueControl("submit", payload)
	})
	stderr := captureStderr(t)
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := RunInLaneOnDrain(g, countedCommand(f.root), "", "", drainWait)
		done <- result{code, err}
	}()
	waitForText(t, stderr, "no job created yet")
	if ids := f.taskIDs(); len(ids) != 0 {
		t.Fatalf("job during refusal: %v", ids)
	}
	f.cli("undrain").wait(t, 0)
	select {
	case got := <-done:
		if got.code != 6 || got.err != nil {
			t.Fatalf("code=%d err=%v stderr=%q", got.code, got.err, stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("caller did not finish after undrain")
	}
	if got := readText(t, filepath.Join(f.root, "count")); got != "run\n" {
		t.Fatalf("executions: %q", got)
	}
}
func TestDrainUntilFailsClosed(t *testing.T) {
	g := testGate(t)
	path := drainPath(g)
	if _, draining, err := drainUntil(g); draining || err != nil {
		t.Fatalf("missing file: %v %v", draining, err)
	}
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	mustWrite(t, path, Object{"until": future.Format(time.RFC3339)})
	if until, draining, err := drainUntil(g); !draining || err != nil || !until.Equal(future) {
		t.Fatalf("active drain: %v %v %v", until, draining, err)
	}
	mustWrite(t, path, Object{"until": time.Now().UTC().Add(-time.Second).Format(time.RFC3339)})
	if _, draining, err := drainUntil(g); draining || err != nil {
		t.Fatalf("past expiry must mean not draining: %v %v", draining, err)
	}
	for _, value := range []Object{{}, {"until": "tomorrow"}, {"until": 5}, {"until": future.Format(time.RFC3339), "extra": true}} {
		mustWrite(t, path, value)
		if _, draining, err := drainUntil(g); err == nil || draining {
			t.Errorf("accepted %v", value)
		}
		if drainHolds(g) {
			t.Errorf("an invalid file must not extend a wait: %v", value)
		}
	}
	mustWrite(t, path, Object{"until": future.Format(time.RFC3339)})
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := drainUntil(g); err == nil {
		t.Fatal("accepted a readable drain file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(g.State, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := drainUntil(g); err == nil {
		t.Fatal("followed a symlink")
	}
	if _, err := RunInLaneOnDrain(g, []string{testTrue}, "", "", drainWait); err == nil {
		t.Fatal("run went ahead on an unsafe drain file")
	}
}
func TestCancelQueuedOperationOnlyTouchesWhatHasNotStarted(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	insert := func(id int, phase, attempt, state string) {
		value := fmt.Sprintf("%032x", id+1)
		task := Object{"token": value, "priority": 0, "created_at": queueNow(), "status": Object{state: Object{}}, "logPath": filepath.Join(d.g.State, "logs", strconv.Itoa(id)+".log")}
		data, err := queueJSON(task)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.store.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase) VALUES(?,?,?,?,?)", id, value, data, attempt, phase); err != nil {
			t.Fatal(err)
		}
	}
	held := acquireTestLease(t, d, "qa", nil)
	queuedLease := acquireTestLease(t, d, "qa", nil)
	// Grant the first lease before any command exists for the tick to start.
	if err := d.tick(); err != nil {
		t.Fatal(err)
	}
	if state := leaseState(t, d, held)["state"]; state != "held" {
		t.Fatalf("lease fixtures: %v", state)
	}
	insert(10, "running", strings.Repeat("a", 32), "Running")
	insert(11, "starting", strings.Repeat("b", 32), "Running")
	insert(12, "queued", "", "Queued")
	insert(13, "queued", "", "Stashed")
	result, err := d.control("cancel-queued", nil)
	if err != nil || mustInteger(result["cancelled"]) != 3 {
		t.Fatalf("cancel-queued: %v %v", result, err)
	}
	for _, id := range []int{12, 13} {
		j, err := d.store.job(id)
		if err != nil || j.phase != "outcome" || !j.outcome.Valid || j.outcome.Int64 != 130 || !boolean(j.task["cancelled"]) {
			t.Fatalf("queued job %d: %+v %v", id, j, err)
		}
	}
	for id, phase := range map[int]string{10: "running", 11: "starting"} {
		j, err := d.store.job(id)
		if err != nil || j.phase != phase || boolean(j.task["cancelled"]) {
			t.Fatalf("started job %d was touched: %+v %v", id, j, err)
		}
	}
	if state := leaseState(t, d, queuedLease)["state"]; state != "dropped" {
		t.Fatalf("queued lease: %v", state)
	}
	if state := leaseState(t, d, held)["state"]; state != "held" {
		t.Fatalf("held lease: %v", state)
	}
	if again, err := d.control("cancel-queued", nil); err != nil || mustInteger(again["cancelled"]) != 0 {
		t.Fatalf("second pass: %v %v", again, err)
	}
}

func TestRetriedTokenKeepsItsJobAfterTheLaneIsRemoved(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	value := strings.Repeat("c", 32)
	task := Object{"token": value, "priority": 0, "lane": "gone", "created_at": queueNow(), "status": Object{"Queued": Object{}}, "logPath": filepath.Join(d.g.State, "logs", "7.log")}
	data, err := queueJSON(task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.store.db.Exec("INSERT INTO queue_jobs(id,token,task,attempt,phase) VALUES(7,?,?,'','queued')", value, data); err != nil {
		t.Fatal(err)
	}
	result, err := d.control("submit-lane", Object{"token": value, "lane": "gone"})
	if err != nil || mustInteger(result["id"]) != 7 {
		t.Fatalf("a retried token must return its original identity: %v %v", result, err)
	}
	if _, err = d.control("submit-lane", Object{"token": strings.Repeat("d", 32), "lane": "gone"}); !errors.Is(err, errQueueUnknownLane) {
		t.Fatalf("a new token for an unknown lane: %v", err)
	}
}

// A retried lease token finds its lease during a drain; only a new token is refused.
func TestRetriedLeaseTokenKeepsItsLeaseDuringADrain(t *testing.T) {
	d, _ := laneDaemon(t, 8, map[string]string{"qa": laneManifest("qa", `{"name":"qa","concurrency":1}`)})
	payload := Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}
	first, err := d.control("lease-acquire", payload)
	if err != nil {
		t.Fatal(err)
	}
	holdDrain(t, d.g)
	again, err := d.control("lease-acquire", payload)
	if err != nil || mustInteger(again["id"]) != mustInteger(first["id"]) {
		t.Fatalf("retry: %v %v", again, err)
	}
	if _, err := d.control("lease-acquire", Object{"token": token(), "lane": "qa", "ownerPid": os.Getpid()}); !errors.Is(err, errQueueDraining) {
		t.Fatalf("new token: %v", err)
	}
}

// The submit commits, its response is lost and a drain begins. Every policy must
// find the committed job through its token, so the command runs in it once.
func TestCommittedSubmitWithALostResponseAttachesOnce(t *testing.T) {
	for _, policy := range []string{drainWait, drainFail, drainDirect} {
		t.Run(policy, func(t *testing.T) {
			f := daemonAcceptance(t)
			g := proxySubmit(f, func(attempt int, payload Object) (Object, error) {
				result, err := f.gate.QueueControl("submit", payload)
				if attempt > 1 {
					return result, err
				}
				if err != nil {
					t.Errorf("commit: %v", err)
				}
				holdDrain(t, f.gate)
				return nil, errQueueTransportUnavailable
			})
			stderr := captureStderr(t)
			code, err := RunInLaneOnDrain(g, countedCommand(f.root), "", "", policy)
			if code != 6 || err != nil {
				t.Fatalf("code=%d err=%v", code, err)
			}
			if got := readText(t, filepath.Join(f.root, "count")); got != "run\n" {
				t.Fatalf("executions: %q", got)
			}
			if ids := f.taskIDs(); len(ids) != 1 || strings.Contains(stderr.String(), "outside the queue") {
				t.Fatalf("jobs=%v stderr=%q", ids, stderr.String())
			}
		})
	}
}
func TestRealDaemonOnDrainDirectRunsOnceOutsideTheQueue(t *testing.T) {
	f := daemonAcceptance(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.cli("drain").wait(t, 0)
	script := `echo ran >> direct; echo "${AGENT_HEAVY_STATE-unset},$GOMAXPROCS,$GOMEMLIMIT,$GOGC,$AGENT_HEAVY_ACTIVE" > env
echo ready > ready; while [ ! -f go ]; do sleep .05; done
if read -r line; then echo "$line" > stdin; fi
HOME="$2" "$1" run -- /usr/bin/true > nested.out 2>&1; echo $? > nested.code; exit 9`
	// The pipe is empty while the caller checks its input, and holds data afterwards.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	client := f.cliWithStdin(reader, "run", "--on-drain", "direct", "--", testShell, "-c", script, "fixture", executable, f.root)
	_ = reader.Close()
	fixtureUntil(t, 8*time.Second, func() bool { return f.fileExists("ready") })
	if _, err = writer.WriteString("data\n"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client.wait(t, 9)
	if readText(t, filepath.Join(f.root, "direct")) != "ran\n" {
		t.Fatal("the command did not run exactly once")
	}
	environment := strings.Split(strings.TrimSpace(readText(t, filepath.Join(f.root, "env"))), ",")
	if len(environment) != 5 || environment[0] != "unset" || environment[1] != "2" || environment[2] != "512MiB" || environment[3] != "50" || !validToken(environment[4]) {
		t.Fatalf("environment: %v", environment)
	}
	if f.fileExists("stdin") {
		t.Fatalf("direct command read the caller's stdin: %q", readText(t, filepath.Join(f.root, "stdin")))
	}
	if readText(t, filepath.Join(f.root, "nested.code")) != "125\n" || !strings.Contains(readText(t, filepath.Join(f.root, "nested.out")), "Nested") {
		t.Fatal("a nested agent-heavy must be refused inside a direct command")
	}
	if !strings.Contains(client.errors.String(), "outside the queue") {
		t.Fatalf("no notice: %q", client.errors.String())
	}
	if len(f.taskIDs()) != 0 || len(leftovers(f.gate)) != 0 {
		t.Fatalf("direct command appeared in the queue: %v %v", f.taskIDs(), leftovers(f.gate))
	}
	for _, test := range []struct {
		argv []string
		code int
	}{{[]string{testShell, "-c", "kill -9 $$"}, 137}, {[]string{"/nonexistent/tool"}, 127}, {[]string{"/etc/hosts"}, 126}} {
		f.launchOnDrain("direct", test.argv...).wait(t, test.code)
	}
	lane := f.cli("run", "--on-drain", "direct", "--lane", "qa", "--", testShell, "-c", "echo forbidden > lane-ran")
	lane.wait(t, laneExitUsage)
	if f.fileExists("lane-ran") || !strings.Contains(lane.errors.String(), "lanes protect exclusive resources") {
		t.Fatalf("direct in a lane: %q", lane.errors.String())
	}
}
