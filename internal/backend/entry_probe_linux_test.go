//go:build linux

package backend

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"golang.org/x/sys/unix"
)

func TestTakeReexecMarker(t *testing.T) {
	rest, build, marked, err := takeReexecMarker([]string{"--reexec-build=0", "run", "--", "x"})
	if err != nil || !marked || build != 0 || len(rest) != 3 || rest[0] != "run" {
		t.Fatalf("marker with build 0: %v %v %d %v", rest, marked, build, err)
	}
	rest, _, marked, err = takeReexecMarker([]string{"run", "--reexec-build=5"})
	if err != nil || marked || len(rest) != 2 {
		t.Fatalf("a marker is only ever first: %v %v %v", rest, marked, err)
	}
	for _, bad := range []string{"--reexec-build=", "--reexec-build=x", "--reexec-build=-1"} {
		if _, _, _, err = takeReexecMarker([]string{bad, "status"}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func probeHarness(daemon int) (finder func() (daemonImage, error), reexec func(daemonImage, []string) error, found, executed *int, executedArgs *[]string) {
	found, executed, executedArgs = new(int), new(int), new([]string)
	finder = func() (daemonImage, error) {
		*found++
		exe, err := os.Open("/proc/self/exe")
		return daemonImage{build: daemon, exe: exe}, err
	}
	reexec = func(image daemonImage, args []string) error {
		*executed = image.build
		*executedArgs = args
		return nil
	}
	return
}

// TestEntryProbeDecisions covers when the CLI re-executes: only into a strictly
// older daemon, only once, and never for the processes that must not.
func TestEntryProbeDecisions(t *testing.T) {
	args := []string{"run", "--", "make"}
	cases := []struct {
		name     string
		command  string
		own      int
		daemon   int
		reexec   bool
		consults bool
	}{
		{"older daemon", "run", 200, 100, true, true},
		{"older daemon without a build", "status", 200, 0, true, true},
		{"same build", "run", 200, 200, false, true},
		{"newer daemon is ADR 0005's supported case", "run", 100, 200, false, true},
		{"untracked CLI has nothing to be newer than", "run", 0, 100, false, false},
		{"daemon never probes", "daemon", 200, 100, false, false},
		{"scheduler never probes", "scheduler", 200, 100, false, false},
		{"workers never probe", "execute-attempt", 200, 100, false, false},
		{"supervise never probes", "supervise", 200, 100, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			find, reexec, found, executed, executedArgs := probeHarness(c.daemon)
			err := runEntryProbe(c.command, c.own, false, 0, args, find, reexec)
			if c.reexec {
				// The injected exec returns, which the real one never does.
				if err == nil || *executed != c.daemon || len(*executedArgs) != 3 {
					t.Fatalf("expected a re-execution into build %d with the arguments: err=%v executed=%d", c.daemon, err, *executed)
				}
			} else if err != nil || *executed != 0 {
				t.Fatalf("unexpected re-execution: %v %d", err, *executed)
			}
			if (*found == 1) != c.consults || *found > 1 {
				t.Fatalf("daemon consulted %d times, want one=%v", *found, c.consults)
			}
		})
	}
}

func TestEntryProbeFailsClosed(t *testing.T) {
	unreachable := errors.New("Queue daemon unavailable")
	failing := func() (daemonImage, error) { return daemonImage{}, unreachable }
	if err := runEntryProbe("run", 200, false, 0, nil, failing, nil); !errors.Is(err, unreachable) {
		t.Fatalf("an unprobed daemon must stop the command: %v", err)
	}
	find, _, _, _, _ := probeHarness(100)
	refuse := func(daemonImage, []string) error { return errors.New("noexec") }
	if err := runEntryProbe("run", 200, false, 0, nil, find, refuse); err == nil {
		t.Fatal("a failed re-execution must stop the command")
	}
	// A re-executed image never probes, and must be the build it was started for.
	if err := runEntryProbe("run", 100, true, 100, nil, failing, nil); err != nil {
		t.Fatalf("a re-executed image continues without probing: %v", err)
	}
	if err := runEntryProbe("run", 200, true, 100, nil, failing, nil); err == nil {
		t.Fatal("an image of another build than the marker names must fail")
	}
}

// TestProbeWaitsForADaemonThenFailsClosed: with no daemon the probe retries only
// until the control deadline and then refuses, bounded and never unprobed.
func TestProbeWaitsForADaemonThenFailsClosed(t *testing.T) {
	g := testGate(t)
	g.State = t.TempDir()
	g.ControlDeadline = time.Now().Add(400 * time.Millisecond)
	start := time.Now()
	_, err := g.findDaemonImage()
	if err == nil || !errors.Is(err, errQueueTransportUnavailable) {
		t.Fatalf("no daemon must fail closed as unavailable: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("the probe neither waited nor stayed bounded: %v", elapsed)
	}
}

func listenerPidfd(t *testing.T) int {
	t.Helper()
	// A short path: unix socket names are limited to about 100 bytes.
	dir, err := os.MkdirTemp("", "pf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			accepted <- c
		}
	}()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); (<-accepted).Close() })
	pidfd, err := peerPidfd(conn.(*net.UnixConn))
	if err != nil {
		t.Fatalf("SO_PEERPIDFD (Linux 6.5 or later): %v", err)
	}
	t.Cleanup(func() { syscall.Close(pidfd) })
	return pidfd
}

// TestVerifyPeerImageAcceptsOnlyTheConnectedDaemon uses this process as the daemon
// behind a real socket: the pidfd names it, and every claim the daemon makes about
// itself must match /proc.
func TestVerifyPeerImageAcceptsOnlyTheConnectedDaemon(t *testing.T) {
	pidfd := listenerPidfd(t)
	pid := os.Getpid()
	stat, err := census.ReadStat(census.ProcRoot, pid)
	if err != nil {
		t.Fatal(err)
	}
	birth := strconv.FormatUint(stat.StartTicks, 10)
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := verifyPeerImage(pidfd, pid, birth, boot)
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	self, _ := os.Stat("/proc/self/exe")
	opened, err := exe.Stat()
	if err != nil || !os.SameFile(self, opened) {
		t.Fatalf("the executable is not this process's image: %v", err)
	}
	for name, bad := range map[string]struct {
		pid         int
		birth, boot string
	}{
		"another pid":        {pid + 1, birth, boot},
		"another start time": {pid, birth + "1", boot},
		"another boot":       {pid, birth, boot + "x"},
	} {
		if exe, err := verifyPeerImage(pidfd, bad.pid, bad.birth, bad.boot); err == nil {
			exe.Close()
			t.Errorf("%s accepted", name)
		}
	}
}

func TestVerifyPeerImageRefusesAnExitedProcess(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pidfd, err := unix.PidfdOpen(child.Process.Pid, 0)
	if err != nil {
		t.Fatalf("pidfd_open: %v", err)
	}
	defer unix.Close(pidfd)
	_ = child.Process.Kill()
	_ = child.Wait()
	if exe, err := verifyPeerImage(pidfd, child.Process.Pid, "1", "boot"); err == nil {
		exe.Close()
		t.Fatal("an exited daemon must not be identified")
	}
}
