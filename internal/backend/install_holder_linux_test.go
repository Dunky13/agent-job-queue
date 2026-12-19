//go:build linux

package backend

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The package installs the Linux app under the name its crate has.
func TestLinuxAppExecutableIsTheCrateName(t *testing.T) {
	raw, err := os.ReadFile("../../linux/Cargo.toml")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?m)^name = "([^"]+)"`).FindSubmatch(raw)
	if match == nil {
		t.Fatal("linux/Cargo.toml names no package")
	}
	if want := filepath.Join(installLinuxPackageBin, string(match[1])); installLinuxAppExecutable != want {
		t.Fatalf("the packaged app is %s, the crate builds %s", installLinuxAppExecutable, want)
	}
}

// linuxAppWorld runs the real Linux app, a GTK window under the virtual display the CI job provides,
// with this test binary as its agent-heavy (queue_test.go's TestMain). The app finds it on PATH, starts
// `supervise` with its lifeline, and supervise starts the daemon and the scheduler.
type linuxAppWorld struct {
	*superviseWorld
	app        string
	heavy      string
	appProcess *exec.Cmd
	appOutput  bytes.Buffer
}

func startLinuxApp(t *testing.T) *linuxAppWorld {
	t.Helper()
	app := os.Getenv("AGENT_QUEUE_APP_BIN")
	if app == "" {
		t.Skip("AGENT_QUEUE_APP_BIN names the built Linux app; the linux-app CI job sets it (scripts/test-linux-app.sh)")
	}
	if os.Getenv("DISPLAY") == "" {
		t.Fatal("the Linux app needs a display; run under xvfb-run")
	}
	app, err := filepath.EvalSymlinks(app)
	if err != nil {
		t.Fatal(err)
	}
	heavy, err := filepath.EvalSymlinks(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	w := &linuxAppWorld{superviseWorld: newSuperviseWorld(t), app: app, heavy: heavy}
	bin := filepath.Join(w.home, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(heavy, filepath.Join(bin, "agent-heavy")); err != nil {
		t.Fatal(err)
	}
	w.appProcess = exec.Command(app)
	w.appProcess.Env = append(append([]string{}, w.env...),
		"PATH="+bin+":"+os.Getenv("PATH"), "DISPLAY="+os.Getenv("DISPLAY"), "XAUTHORITY="+os.Getenv("XAUTHORITY"), "XDG_RUNTIME_DIR="+w.home,
		"GSK_RENDERER=cairo", "GTK_A11Y=none", "DBUS_SESSION_BUS_ADDRESS="+os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	w.appProcess.Stdout, w.appProcess.Stderr = &w.appOutput, &w.appOutput
	if err := w.appProcess.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = w.appProcess.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = w.appProcess.Process.Kill()
		<-done
		if t.Failed() {
			t.Logf("app output: %.4000s", w.appOutput.String())
		}
	})
	return w
}

// daemonPID waits until the supervised daemon answers and returns its pid.
func (w *linuxAppWorld) daemonPID(t *testing.T) int {
	t.Helper()
	fixtureUntil(t, 60*time.Second, func() bool { return w.locked("queue-daemon.lock") && w.locked("resource-controller.lock") })
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 60*time.Second, func() bool { _, err := g.QueueControl("build", nil); return err == nil })
	report, err := g.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := integer(report["pid"])
	return pid
}

// Acceptance (spec WP9): setup accepts the real app, `supervise`, helper chain as the lock holder.
func TestLinuxChainAcceptsTheRealApp(t *testing.T) {
	w := startLinuxApp(t)
	daemon := w.daemonPID(t)
	chain := installLinuxChain(w.app)
	chain.heavy = w.heavy
	if err := chain.owns("agent-heavy", daemon); err != nil {
		t.Fatalf("the real app's own daemon is not owned: %v\napp output: %s", err, w.appOutput.String())
	}
	other := chain
	other.app = filepath.Join(w.home, "Elsewhere")
	if err := other.owns("agent-heavy", daemon); err == nil {
		t.Fatal("a daemon was accepted under an app it does not run under")
	}
}

// Acceptance (spec WP9): killing the app stops every helper while queue jobs keep running.
func TestKillingTheRealAppEndsEveryHelperWhileJobsKeepRunning(t *testing.T) {
	w := startLinuxApp(t)
	daemon := w.daemonPID(t)
	supervise := w.parentOf(t, daemon)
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
	fixtureUntil(t, 60*time.Second, func() bool { _, err := os.Stat(started); return err == nil })
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	// The app dies without a chance to clean up.
	if err := w.appProcess.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 60*time.Second, func() bool {
		return !processAlive(supervise) && !processAlive(daemon) && w.free("queue-daemon.lock") && w.free("resource-controller.lock")
	})
	if !processAlive(worker) {
		t.Fatalf("the queue job ended with the app; job output: %s", jobOutput.String())
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 60*time.Second, func() bool { return !processAlive(worker) })
}

// parentOf reads a process's parent from /proc.
func (w *linuxAppWorld) parentOf(t *testing.T, pid int) int {
	t.Helper()
	parent, err := readProcessParent(pid)
	if err != nil {
		t.Fatal(err)
	}
	if parent <= 1 {
		t.Fatal(fmt.Sprintf("process %d has no supervising parent", pid))
	}
	return parent
}
