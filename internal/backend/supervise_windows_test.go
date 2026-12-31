//go:build windows

package backend

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
)

// fixtureSupervisingApp stands in for the Windows app: it joins a kill-on-close Job Object as the app does, starts
// `supervise` with a lifeline and a command channel it keeps open, and says its process ID.
func fixtureSupervisingApp(exe string) int {
	if _, err := winproc.JoinKillOnClose(); err != nil {
		fmt.Println("app error", err)
		return 1
	}
	supervise := exec.Command(exe, "supervise")
	supervise.Stdout, supervise.Stderr = io.Discard, os.Stderr
	if output := helperOutput(); output != nil {
		supervise.Stderr = output // its daemon's output and its own errors, for a failure to print
	}
	if _, err := supervise.StdinPipe(); err != nil {
		fmt.Println("app error", err)
		return 1
	}
	parent, err := lifeline.Attach(supervise)
	if err != nil {
		fmt.Println("app error", err)
		return 1
	}
	if err = supervise.Start(); err != nil {
		fmt.Println("app error", err)
		return 1
	}
	parent.Started()
	fmt.Println("supervise", supervise.Process.Pid)
	time.Sleep(10 * time.Minute)
	return 0
}

// winSupervise is a real supervise whose parent is this test: it holds the lifeline and the command pipe.
type winSupervise struct {
	*superviseLines
	cmd      *exec.Cmd
	parent   *lifeline.Parent
	commands io.WriteCloser
	exited   chan error
	stderr   bytes.Buffer
}

func (q *winQueue) supervise(extra ...string) *winSupervise {
	q.t.Helper()
	s := &winSupervise{superviseLines: newSuperviseLines(q.t), exited: make(chan error, 1)}
	s.cmd = exec.Command(q.exe, "supervise")
	s.cmd.Env = append(append([]string{}, q.environment...), extra...)
	var err error
	if s.commands, err = s.cmd.StdinPipe(); err != nil {
		q.t.Fatal(err)
	}
	stdout, err := s.cmd.StdoutPipe()
	if err != nil {
		q.t.Fatal(err)
	}
	s.cmd.Stderr = &s.stderr
	if s.parent, err = lifeline.Attach(s.cmd); err != nil {
		q.t.Fatal(err)
	}
	if err = s.cmd.Start(); err != nil {
		q.t.Fatal(err)
	}
	s.parent.Started()
	q.track(s.cmd)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var line superviseLine
			if json.Unmarshal(scanner.Bytes(), &line) == nil {
				s.add(line)
			}
		}
		s.exited <- s.cmd.Wait()
	}()
	q.t.Cleanup(func() {
		s.parent.Close()
		if q.t.Failed() {
			q.t.Logf("supervise stderr: %.4000s", s.stderr.String())
		}
	})
	return s
}

func (s *winSupervise) send(command string) {
	s.superviseLines.t.Helper()
	if _, err := io.WriteString(s.commands, command+"\n"); err != nil {
		s.superviseLines.t.Fatal(err)
	}
}

// supervise without a valid lifeline refuses to start and starts nothing.
func TestWindowsSuperviseRefusesToStartWithoutAValidLifeline(t *testing.T) {
	q := newWinQueue(t, false)
	for name, extra := range map[string][]string{"none": nil, "not a pipe handle": {lifeline.Env + "=4"}} {
		cmd := exec.Command(q.exe, "supervise")
		cmd.Env = append(append([]string{}, q.environment...), extra...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.Stdin = strings.NewReader("")
		err := cmd.Run()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 125 || !strings.Contains(stderr.String(), "lifeline") || stdout.Len() != 0 {
			t.Fatalf("%s: supervise started without a lifeline: %v %q %q", name, err, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Lstat(filepath.Join(q.gate.State, "daemon.log")); err == nil {
		t.Fatal("a refused supervise launched a helper")
	}
	if !daemonLockFree(q.gate) {
		t.Fatal("a daemon was started without a lifeline")
	}
}

// A running daemon is adopted, not duplicated.
func TestWindowsSuperviseAdoptsARunningDaemon(t *testing.T) {
	q := newWinQueue(t, false)
	q.startDaemon(q.exe)
	report, err := q.gate.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := integer(report["pid"])
	s := q.supervise()
	s.until(helperPhase(helperQueue, phaseAdopted), "adoption")
	s.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the ready state")
	for _, line := range s.history {
		if line.Helper == helperQueue && line.Phase == phaseRunning {
			t.Fatalf("a second daemon was started: %+v", line)
		}
	}
	if again, err := q.gate.QueueControl("build", nil); err != nil {
		t.Fatal(err)
	} else if got, _ := integer(again["pid"]); got != pid || !pidRunning(pid) {
		t.Fatalf("the adopted daemon %d became %d", pid, got)
	}
}

// supervise starts the helpers, answers commands and stops them on its stop command.
func TestWindowsSuperviseRunsTheHelpersAndStopsOnCommand(t *testing.T) {
	q := newWinQueue(t, false)
	s := q.supervise()
	s.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the queue to answer")
	queue := s.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	s.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	if !pidRunning(queue.PID) || daemonLockFree(q.gate) {
		t.Fatal("the daemon does not hold its lock")
	}
	s.send(`{"command":"stop"}`)
	s.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the stop")
	select {
	case err := <-s.exited:
		if err != nil {
			t.Fatalf("supervise: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("supervise did not exit")
	}
	winUntil(t, 20*time.Second, "the daemon to be gone", func() bool { return !pidRunning(queue.PID) && daemonLockFree(q.gate) })
}

// buildAgentHeavy builds the real program with a build number linked in, as the release pipeline does.
func buildAgentHeavy(t *testing.T, path string, build int) {
	t.Helper()
	cmd := exec.Command("go", "build", "-p", "2", "-trimpath", "-ldflags", "-X github.com/Dunky13/agent-job-queue/internal/buildinfo.build="+strconv.Itoa(build), "-o", path, "./cmd/agent-heavy")
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building build %d: %v\n%s", build, err, out)
	}
}

// Acceptance (spec WP6b and WP12): a daemon of build N still running from the image the installer renamed is adopted by
// the new app's supervise of build N+1, never duplicated, whatever the difference in builds.
func TestWindowsSuperviseAdoptsADaemonRunningFromARenamedImage(t *testing.T) {
	q := newWinQueue(t, false)
	directory := filepath.Join(q.root, "install")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	heavy := filepath.Join(directory, "agent-heavy.exe")
	buildAgentHeavy(t, heavy, 1)
	old := q.startDaemon(heavy)
	// The installer's step: rename the running image, then write the new build under the original name.
	renamed := filepath.Join(directory, "agent-heavy.old-5d41402a.exe")
	if err := wintest.RenameImage(heavy, renamed); err != nil {
		t.Fatalf("the running daemon's image was not renamable: %v", err)
	}
	buildAgentHeavy(t, heavy, 2)
	if executable, err := installProcessExecutable(old.pid); err != nil || !samePath(executable, renamed) {
		t.Fatalf("the old daemon runs %q, %v; want %q", executable, err, renamed)
	}
	for path, want := range map[string]string{renamed: "1", heavy: "2"} {
		if out, err := exec.Command(path, "version", "--build").Output(); err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("%s is build %q, %v; want %s", path, out, err, want)
		}
	}
	// Setup does not stand in the way of the adoption below: the old daemon answers, so supervise adopts it, and `setup next` has nothing to say about its lock
	// (ADR 0014). Were it not adoptable, the same holder (its image renamed, its parent alive here) would be a holder that is not ours.
	windowsInstallHook(t, &daemonServes, func() bool { _, err := q.gate.QueueControl("build", nil); return err == nil })
	if locks := windowsSetupLocks(directory, q.gate.State); len(locks) != 0 {
		t.Fatalf("setup stands in the way of adopting a daemon that answers: %+v", locks)
	}
	windowsInstallHook(t, &daemonServes, func() bool { return false })
	if locks := windowsSetupLocks(directory, q.gate.State); len(locks) != 1 || locks[0].refusal == nil {
		t.Fatalf("the same holder with nothing answering gives %+v", locks)
	}
	q.exe = heavy // the new app's supervise runs the new image
	s := q.supervise()
	s.until(helperPhase(helperQueue, phaseAdopted), "adoption of the old daemon")
	s.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the ready state")
	for _, line := range s.history {
		if line.Helper == helperQueue && line.Phase == phaseRunning {
			t.Fatalf("a second daemon was started beside the exiting one: %+v", line)
		}
	}
	report, err := q.gate.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := integer(report["pid"]); got != old.pid || !pidRunning(old.pid) {
		t.Fatalf("the answering daemon is %d, not the old one %d", got, old.pid)
	}
}

// Acceptance: killing the app makes every helper exit while queue jobs keep running.
func TestWindowsKillingTheAppEndsEveryHelperWhileJobsKeepRunning(t *testing.T) {
	q := newWinQueue(t, false)
	app := exec.Command(q.exe, "fixture-supervising-app", q.exe)
	app.Env = q.environment
	out, err := app.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = app.Start(); err != nil {
		t.Fatal(err)
	}
	q.track(app)
	var supervisePID int
	if _, err = fmt.Fscanf(bufio.NewReader(out), "supervise %d\n", &supervisePID); err != nil {
		t.Fatalf("the app said nothing: %v", err)
	}
	q.waitDaemon()
	q.hold()
	pid := q.waitStarted()
	id := q.onlyTask()
	watch := q.watchJob(id, pid)
	watch.report("before the app was killed")
	if err = app.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	winUntil(t, 30*time.Second, "supervise and the daemon ending with the app", func() bool {
		_, snapshotErr := q.gate.Snapshot()
		return !pidRunning(supervisePID) && snapshotErr != nil && daemonLockFree(q.gate)
	})
	watch.report("after the helpers ended")
	if !pidRunning(pid) {
		t.Fatal("the queue job died with the app")
	}
	q.startDaemon(q.exe)
	q.cancel(id)
	winUntil(t, 20*time.Second, "the command receiving CTRL_BREAK", func() bool { return q.mark("interrupted") })
	q.waitDone(id)
}

// Acceptance: with a changed build on disk supervise never launches agent-remote serve, and does once it matches.
func TestWindowsSuperviseNeverLaunchesAPhoneServiceWhoseBuildChanged(t *testing.T) {
	q := newWinQueue(t, false)
	dir := t.TempDir()
	remote := copyExecutable(t, dir, "agent-remote.exe")
	setBuild := func(build string) {
		if err := os.WriteFile(filepath.Join(dir, "build"), []byte(build+"\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	launches := func() int {
		raw, _ := os.ReadFile(filepath.Join(dir, "launches"))
		return strings.Count(string(raw), "launched")
	}
	setBuild("7")
	s := q.supervise("AGENT_HEAVY_TEST_REMOTE=" + remote)
	s.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	s.send(`{"command":"phone-access","enabled":true}`)
	failed := s.until(func(l superviseLine) bool { return l.Helper == helperRemote && l.Phase == phaseFailed }, "the refusal")
	if !strings.Contains(failed.Reason, "build 7") || !strings.Contains(failed.Reason, "update gate") {
		t.Fatalf("the refusal does not say why: %q", failed.Reason)
	}
	if launches() != 0 {
		t.Fatal("a phone service of another build was launched")
	}
	s.fresh()
	setBuild("0")
	s.send(`{"command":"retry"}`)
	s.until(helperPhase(helperRemote, phaseRunning), "the phone service, once the builds match")
	winUntil(t, 20*time.Second, "the phone service launching", func() bool { return launches() == 1 })
}

// With no daemon the gate does not wait for one, and setup next, run from a copy that is not in the installer's folder, asks
// about that instead of saying "none".
func TestWindowsUpdateGateWithNoDaemonAndSetupNext(t *testing.T) {
	q := newWinQueue(t, false)
	cmd := exec.Command(q.exe, "update-gate", "run", "--json")
	cmd.Env = q.environment
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v %s", err, errs.String())
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out.String(), "\r\n", "\n")), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"phase":"ready"`) || !strings.Contains(lines[1], `"adoptable":false`) {
		t.Fatalf("progress:\n%s", out.String())
	}
	next := exec.Command(q.exe, "setup", "next", "--json")
	next.Env = q.environment
	var nextOut, nextErr bytes.Buffer
	next.Stdout, next.Stderr = &nextOut, &nextErr
	if err := next.Run(); err != nil || nextErr.Len() != 0 {
		t.Fatalf("setup next on Windows: %v %q", err, nextErr.String())
	}
	if !strings.HasPrefix(nextOut.String(), `{"schemaVersion":1,"action":"ask","reason":"Agent Queue is not where its installer puts it","issues":[{"id":"app-location"`) {
		t.Fatalf("setup next from a copy outside the installer's folder: %q", nextOut.String())
	}
}

func TestWindowsSetupNextUsageErrorsAreNotTheUnavailableAnswer(t *testing.T) {
	q := newWinQueue(t, false)
	next := exec.Command(q.exe, "setup", "next", "--yaml")
	next.Env = q.environment
	err := next.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
		t.Fatalf("a bad setup next command line: %v", err)
	}
}
