//go:build windows

package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/trustedexec"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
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
	case "stdin":
		// A process that stops in order when asked: its stdin closes. A forced end shows as another exit code.
		_, _ = io.Copy(io.Discard, os.Stdin)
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
	previous := groupRundown
	groupRundown = 0 // a process that is not ending is refused at once; the wait has its own test
	t.Cleanup(func() { groupRundown = previous })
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

// A leader whose group has no name is given the moment its owner's end takes: if the leader ends in that time it was gone, and
// is not reported as a process that leads no group.
func TestWindowsLeaderWithNoNamedGroupThatEndsReadsAsGone(t *testing.T) {
	previous := groupRundown
	groupRundown = 30 * time.Second
	t.Cleanup(func() { groupRundown = previous })
	h := start(t, "idle", false)
	answered := make(chan error, 1)
	go func() { _, err := processGroupOf(h.pid, h.birth); answered <- err }()
	if err := windows.TerminateProcess(h.leader, winproc.TerminatedCode); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-answered:
		if err != syscall.ESRCH {
			t.Fatalf("a leader that ended answered %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the group lookup did not return when the leader ended")
	}
}

// Forcing a process to end returns when it has ended, so the look at the service's records that follows never finds it half gone.
func TestWindowsForcedEndReturnsWhenTheProcessIsGone(t *testing.T) {
	h := start(t, "idle", false)
	if err := signalProcess(h.pid, h.birth, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if event, err := windows.WaitForSingleObject(h.leader, 0); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("the process still ran when the forced end returned: %d %v", event, err)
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
	name, err := winproc.ServiceJobName(h.pid, h.birth)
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

// A tool path that is not an absolute path under a trusted location is refused before anything runs: /bin/launchctl would be
// C:\bin\launchctl.exe, a folder any local user can create.
func TestWindowsControllerRefusesUnixToolPaths(t *testing.T) {
	c := fixtureController(t)
	for _, tool := range []string{"/bin/launchctl", "/usr/sbin/sysctl", "/bin/ps", "launchctl"} {
		if _, err := c.command([]string{tool, "print"}, nil, 5*time.Second, false); !errors.Is(err, trustedexec.ErrRefused) {
			t.Fatalf("%s answered %v", tool, err)
		}
	}
}

// A recorded PID that another account's process now holds answers access denied to a standard user. It is not the recorded
// process, so it reads as gone, and reconciling removes the record without signalling anything. Another failure stays an error.
func TestWindowsBirthOfAProcessThatCannotBeOpenedReadsAsGone(t *testing.T) {
	previous := processBirth
	t.Cleanup(func() { processBirth = previous })
	c := fixtureController(t)
	processBirth = func(int) (string, error) { return "", fmt.Errorf("open: %w", windows.ERROR_ACCESS_DENIED) }
	if birth, err := c.platformBirth(987654); birth != "" || err != nil {
		t.Fatalf("access denied answered %q, %v", birth, err)
	}
	processBirth = func(int) (string, error) { return "", windows.ERROR_NOT_ENOUGH_MEMORY }
	if _, err := c.platformBirth(987654); err == nil {
		t.Fatal("another failure was read as a process that is gone")
	}
	processBirth = func(int) (string, error) { return "", fmt.Errorf("open: %w", windows.ERROR_ACCESS_DENIED) }
	c.birthFn = c.platformBirth
	c.bootFn = func() (string, error) { return "fixture-boot", nil }
	signalled := false
	c.killGroupFn = func(int, string, syscall.Signal) error { signalled = true; return nil }
	c.killFn = func(int, string, syscall.Signal) error { signalled = true; return nil }
	token := strings.Repeat("a", 32)
	path, _ := c.p.childPath(token, "api")
	if err := writePrivate(path, childRecord{PID: 987654, Birth: "recorded-birth", Generation: token, Role: "api", BootUUID: "fixture-boot"}); err != nil {
		t.Fatal(err)
	}
	if err := c.reconcileChildren(""); err != nil || signalled || c.unresolvedChildren() {
		t.Fatalf("reconcile after access denied: %v, signalled %v, unresolved %v", err, signalled, c.unresolvedChildren())
	}
}

// As a standard user, a process another account owns may not be opened. Asking for its birth is an answer, never an error,
// which would wedge reconciling. The test looks for a process this user is actually denied, so it exercises the access denied
// branch itself; on a machine where the restricted user can open every process there is none, and the branch is covered by
// the injected-error test above.
func TestWindowsBirthOfAProcessAStandardUserCannotOpenIsNeverAnError(t *testing.T) {
	wintest.AsStandardUser(t, func() {
		denied, found := 4, false
		snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(snapshot)
		entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
		for err = windows.Process32First(snapshot, &entry); err == nil && !found; err = windows.Process32Next(snapshot, &entry) {
			if _, openErr := winproc.Birth(int(entry.ProcessID)); errors.Is(openErr, windows.ERROR_ACCESS_DENIED) {
				denied, found = int(entry.ProcessID), true
			}
		}
		if !found {
			t.Log("this restricted user can open every process, so the access denied branch is covered by the injected-error test only")
			denied = 4
		}
		if birth, err := (&controller{}).platformBirth(denied); err != nil || found && birth != "" {
			t.Fatalf("birth of process %d, which this user may not open: %q, %v", denied, birth, err)
		}
	})
}

// start a helper that is not in a group, with the write end of its stdin kept so the test can ask it to stop.
func startStoppable(t *testing.T, mode string) (h *helper, stdin io.WriteCloser) {
	t.Helper()
	cmd := helperCommand(mode)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	ownProcessGroup(cmd)
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h = &helper{cmd: cmd, pid: cmd.Process.Pid, exited: make(chan struct{}), release: func() {}}
	if h.birth, err = (&controller{}).platformBirth(h.pid); err != nil || h.birth == "" {
		_ = cmd.Process.Kill()
		t.Fatalf("the helper has no birth: %q %v", h.birth, err)
	}
	go func() { _ = cmd.Wait(); close(h.exited) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = stdin.Close()
		h.waitLeader(t)
	})
	return h, stdin
}

// stopOf is a controller that holds the helper as the supervisor of an active generation and records what it is sent.
func stopOf(t *testing.T, h *helper, signals *[]syscall.Signal) *controller {
	t.Helper()
	c := fixtureController(t)
	c.bootFn = func() (string, error) { return "boot", nil }
	if err := writePrivate(c.p.pid, generationRecord{Token: strings.Repeat("c", 32), Active: false, BootUUID: "boot", Supervisor: processRecord{PID: h.pid, Birth: h.birth}}); err != nil {
		t.Fatal(err)
	}
	real := c.killFn
	c.killFn = func(pid int, birth string, signal syscall.Signal) error {
		*signals = append(*signals, signal)
		return real(pid, birth, signal)
	}
	return c
}

// The orderly exit the deactivation asks for wins: a supervisor that stops in order within the grace is sent nothing, so it
// is never ended while it cleans up.
func TestWindowsStopLetsASupervisorThatCooperatesExitInOrder(t *testing.T) {
	h, stdin := startStoppable(t, "stdin")
	var signals []syscall.Signal
	c := stopOf(t, h, &signals)
	real, calls := c.birthFn, 0
	c.birthFn = func(pid int) (string, error) {
		calls++
		if calls == 2 { // the first look is the identity check; the second is the wait for the exit
			_ = stdin.Close()
		}
		return real(pid)
	}
	if err := c.stopSupervisorWithGrace(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	h.waitLeader(t)
	if len(signals) != 0 || h.cmd.ProcessState.ExitCode() != 0 {
		t.Fatalf("the supervisor left in order but was sent %v and exited %d", signals, h.cmd.ProcessState.ExitCode())
	}
}

// One that does not stop within the grace is ended, once, with the kill, after its identity is proved again.
func TestWindowsStopEndsASupervisorThatDoesNotExitWithinTheGrace(t *testing.T) {
	h, _ := startStoppable(t, "idle")
	var signals []syscall.Signal
	c := stopOf(t, h, &signals)
	if err := c.stopSupervisorWithGrace(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	h.waitLeader(t)
	if len(signals) != 1 || signals[0] != syscall.SIGKILL || h.cmd.ProcessState.ExitCode() != winproc.TerminatedCode {
		t.Fatalf("sent %v, exit %d", signals, h.cmd.ProcessState.ExitCode())
	}
}

// The supervisor's own lifeline closing is its orderly stop: it cleans up and exits 0, where an abrupt end shows another exit
// code and leaves its generation, socket and children behind.
func TestWindowsRemoteServeEndsInOrderWhenItsLifelineCloses(t *testing.T) {
	if testing.Short() {
		t.Skip("real private embedded gateway acceptance")
	}
	c := fixtureController(t)
	t.Setenv("AGENT_REMOTE_TEST_HELPER", "1")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_REMOTE_TEST_CONTROLLER", self)
	cli := func(input string, args ...string) {
		t.Helper()
		command, err := selfArguments(args...)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, command[0], command[1:]...)
		cmd.Env = os.Environ()
		cmd.Stdin = strings.NewReader(input)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("remote %s: %v %s", args[0], err, output)
		}
	}
	input, _ := json.Marshal(map[string]any{"password": "2468", "port": port})
	cli(string(input), "configure")
	cli("", "enable")

	// The lifeline: an inheritable read end for serve, and the write end this test keeps and closes.
	var read, write windows.Handle
	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetHandleInformation(write, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		t.Fatal(err)
	}
	closeWrite := sync.OnceFunc(func() { _ = windows.CloseHandle(write) })
	defer closeWrite()
	command, _ := selfArguments("serve")
	process := exec.Command(command[0], command[1:]...)
	process.Env = append(os.Environ(), fmt.Sprintf("%s=%d", lifeline.Env, read))
	log, err := os.OpenFile(filepath.Join(c.p.state, "lifeline-test.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	process.Stdout, process.Stderr = log, log
	process.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(read)}}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	_ = windows.CloseHandle(read)
	exited := make(chan error, 1)
	go func() { exited <- process.Wait() }()
	ended := false
	t.Cleanup(func() {
		_ = c.disable()
		if !ended {
			_ = process.Process.Kill()
			<-exited
		}
	})
	serveLog := func() string {
		body, _ := os.ReadFile(filepath.Join(c.p.state, "lifeline-test.log"))
		return string(body)
	}
	deadline := time.Now().Add(60 * time.Second)
	for !c.isRunning() {
		select {
		case err := <-exited:
			ended = true
			t.Fatalf("serve exited before readiness: %v %s", err, serveLog())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("embedded gateway did not become ready: %s", serveLog())
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Pin what serve owns before it goes, so its end can be seen by handle.
	paths, err := c.childRecords()
	if err != nil || len(paths) == 0 {
		t.Fatalf("serve has no children: %v %v", paths, err)
	}
	var children []windows.Handle
	for _, path := range paths {
		var record childRecord
		if err := readPrivate(path, &record); err != nil {
			t.Fatal(err)
		}
		handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(record.PID))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(handle)
		children = append(children, handle)
	}
	select {
	case err := <-exited:
		ended = true
		t.Fatalf("serve ended while the app still held its lifeline: %v", err)
	default:
	}
	closeWrite()
	select {
	case err := <-exited:
		ended = true
		if err != nil {
			t.Fatalf("closing the lifeline did not end serve through its orderly shutdown: %v %s", err, serveLog())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve outlived the app that supervised it")
	}
	for _, child := range children {
		if event, err := windows.WaitForSingleObject(child, 30_000); err != nil || event != windows.WAIT_OBJECT_0 {
			t.Fatalf("a service child still runs: %d %v", event, err)
		}
	}
	if c.isRunning() {
		t.Fatal("serve left an active generation behind")
	}
	if record, err := c.generation(); err != nil || record != nil {
		t.Fatalf("serve left its generation record behind: %v %v", record, err)
	}
	if remaining, err := c.childRecords(); err != nil || len(remaining) != 0 {
		t.Fatalf("serve left owned children behind: %v %v", remaining, err)
	}
}
