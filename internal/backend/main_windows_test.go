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
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
)

// TestMain makes the test binary the agent-heavy program and the commands queued jobs run, as the Unix
// harness does: the daemon starts its workers from os.Executable, which is this binary.
func TestMain(m *testing.M) {
	if os.Getenv("QUEUE_TEST_REQUIRE_STANDARD") != "" {
		// A daemon started as a standard user must really be one, or its tests would prove nothing.
		if err := wintest.CheckProcessIsStandard(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(9)
		}
	}
	// A stand-in agent-remote on disk prints the build its directory's "build" file names, so a test can change it.
	if len(os.Args) == 3 && os.Args[1] == "version" && os.Args[2] == "--build" {
		self, _ := os.Executable()
		if raw, err := os.ReadFile(filepath.Join(filepath.Dir(self), "build")); err == nil {
			fmt.Print(string(raw))
			os.Exit(0)
		}
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "fixture-monitor":
			os.Exit(fixtureMonitor(len(os.Args) > 2 && os.Args[2] == "standard"))
		case "fixture-leader":
			os.Exit(fixtureLeader())
		case "fixture-idle":
			time.Sleep(90 * time.Second)
			os.Exit(0)
		case "fixture-plain":
			os.Exit(fixturePlain(os.Args[2]))
		case "fixture-after-command":
			os.Exit(fixtureAfterCommand())
		case "fixture-hold":
			os.Exit(fixtureHold(os.Args[2], len(os.Args) > 3 && os.Args[3] == "stubborn"))
		case "fixture-breakaway":
			os.Exit(fixtureBreakaway())
		case "fixture-worker":
			os.Exit(fixtureWorker())
		case "fixture-wait":
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		case "serve":
			// A stand-in agent-remote: it records that it was launched, next to its own file, and waits.
			self, _ := os.Executable()
			if f, err := os.OpenFile(filepath.Join(filepath.Dir(self), "launches"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fmt.Fprintln(f, "launched")
				f.Close()
			}
			time.Sleep(10 * time.Minute)
			os.Exit(0)
		case "fixture-supervising-app":
			os.Exit(fixtureSupervisingApp(os.Args[2]))
		case "fixture-app":
			os.Exit(fixtureApp(os.Args[2]))
		case "execute-attempt":
			// The worker of a test that makes joining its group fail, which no environment variable can reach.
			if state := os.Getenv("AGENT_HEAVY_STATE"); state != "" {
				if _, err := os.Stat(filepath.Join(state, "test-refuse-join")); err == nil {
					joinWorkerGroup = func() error { return errors.New("The queue job was refused: injected join failure") }
				}
			}
			os.Exit(Main(os.Args[1:]))
		case "daemon", "pause", "resume", "drain", "undrain", "idle", "update-restart", "execute", "cleanup", "run", "status", "wait", "cancel", "limit", "next", "last", "move", "priority", "start", "scheduler", "scheduling", "settings", "profiles", "agents", "updates", "version", "install", "ctrl-break", "supervise", "update-gate", "setup":
			os.Exit(Main(os.Args[1:]))
		}
	}
	os.Exit(m.Run())
}

// fixtureHold is a queued command: it records that it started, then waits for a break. A cooperative one
// records the break and exits; a stubborn one swallows it, so only termination ends it.
func fixtureHold(dir string, stubborn bool) int {
	interrupts := make(chan os.Signal, 8)
	signal.Notify(interrupts, os.Interrupt)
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
