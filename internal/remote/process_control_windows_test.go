//go:build windows

package remote

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

const processControlHelperEnv = "AGENT_REMOTE_PROCESS_CONTROL_HELPER"

// TestWindowsProcessControlHelper is the process the tests below stand up: a leader that starts a grandchild and waits, or
// a process that only waits. It does nothing in a normal run. The tests end it, and whatever it started, themselves.
func TestWindowsProcessControlHelper(t *testing.T) {
	switch os.Getenv(processControlHelperEnv) {
	case "leader":
		grandchild := helperCommand("idle")
		if err := grandchild.Start(); err != nil {
			fmt.Printf("leader %d 0 %q\n", os.Getpid(), err.Error())
			os.Exit(3)
		}
		fmt.Printf("leader %d %d\n", os.Getpid(), grandchild.Process.Pid)
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	case "idle":
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
}

func helperCommand(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessControlHelper$")
	cmd.Env = append(os.Environ(), processControlHelperEnv+"="+mode)
	return cmd
}

// helper is a started helper with the handles that keep its identity: the pins hold the PIDs, so a wait or a check by PID
// can never meet another process that took the number.
type helper struct {
	cmd        *exec.Cmd
	pid        int
	birth      string
	exited     chan struct{} // closed once the helper has been waited for
	release    func()
	leader     windows.Handle // held from the start, so the PID names this process until the test closes it
	grandchild windows.Handle // 0 for a helper that starts none
}

func (h *helper) waitLeader(t *testing.T) {
	t.Helper()
	select {
	case <-h.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("the helper still runs")
	}
}

// waitEnded waits on the handle of a pinned process; the bound only keeps a failing test from hanging.
func waitEnded(t *testing.T, name string, process windows.Handle) {
	t.Helper()
	if event, err := windows.WaitForSingleObject(process, 30_000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("%s still runs: event %d, %v", name, event, err)
	}
}

const pinRights = windows.SYNCHRONIZE | windows.PROCESS_TERMINATE

// start runs a helper the way the supervisor runs a service child, as the leader of a group of its own, or, with owned false,
// without one (ownProcessGroup only).
func start(t *testing.T, mode string, owned bool) *helper {
	t.Helper()
	cmd := helperCommand(mode)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	release := func() {}
	if owned {
		var once sync.Once
		var releaseOnce func()
		releaseOnce, err = startOwned(cmd)
		release = func() { once.Do(releaseOnce) } // the tests that release the group themselves release it once
	} else {
		ownProcessGroup(cmd)
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	h := &helper{cmd: cmd, pid: cmd.Process.Pid, exited: make(chan struct{}), release: release}
	fail := func(format string, args ...any) {
		release()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf(format, args...)
	}
	if h.birth, err = (&controller{}).platformBirth(h.pid); err != nil || h.birth == "" {
		fail("the helper has no birth: %q %v", h.birth, err)
	}
	if h.leader, err = windows.OpenProcess(pinRights, false, uint32(h.pid)); err != nil {
		fail("%v", err)
	}
	if mode == "leader" {
		var pid, grandchild int
		line, err := bufio.NewReader(out).ReadString('\n')
		if _, scanErr := fmt.Sscanf(line, "leader %d %d", &pid, &grandchild); err != nil || scanErr != nil || pid != h.pid || grandchild == 0 {
			fail("the leader said %q (%v, %v)", line, err, scanErr)
		}
		if h.grandchild, err = windows.OpenProcess(pinRights, false, uint32(grandchild)); err != nil {
			fail("%v", err)
		}
	}
	go func() { _ = cmd.Wait(); close(h.exited) }()
	t.Cleanup(func() {
		_ = windows.TerminateProcess(h.leader, winproc.TerminatedCode)
		if h.grandchild != 0 {
			_ = windows.TerminateProcess(h.grandchild, winproc.TerminatedCode)
		}
		h.waitLeader(t)
		h.release()
		_ = windows.CloseHandle(h.leader)
		if h.grandchild != 0 {
			_ = windows.CloseHandle(h.grandchild)
		}
	})
	return h
}

// A group is signalled as a whole through its leader: the leader and what it started end, and afterwards the group, and the
// leader on its own, read as gone.
func TestWindowsServiceGroupEndsWithItsLeaderAndDescendants(t *testing.T) {
	h := start(t, "leader", true)
	if group, err := processGroupOf(h.pid, h.birth); err != nil || group != h.pid {
		t.Fatalf("the leader's group is %d, %v", group, err)
	}
	if err := signalProcessGroup(h.pid, h.birth, 0); err != nil {
		t.Fatalf("a running group failed its probe: %v", err)
	}
	if err := signalProcessGroup(h.pid, h.birth, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	h.waitLeader(t)
	waitEnded(t, "the leader", h.leader)
	waitEnded(t, "the leader's child", h.grandchild)
	if err := signalProcessGroup(h.pid, h.birth, 0); err != syscall.ESRCH {
		t.Fatalf("a group whose leader ended answered %v", err)
	}
	if err := signalProcessGroup(h.pid, h.birth, syscall.SIGKILL); err != syscall.ESRCH {
		t.Fatalf("signalling a group whose leader ended answered %v", err)
	}
	if _, err := processGroupOf(h.pid, h.birth); err != syscall.ESRCH {
		t.Fatalf("the group of an exited leader answered %v", err)
	}
	if err := signalProcess(h.pid, h.birth, syscall.SIGKILL); err != syscall.ESRCH {
		t.Fatalf("signalling an exited process answered %v", err)
	}
	if birth, err := (&controller{}).platformBirth(h.pid); birth != "" || err != nil {
		t.Fatalf("an exited process still has a birth: %q %v", birth, err)
	}
}

// A creation time that is not the process's is a reused PID: refused as gone, and the process it names is left running.
func TestWindowsStaleIdentityIsNeverSignalled(t *testing.T) {
	h := start(t, "leader", true)
	stale := h.birth + "x"
	if _, err := processGroupOf(h.pid, stale); err != syscall.ESRCH {
		t.Fatalf("the group lookup of a stale identity answered %v", err)
	}
	for _, signal := range []syscall.Signal{0, syscall.SIGTERM, syscall.SIGKILL} {
		if err := signalProcessGroup(h.pid, stale, signal); err != syscall.ESRCH {
			t.Fatalf("signal %d to the group of a stale identity answered %v", signal, err)
		}
		if err := signalProcess(h.pid, stale, signal); err != syscall.ESRCH {
			t.Fatalf("signal %d to a stale identity answered %v", signal, err)
		}
	}
	if err := signalProcessGroup(h.pid, h.birth, 0); err != nil {
		t.Fatalf("the process a stale identity named no longer runs: %v", err)
	}
}

// A process that leads no Job Object of this service is not a group it may signal, and says so rather than seeming gone.
func TestWindowsProcessWithoutAGroupIsRefusedAsAGroupAndSignalledAsAProcess(t *testing.T) {
	h := start(t, "idle", false)
	if _, err := processGroupOf(h.pid, h.birth); !errors.Is(err, winproc.ErrNotMember) {
		t.Fatalf("a process with no group answered %v", err)
	}
	if err := signalProcessGroup(h.pid, h.birth, syscall.SIGKILL); !errors.Is(err, winproc.ErrNotMember) {
		t.Fatalf("signalling a process with no group answered %v", err)
	}
	if err := signalProcess(h.pid, h.birth, 0); err != nil {
		t.Fatalf("a running process failed its probe: %v", err)
	}
	if err := signalProcess(h.pid, h.birth, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	h.waitLeader(t)
	waitEnded(t, "the process", h.leader)
	if code := h.cmd.ProcessState.ExitCode(); code != winproc.TerminatedCode {
		t.Fatalf("the process exited %d, not %d", code, winproc.TerminatedCode)
	}
}

// A signal with no Windows meaning is refused before anything is opened.
func TestWindowsUnsupportedSignalIsRefused(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGQUIT, syscall.SIGALRM, syscall.Signal(99)} {
		if err := signalProcess(os.Getpid(), "", signal); !errors.Is(err, errUnsupportedSignal) {
			t.Fatalf("signal %d answered %v", signal, err)
		}
		if err := signalProcessGroup(os.Getpid(), "", signal); !errors.Is(err, errUnsupportedSignal) {
			t.Fatalf("signal %d to a group answered %v", signal, err)
		}
	}
}

// The owner's lifetime is the group's: releasing it ends what the leader started, and the Job Object's name goes with it.
func TestWindowsReleasingTheGroupEndsItsMembersAndFreesItsName(t *testing.T) {
	h := start(t, "leader", true)
	name, err := winproc.WorkerJobName(h.pid, h.birth)
	if err != nil {
		t.Fatal(err)
	}
	h.release()
	h.waitLeader(t)
	waitEnded(t, "the leader", h.leader)
	waitEnded(t, "the leader's child", h.grandchild)
	if job, err := winproc.OpenWorkerJob(name); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		if err == nil {
			job.Close()
		}
		t.Fatalf("the Job Object kept its name after its owner released it: %v", err)
	}
}

func TestWindowsBirthIsTheCreationTimeOfThisProcess(t *testing.T) {
	birth, err := (&controller{}).platformBirth(os.Getpid())
	want, wantErr := winproc.Birth(os.Getpid())
	if err != nil || wantErr != nil || birth == "" || birth != want {
		t.Fatalf("birth %q (%v), want %q (%v)", birth, err, want, wantErr)
	}
	if boot, err := (&controller{}).platformBoot(); err != nil || boot == "" {
		t.Fatalf("boot identity %q: %v", boot, err)
	}
}
