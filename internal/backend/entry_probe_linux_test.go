//go:build linux

package backend

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

func never() bool { return false }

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
			err := runEntryProbe(c.command, never, c.own, false, 0, args, find, reexec)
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
	if err := runEntryProbe("run", never, 200, false, 0, nil, failing, nil); !errors.Is(err, unreachable) {
		t.Fatalf("an unprobed daemon must stop the command: %v", err)
	}
	find, _, _, _, _ := probeHarness(100)
	refuse := func(daemonImage, []string) error { return errors.New("noexec") }
	if err := runEntryProbe("run", never, 200, false, 0, nil, find, refuse); err == nil {
		t.Fatal("a failed re-execution must stop the command")
	}
	// A re-executed image never probes, and must be the build it was started for.
	if err := runEntryProbe("run", never, 100, true, 100, nil, failing, nil); err != nil {
		t.Fatalf("a re-executed image continues without probing: %v", err)
	}
	if err := runEntryProbe("run", never, 200, true, 100, nil, failing, nil); err == nil {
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

// TestVerifyPeerImageRefusesAnExitedProcess gives the daemon's true pid, start
// time and boot ID, so only the pidfd's liveness can refuse it.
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
	stat, err := census.ReadStat(census.ProcRoot, child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	birth, boot := strconv.FormatUint(stat.StartTicks, 10), mustBoot(t)
	if exe, err := verifyPeerImage(pidfd, child.Process.Pid, birth, boot); err != nil {
		t.Fatalf("the live child must verify: %v", err)
	} else {
		exe.Close()
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	if exe, err := verifyPeerImage(pidfd, child.Process.Pid, birth, boot); err == nil {
		exe.Close()
		t.Fatal("an exited daemon must not be identified")
	}
}

func mustBoot(t *testing.T) string {
	t.Helper()
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return boot
}

// TestVerifyPeerImageRefusesAForeignOwner: a process of another user is never
// the daemon, even with a matching start time and boot ID.
func TestVerifyPeerImageRefusesAForeignOwner(t *testing.T) {
	entries, err := os.ReadDir(census.ProcRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		var info unix.Stat_t
		if unix.Stat(census.ProcRoot+"/"+entry.Name(), &info) != nil || int(info.Uid) == os.Geteuid() {
			continue
		}
		stat, err := census.ReadStat(census.ProcRoot, pid)
		if err != nil {
			continue
		}
		pidfd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			continue
		}
		defer unix.Close(pidfd)
		exe, err := verifyPeerImage(pidfd, pid, strconv.FormatUint(stat.StartTicks, 10), mustBoot(t))
		if err == nil {
			exe.Close()
			t.Fatalf("accepted process %d of another user", pid)
		}
		if !strings.Contains(err.Error(), "another user") {
			t.Fatalf("refused for the wrong reason: %v", err)
		}
		return
	}
	t.Skip("no process of another user is visible")
}

// TestDaemonlessCommandsProceedOnlyWithoutADaemonLock: the commands documented to
// work without a daemon skip the probe only while no daemon holds its lock.
func TestDaemonlessCommandsProceedOnlyWithoutADaemonLock(t *testing.T) {
	// A real daemon holds the lock from another process: a lock taken by this
	// test would not conflict with itself.
	f := daemonAcceptance(t)
	g := f.gate
	type command struct {
		name string
		args []string
		free bool
	}
	commands := []command{
		{"drain", nil, true}, {"drain", []string{"--for=1h"}, true},
		{"drain", []string{"--wait"}, false}, {"drain", []string{"--cancel-queued"}, false}, {"drain", []string{"--cancel-running"}, false},
		{"undrain", nil, true}, {"undrain", []string{"--force"}, true}, {"undrain", []string{"--keep-paused"}, true},
		{"status", nil, true}, {"logs", []string{"3"}, true},
		{"pause", nil, false}, {"run", []string{"--", "true"}, false},
	}
	check := func(held bool) {
		for _, c := range commands {
			want := c.free && !held
			if got := g.runsWithoutDaemon(c.name, c.args); got != want {
				t.Errorf("held=%v %s %v: skips the probe = %v, want %v", held, c.name, c.args, got, want)
			}
		}
	}
	check(true)
	f.stopDaemon()
	check(false)
	// Plain undrain needs the daemon once an active drain has to be lifted.
	if err := WritePrivate(drainPath(g), Object{"until": time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if g.runsWithoutDaemon("undrain", nil) {
		t.Error("undrain with an active drain resumes the queue and must be probed")
	}
	if err := os.Remove(drainPath(g)); err != nil {
		t.Fatal(err)
	}
	// run joins the set only while a drain is active.
	if err := WritePrivate(drainPath(g), Object{"until": time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if !g.runsWithoutDaemon("run", []string{"--", "true"}) {
		t.Error("run during a drain must not wait for a daemon")
	}
}
