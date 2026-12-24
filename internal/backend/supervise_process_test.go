//go:build unix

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
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
)

// These tests run the real `supervise` with real daemons, a test parent standing in for the app, and
// private state. On Linux and macOS alike the test binary is agent-heavy (queue_test.go's TestMain).

// superviseWorld is a private home with a private queue state directory.
type superviseWorld struct {
	t     *testing.T
	home  string
	state string
	env   []string
}

func newSuperviseWorld(t *testing.T) *superviseWorld {
	t.Helper()
	// A short name: unix socket paths are limited to about 100 bytes.
	home, err := os.MkdirTemp("/tmp", "aqs")
	if err != nil {
		t.Fatal(err)
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	// A state directory other than the fixed layout makes this its own queue: its socket is <state>/run
	// (ADR 0016), so no test needs /run/user, and it reaches the workers through the override allowlist.
	state := filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HEAVY_STATE", state)
	for _, name := range []string{"AGENT_HEAVY_CONFIG", "AGENT_HEAVY_LEGACY_SLOT", "AGENT_HEAVY_ACTIVE", "AGENT_HEAVY_TEST_REMOTE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	return &superviseWorld{t: t, home: home, state: state,
		env: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "AGENT_HEAVY_STATE=" + state}}
}

func (w *superviseWorld) command(extra []string, args ...string) *exec.Cmd {
	command := exec.Command(os.Args[0], args...)
	command.Env = append(append([]string{}, w.env...), extra...)
	return command
}

func (w *superviseWorld) locked(name string) bool {
	busy, err := installInspectLock(w.state, name)
	return err == nil && busy
}

func (w *superviseWorld) free(name string) bool {
	busy, err := installInspectLock(w.state, name)
	return err == nil && !busy
}

// superviseProcess is a real supervise whose parent is this test: it holds the lifeline and the command pipe.
type superviseProcess struct {
	*superviseLines
	cmd      *exec.Cmd
	life     *lifeline.Parent
	commands io.WriteCloser
	exited   chan error
	stderr   bytes.Buffer
}

func (w *superviseWorld) supervise(extra ...string) *superviseProcess {
	w.t.Helper()
	p := &superviseProcess{superviseLines: newSuperviseLines(w.t), exited: make(chan error, 1)}
	p.cmd = w.command(extra, "supervise")
	var err error
	if p.commands, err = p.cmd.StdinPipe(); err != nil {
		w.t.Fatal(err)
	}
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	p.cmd.Stderr = &p.stderr
	if p.life, err = lifeline.Attach(p.cmd); err != nil {
		w.t.Fatal(err)
	}
	if err = p.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	p.life.Started()
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var line superviseLine
			if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
				w.t.Errorf("status line %q: %v", scanner.Text(), err)
				continue
			}
			p.add(line)
		}
		p.exited <- p.cmd.Wait()
	}()
	w.t.Cleanup(func() {
		p.life.Close()
		select {
		case err := <-p.exited:
			p.exited <- err
		case <-time.After(30 * time.Second):
			_ = p.cmd.Process.Kill()
		}
		if w.t.Failed() {
			w.t.Logf("supervise stderr: %.4000s", p.stderr.String())
		}
	})
	return p
}

func (p *superviseProcess) send(command string) {
	p.superviseLines.t.Helper()
	if _, err := io.WriteString(p.commands, command+"\n"); err != nil {
		p.superviseLines.t.Fatal(err)
	}
}

func (p *superviseProcess) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-p.exited:
		p.exited <- err
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("supervise did not exit")
		return nil
	}
}

func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestSuperviseRefusesToStartWithoutAValidLifeline(t *testing.T) {
	w := newSuperviseWorld(t)
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer readEnd.Close()
	defer writeEnd.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for name, setup := range map[string]func(*exec.Cmd){
		"no lifeline":   func(*exec.Cmd) {},
		"not a pipe":    func(c *exec.Cmd) { c.Env = append(c.Env, lifeline.Env+"=3"); c.ExtraFiles = []*os.File{null} },
		"the write end": func(c *exec.Cmd) { c.Env = append(c.Env, lifeline.Env+"=3"); c.ExtraFiles = []*os.File{writeEnd} },
		"another descriptor": func(c *exec.Cmd) {
			c.Env = append(c.Env, lifeline.Env+"=4")
			c.ExtraFiles = []*os.File{readEnd, readEnd}
		},
	} {
		t.Run(name, func(t *testing.T) {
			command := w.command(nil, "supervise")
			setup(command)
			command.Stdin = strings.NewReader("")
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			done := make(chan error, 1)
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			go func() { done <- command.Wait() }()
			select {
			case err := <-done:
				var exit *exec.ExitError
				if err == nil || !strings.Contains(stderr.String(), "lifeline") {
					t.Fatalf("supervise started without a lifeline: %v %q", err, stderr.String())
				} else if exit, _ = err.(*exec.ExitError); exit == nil || exit.ExitCode() != 125 {
					t.Fatalf("exit %v", err)
				}
			case <-time.After(20 * time.Second):
				_ = command.Process.Kill()
				t.Fatal("supervise ran without a lifeline")
			}
			if stdout.Len() != 0 {
				t.Fatalf("a refused supervise reported %q", stdout.String())
			}
			if !w.free("queue-daemon.lock") {
				t.Fatal("a daemon was started without a lifeline")
			}
			if _, err := os.Lstat(filepath.Join(w.state, "daemon.log")); err == nil {
				t.Fatal("a refused supervise launched a helper")
			}
		})
	}
}

func TestSuperviseRunsTheHelpersAndStopsOnCommand(t *testing.T) {
	w := newSuperviseWorld(t)
	p := w.supervise()
	p.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the queue to answer")
	queue := p.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	p.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	if queue.PID == 0 || !processAlive(queue.PID) {
		t.Fatalf("the daemon %d is not running", queue.PID)
	}
	// "running" says the helper's process started (ADR 0014), not that it holds its lock. The daemon's is held by the time the
	// queue answers ("ready"); only the scheduler takes its lock a moment later, after its own start-up. So the locks are
	// waited for, as in the tests below.
	defer func() {
		if t.Failed() {
			t.Logf("the helpers do not hold their locks: queue-daemon.lock held=%v, resource-controller.lock held=%v", w.locked("queue-daemon.lock"), w.locked("resource-controller.lock"))
			for _, name := range []string{"daemon.log", "resources.log"} {
				raw, _ := os.ReadFile(filepath.Join(w.state, name))
				t.Logf("%s: %.3000s", name, raw)
			}
		}
	}()
	fixtureUntil(t, 30*time.Second, func() bool { return w.locked("queue-daemon.lock") && w.locked("resource-controller.lock") })
	// Both helpers log privately in the state directory.
	for _, name := range []string{"daemon.log", "resources.log"} {
		info, err := os.Lstat(filepath.Join(w.state, name))
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s: %v %v", name, info, err)
		}
	}
	p.fresh()
	p.send(`{"command":"stop"}`)
	p.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the stop")
	if err := p.wait(t); err != nil {
		t.Fatalf("supervise: %v", err)
	}
	if !w.free("queue-daemon.lock") || !w.free("resource-controller.lock") {
		t.Fatal("a helper outlived the graceful stop")
	}
	if processAlive(queue.PID) {
		t.Fatal("the daemon outlived the graceful stop")
	}
}

func TestSuperviseEndsWhenTheCommandChannelCloses(t *testing.T) {
	w := newSuperviseWorld(t)
	p := w.supervise()
	p.until(helperPhase(helperQueue, phaseRunning), "the daemon")
	if err := p.commands.Close(); err != nil {
		t.Fatal(err)
	}
	p.until(func(l superviseLine) bool { return l.Type == "stopped" }, "the stop")
	if err := p.wait(t); err != nil {
		t.Fatal(err)
	}
	if !w.free("queue-daemon.lock") {
		t.Fatal("the daemon outlived its supervisor")
	}
}

// startParent runs the test parent that stands in for the app in a process of its own, so a test can kill it.
func (w *superviseWorld) startParent(extra ...string) (*exec.Cmd, int) {
	w.t.Helper()
	parent := w.command(extra, fixtureSupervisingApp, os.Args[0])
	stdout, err := parent.StdoutPipe()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		w.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = parent.Wait(); close(done) }()
	w.t.Cleanup(func() {
		_ = parent.Process.Kill()
		<-done
	})
	var pid int
	if _, err := fmt.Fscanf(bufio.NewReader(stdout), "supervise %d\n", &pid); err != nil {
		w.t.Fatal("the test parent did not start supervise", err)
	}
	return parent, pid
}

// Acceptance (spec WP6b): killing the parent with SIGKILL makes every helper exit while queue jobs keep running.
func TestKillingTheParentEndsEveryHelperWhileJobsKeepRunning(t *testing.T) {
	w := newSuperviseWorld(t)
	parent, supervisePID := w.startParent()
	fixtureUntil(t, 30*time.Second, func() bool { return w.locked("queue-daemon.lock") && w.locked("resource-controller.lock") })
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	// The daemon holds its lock before it serves.
	fixtureUntil(t, 30*time.Second, func() bool { _, err := g.QueueControl("build", nil); return err == nil })
	started, release, pidFile := filepath.Join(w.home, "started"), filepath.Join(w.home, "release"), filepath.Join(w.home, "worker.pid")
	job := w.command(nil, "run", "--label", "Survives the app", "--", "/bin/sh", "-c",
		`echo $$ > "$3"; touch "$1"; while [ ! -f "$2" ]; do sleep .05; done`, "fixture", started, release, pidFile)
	var jobOutput bytes.Buffer
	job.Stdout, job.Stderr = &jobOutput, &jobOutput
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	jobDone := make(chan error, 1)
	go func() { jobDone <- job.Wait() }()
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0o600)
		select {
		case <-jobDone:
		case <-time.After(20 * time.Second):
			_ = job.Process.Kill()
		}
	})
	defer func() {
		if t.Failed() {
			t.Logf("queue job output: %.3000s", jobOutput.String())
			for _, name := range []string{"daemon.log", "resources.log"} {
				raw, _ := os.ReadFile(filepath.Join(w.state, name))
				t.Logf("%s: %.3000s", name, raw)
			}
		}
	}()
	fixtureUntil(t, 30*time.Second, func() bool { _, err := os.Stat(started); return err == nil })
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	// The app dies without a chance to clean up.
	if err := parent.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool {
		return !processAlive(supervisePID) && w.free("queue-daemon.lock") && w.free("resource-controller.lock")
	})
	if !processAlive(worker) {
		t.Fatal("the queue job ended with the app")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool { return !processAlive(worker) })
}

// Acceptance: a running daemon is adopted, not duplicated.
func TestSuperviseAdoptsARunningDaemon(t *testing.T) {
	w := newSuperviseWorld(t)
	daemon := w.command(nil, "daemon")
	var daemonOutput bytes.Buffer
	daemon.Stdout, daemon.Stderr = &daemonOutput, &daemonOutput
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- daemon.Wait() }()
	t.Cleanup(func() {
		_ = daemon.Process.Signal(syscall.SIGTERM)
		select {
		case <-daemonDone:
		case <-time.After(20 * time.Second):
			_ = daemon.Process.Kill()
		}
		if t.Failed() {
			t.Logf("daemon output: %.3000s", daemonOutput.String())
		}
	})
	fixtureUntil(t, 30*time.Second, func() bool { return w.locked("queue-daemon.lock") })
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool { _, err := g.QueueControl("build", nil); return err == nil })
	report, err := g.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := integer(report["pid"])

	p := w.supervise()
	p.until(helperPhase(helperQueue, phaseAdopted), "adoption")
	p.until(func(l superviseLine) bool { return l.Type == "startup" && l.State == "ready" }, "the ready state")
	p.until(helperPhase(helperResources, phaseRunning), "the scheduler")
	for _, line := range p.history {
		if line.Helper == helperQueue && line.Phase == phaseRunning {
			t.Fatalf("a second daemon was started: %+v", line)
		}
	}
	if report, err = g.QueueControl("build", nil); err != nil {
		t.Fatal(err)
	} else if again, _ := integer(report["pid"]); again != pid || !processAlive(pid) {
		t.Fatalf("the adopted daemon %d was replaced by %d", pid, again)
	}
	if _, err := os.Lstat(filepath.Join(w.state, "daemon.log")); err == nil {
		t.Fatal("supervise launched a daemon it should have adopted")
	}
	// Stopping supervise leaves the adopted daemon, which is not its child, running.
	p.send(`{"command":"stop"}`)
	if err := p.wait(t); err != nil {
		t.Fatal(err)
	}
	if !processAlive(pid) {
		t.Fatal("stopping supervise ended a daemon it adopted")
	}
}

// fakeRemote is a stand-in for agent-remote on disk: `version --build` prints what the test says, and
// `serve` records that it was launched and then waits.
func fakeRemote(t *testing.T, dir string, build int) (path string, setBuild func(int), launches func() int) {
	t.Helper()
	path = filepath.Join(dir, "agent-remote")
	buildFile, launchFile := filepath.Join(dir, "build"), filepath.Join(dir, "launches")
	script := `#!/bin/sh
dir=$(dirname "$0")
case "$1" in
  version) cat "$dir/build" ;;
  serve) echo launched >> "$dir/launches"; exec sleep 600 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	setBuild = func(build int) {
		if err := os.WriteFile(buildFile, []byte(strconv.Itoa(build)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setBuild(build)
	launches = func() int {
		raw, _ := os.ReadFile(launchFile)
		return strings.Count(string(raw), "launched")
	}
	return path, setBuild, launches
}

// Acceptance: with a changed build on disk, supervise never launches or relaunches agent-remote serve.
func TestSuperviseNeverLaunchesAPhoneServiceWhoseBuildChanged(t *testing.T) {
	w := newSuperviseWorld(t)
	remote, setBuild, launches := fakeRemote(t, t.TempDir(), 7)
	configDirectory := filepath.Join(w.home, ".config/agent-heavy")
	if err := os.MkdirAll(configDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDirectory, "remote.json"), []byte(`{"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The supervisor is build 0, as every test binary is; the file on disk is build 7.
	p := w.supervise("AGENT_HEAVY_TEST_REMOTE=" + remote)
	failed := p.until(func(l superviseLine) bool { return l.Helper == helperRemote && l.Phase == phaseFailed }, "the refusal")
	if !strings.Contains(failed.Reason, "build 7") || !strings.Contains(failed.Reason, "update gate") {
		t.Fatalf("the refusal does not say why: %q", failed.Reason)
	}
	p.until(helperPhase(helperQueue, phaseRunning), "the daemon, which runs this supervisor's own image")
	if launches() != 0 {
		t.Fatal("a phone service of another build was launched")
	}
	// The same build launches it.
	p.fresh()
	setBuild(0)
	p.send(`{"command":"retry"}`)
	running := p.until(helperPhase(helperRemote, phaseRunning), "the phone service, once the builds match")
	fixtureUntil(t, 20*time.Second, func() bool { return launches() == 1 })
	// A build that changes while it runs stops its restarts: kill it and see it refused, not relaunched.
	setBuild(8)
	p.fresh()
	if err := syscall.Kill(running.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	p.until(helperPhase(helperRemote, phaseWaiting), "the throttle wait after the kill")
	p.send(`{"command":"retry"}`)
	p.until(func(l superviseLine) bool {
		return l.Helper == helperRemote && l.Phase == phaseFailed && strings.Contains(l.Reason, "build 8")
	}, "the refused relaunch")
	if launches() != 1 {
		t.Fatalf("a changed build was relaunched: %d launches", launches())
	}
}

// The app can die before it reads a status line: the write fails with EPIPE instead of killing supervise with
// SIGPIPE before it has stopped its helpers.
func TestSuperviseStopsItsHelpersWhenTheAppStoppedReadingItsStatus(t *testing.T) {
	w := newSuperviseWorld(t)
	cmd := w.command(nil, "supervise")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	life, err := lifeline.Attach(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	life.Started()
	reader := bufio.NewReader(stdout)
	if _, err = reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool { return w.locked("queue-daemon.lock") })
	stdout.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	_ = stdin.Close() // end of the command channel is the graceful stop; the status it writes has no reader
	select {
	case err = <-done:
		if err != nil {
			t.Fatalf("supervise ended badly (SIGPIPE?): %v", err)
		}
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("supervise did not stop")
	}
	life.Close()
	if !w.free("queue-daemon.lock") {
		t.Fatal("the daemon outlived supervise")
	}
}
