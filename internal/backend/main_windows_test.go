//go:build windows

package backend

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
)

// fixtureCommand runs the fixture commands the Windows tests start this binary as.
func fixtureCommand(args []string) (int, bool) {
	if os.Getenv("QUEUE_TEST_REQUIRE_STANDARD") != "" {
		// A daemon started as a standard user must really be one, or its tests would prove nothing.
		if err := wintest.CheckProcessIsStandard(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 9, true
		}
	}
	// A stand-in agent-remote on disk prints the build its directory's "build" file names, so a test can change it.
	if len(args) == 2 && args[0] == "version" && args[1] == "--build" {
		self, _ := os.Executable()
		if raw, err := os.ReadFile(filepath.Join(filepath.Dir(self), "build")); err == nil {
			fmt.Print(string(raw))
			return 0, true
		}
	}
	switch args[0] {
	case "fixture-monitor":
		return fixtureMonitor(len(args) > 1 && args[1] == "standard"), true
	case "fixture-leader":
		return fixtureLeader(), true
	case "fixture-idle":
		time.Sleep(90 * time.Second)
		return 0, true
	case "fixture-plain":
		return fixturePlain(args[1]), true
	case "fixture-after-command":
		return fixtureAfterCommand(), true
	case "fixture-hold":
		return fixtureHold(args[1], len(args) > 2 && args[2] == "stubborn", len(args) > 2 && args[2] == "descendant"), true
	case "fixture-breakaway":
		return fixtureBreakaway(), true
	case "fixture-worker":
		return fixtureWorker(), true
	case "fixture-ticker":
		return fixtureTicker(args[1], len(args) > 2 && args[2] == "escape"), true
	case "fixture-count":
		return fixtureCount(args[1]), true
	case "fixture-wait":
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 0, true
	case "serve":
		// A stand-in agent-remote: it records that it was launched, next to its own file, and waits.
		self, _ := os.Executable()
		if f, err := os.OpenFile(filepath.Join(filepath.Dir(self), "launches"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, "launched")
			f.Close()
		}
		time.Sleep(10 * time.Minute)
		return 0, true
	case "fixture-supervising-app":
		return fixtureSupervisingApp(args[1]), true
	case "fixture-app":
		return fixtureApp(args[1]), true
	case "execute-attempt":
		// The worker of a test that makes joining its group fail, which no environment variable can reach.
		if state := os.Getenv("AGENT_HEAVY_STATE"); state != "" {
			if _, err := os.Stat(filepath.Join(state, "test-refuse-join")); err == nil {
				joinWorkerGroup = func() error { return errors.New("The queue job was refused: injected join failure") }
			}
		}
	}
	return 0, false
}

// prepareTestProcess has nothing to set up on Windows: a new process gets its owner-only defaults from setPrivateUmask.
func prepareTestProcess() {}

// fixtureHold is a queued command: it records that it started, then waits for a break. A cooperative one
// records the break and exits; a stubborn one swallows it, so only termination ends it.
func fixtureHold(dir string, stubborn, withDescendant bool) int {
	interrupts := make(chan os.Signal, 8)
	signal.Notify(interrupts, os.Interrupt)
	if withDescendant {
		exe, err := os.Executable()
		if err != nil {
			return 3
		}
		child := exec.Command(exe, "fixture-idle")
		if err = child.Start(); err != nil {
			return 3
		}
		if err = os.WriteFile(filepath.Join(dir, "descendant"), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			return 3
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "started"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 3
	}
	<-interrupts
	for stubborn {
		<-interrupts
	}
	_ = os.WriteFile(filepath.Join(dir, "interrupted"), nil, 0o600)
	return 0
}

// fixtureBreakaway is a build tool that creates a process with CREATE_BREAKAWAY_FROM_JOB.
func fixtureBreakaway() int {
	exe, err := os.Executable()
	if err != nil {
		return 3
	}
	child := exec.Command(exe, "fixture-wait")
	holds, err := child.StdinPipe()
	if err != nil {
		return 3
	}
	child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	if err = child.Start(); err != nil {
		fmt.Println("breakaway-failed", err)
		return 4
	}
	_ = holds.Close()
	_ = child.Wait()
	fmt.Println("breakaway-ok")
	return 0
}

// fixtureApp stands in for the menu bar app: it joins a kill-on-close Job Object that allows breakaway,
// holds the lifeline, and starts the daemon as its helper.
func fixtureApp(exe string) int {
	if _, err := winproc.JoinKillOnClose(); err != nil {
		fmt.Println("app error", err)
		return 1
	}
	daemon := exec.Command(exe, "daemon")
	if output := helperOutput(); output != nil {
		daemon.Stdout, daemon.Stderr = output, output
	}
	parent, err := lifeline.Attach(daemon)
	if err != nil {
		fmt.Println("app error", err)
		return 1
	}
	if err = daemon.Start(); err != nil {
		fmt.Println("app error", err)
		return 1
	}
	parent.Started()
	fmt.Println("daemon", daemon.Process.Pid)
	time.Sleep(10 * time.Minute)
	return 0
}

// fixtureWorker is a queue worker's group membership alone: it joins its Job Object and waits to be told to end.
func fixtureWorker() int {
	if err := joinWorkerGroup(); err != nil {
		fmt.Println("error", err)
		return 3
	}
	fmt.Println(os.Getpid())
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// withoutAsyncPreemption is the environment for the fixtures whose suspend counts a test reads (the ticker, which passes it on to
// its counter), and only those. The Go runtime suspends its own
// threads (SuspendThread, then ResumeThread) to preempt a goroutine that has run too long, and a goroutine that was running
// when a pause stopped it looks, once resumed, as if it had run for the whole pause: the runtime preempts it at once, so a
// count read right after a resume can hold the runtime's own suspension. asyncpreemptoff makes the runtime preempt only
// cooperatively, so the counts are the daemon's alone. Production does not set it: the runtime's suspension is real there, and
// ResumeAll leaves it alone.
func withoutAsyncPreemption() []string {
	godebug := "asyncpreemptoff=1"
	if existing := os.Getenv("GODEBUG"); existing != "" {
		godebug = existing + "," + godebug
	}
	return append(os.Environ(), "GODEBUG="+godebug)
}

// fixtureHolds keeps the write ends of an escaped child's stdin reachable, so they close only when the worker dies.
var fixtureHolds []io.WriteCloser

// fixtureTicker is a worker with a grandchild that does measurable work: it joins its Job Object, starts a counter, and
// reports its PID and the counter's, then the PID of a child that left the Job Object when asked for one.
func fixtureTicker(file string, escape bool) int {
	if err := joinWorkerGroup(); err != nil {
		fmt.Println("error", err)
		return 3
	}
	exe, err := os.Executable()
	if err != nil {
		return 3
	}
	counter := exec.Command(exe, "fixture-count", file)
	if err = counter.Start(); err != nil {
		return 3
	}
	report := fmt.Sprintf("%d %d", os.Getpid(), counter.Process.Pid)
	if escape {
		child := exec.Command(exe, "fixture-wait")
		holds, err := child.StdinPipe()
		if err != nil {
			return 3
		}
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
		if err = child.Start(); err != nil {
			fmt.Println("breakaway-failed", err)
			return 4
		}
		fixtureHolds = append(fixtureHolds, holds)
		report += fmt.Sprintf(" %d", child.Process.Pid)
	}
	fmt.Println(report)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// fixtureCount appends one byte to the file per step, so the file's size is the work done. The one-millisecond pause is
// its workload, not a wait for anything: it ends when its Job Object is terminated.
func fixtureCount(file string) int {
	// Said once for the test that checks the fixtures run without the runtime's own thread suspension.
	if err := os.WriteFile(file+".godebug", []byte(os.Getenv("GODEBUG")), 0o600); err != nil {
		return 3
	}
	out, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 3
	}
	for {
		_, _ = out.Write([]byte{'x'})
		time.Sleep(time.Millisecond)
	}
}

// fixtureMonitor joins its own worker Job Object, as a worker does, and samples its resource group.
func fixtureMonitor(standard bool) int {
	if standard {
		// The whole child was started restricted, so its own processes carry a standard user's DACL.
		if err := wintest.CheckProcessIsStandard(); err != nil {
			fmt.Println("error", err)
			return 1
		}
	}
	job, identity, err := winproc.CreateWorkerJob()
	if err == nil {
		err = job.AssignSelf()
	}
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	sampler := NewResourceSampler(os.TempDir(), nil)
	fakeClocks(sampler)
	expected := []Object{{"pid": identity.PID, "birth": identity.Birth}}
	if _, err = sampler.Group(identity.PID, expected); err != nil {
		fmt.Println("error", err)
		return 1
	}
	group, err := sampler.Group(identity.PID, expected)
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	if group["processCount"] != 1 || metric(group["memoryBytes"]) == 0 || group["complete"] != true {
		fmt.Println("error", group)
		return 1
	}
	if _, err = sampler.Group(identity.PID, []Object{{"pid": identity.PID, "birth": "Mon Jan 2 15:04:05.0000000 2006"}}); err == nil {
		fmt.Println("error a group whose recorded creation time is not any member's was sampled")
		return 1
	}
	// A running process outside the Job Object is not a member, even if a stale listing named its PID.
	if _, listed, err := jobMember(job, os.Getppid()); err != nil || listed {
		fmt.Println("error a process outside the Job Object counted as a member", listed, err)
		return 1
	}
	if _, listed, err := jobMember(job, identity.PID); err != nil || !listed {
		fmt.Println("error the worker itself is not a member", listed, err)
		return 1
	}
	fmt.Println("ok")
	return 0
}

// fixtureLeader is a worker group's leader that starts a descendant, tells its PIDs, and exits when its stdin closes,
// leaving the descendant in the group.
func fixtureLeader() int {
	job, _, err := winproc.CreateWorkerJob()
	if err == nil {
		err = job.AssignSelf()
	}
	if err != nil {
		fmt.Println("error", err)
		return 1
	}
	exe, _ := os.Executable()
	descendant := exec.Command(exe, "fixture-idle")
	if err = descendant.Start(); err != nil {
		fmt.Println("error", err)
		return 1
	}
	fmt.Printf("leader %d %d\n", os.Getpid(), descendant.Process.Pid)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// fixtureAfterCommand is a worker after its command has ended: it keeps the SIGINT registration the worker never
// stops, applies ignoreInterruptsAfterCommand, and waits until its stdin closes.
func fixtureAfterCommand() int {
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, syscall.SIGINT)
	ignoreInterruptsAfterCommand()
	fmt.Println("ready")
	<-interrupts
	fmt.Println("interrupted")
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// fixturePlain is a queued command with no break handler, like a console tool: CTRL_BREAK ends it with the
// status 0xC000013A, which the queue must read as an interrupt.
func fixturePlain(dir string) int {
	if err := os.WriteFile(filepath.Join(dir, "started"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 3
	}
	time.Sleep(60 * time.Second)
	return 0
}

// testShell is the POSIX shell the fixtures run their scripts with. The hosted runners have the one Git for Windows ships,
// found on PATH; a machine without it fails the tests that need it, with this name in the error.
var testShell = func() string {
	if path, err := exec.LookPath("sh"); err == nil {
		return path
	}
	return "sh-not-found-on-PATH"
}()

// shortTempRoot is the root of private fixture directories: the default temporary directory, whose path is short enough
// for a socket.
func shortTempRoot() string { return "" }

// ownTestProcess has nothing to do on Windows: a fixture process needs no group of its own.
func ownTestProcess(*exec.Cmd) {}

// The tools fixtures run as queued commands: the ones Git for Windows ships next to its sh, found on PATH.
var (
	testTrue  = lookTool("true")
	testSleep = lookTool("sleep")
	testEnv   = lookTool("env")
	testHead  = lookTool("head")
)

func lookTool(name string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return name + "-not-found-on-PATH"
}

// testProcessState is R while the process runs and empty once it is gone; Windows has no zombie or stopped state to report.
func testProcessState(pid int) string {
	process, err := winproc.OpenProcess(pid, 0)
	if err != nil {
		return ""
	}
	defer process.Close()
	if !process.Running() {
		return ""
	}
	return "R"
}

// fixtureLifeline is how a daemon started by a fixture is asked to stop: the app's lifeline, which closes when the app quits.
type fixtureLifeline = *lifeline.Parent

// startFixtureDaemon starts a fixture's daemon with a lifeline, which is also how it is stopped in order.
func startFixtureDaemon(cmd *exec.Cmd) (fixtureLifeline, error) {
	parent, err := lifeline.Attach(cmd)
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		parent.Close()
		return nil, err
	}
	parent.Started()
	return parent, nil
}

// stopFixtureDaemon closes the lifeline, which the daemon answers with its ordinary shutdown.
func stopFixtureDaemon(f *daemonFixture) error {
	if f.lifeline != nil {
		f.lifeline.Close()
		f.lifeline = nil // closing again could close an unrelated handle that took the value
	}
	return nil
}

// testPath is the PATH a fixture's commands get: the test's own, as the system's tools are on it already.
func testPath(path string) string { return path }

// diagnosticListing has no process table to print on Windows: ps does not exist and the daemon log, the job logs and the
// queue snapshot say what the processes were doing.
func diagnosticListing() (string, error) {
	return "", errors.New("no ps on Windows; see the daemon and job logs")
}

// requestGoroutineDump does nothing on Windows, which has no signal that makes a Go program print its goroutines.
func requestGoroutineDump(*exec.Cmd) {}

// testChmod gives a path the access the mode names, which os.Chmod cannot on Windows (see wintest.SetMode).
func testChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := wintest.SetMode(path, mode); err != nil {
		t.Fatal(err)
	}
}

// setTestMode is os.Chmod for fixtures: it gives a path the access the mode names, as os.Chmod cannot on Windows.
func setTestMode(path string, mode os.FileMode) error { return wintest.SetMode(path, mode) }

// directExitCases are the commands a direct run forwards the exit status of. Windows has no kill by signal, and the
// not-found and not-executable statuses (127, 126) are shell conventions its process start does not produce.
func directExitCases() []struct {
	argv []string
	code int
} {
	return []struct {
		argv []string
		code int
	}{{[]string{testShell, "-c", "exit 23"}, 23}}
}

// shellPath is how the fixture shell (Git's msys sh) prints a path: C:\a\b as /c/a/b.
func shellPath(path string) string {
	if len(path) > 2 && path[1] == ':' {
		path = "/" + strings.ToLower(path[:1]) + filepath.ToSlash(path[2:])
	}
	return path
}
