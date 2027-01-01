//go:build windows

package winproc

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// treeMain is a group leader that starts a grandchild, and says whether it was already in its Job Object on its first
// instruction and whether a child of its own could leave the group. It then waits for the group to end.
func treeMain() {
	self, err := SelfIdentity()
	inGroup := false
	if err == nil {
		var worker *Worker
		if worker, err = VerifyService(self); err == nil {
			inGroup = true
			worker.Close()
		}
	}
	grandchild := exec.Command(os.Args[0])
	grandchild.Env = environment("idle")
	if err = grandchild.Start(); err != nil {
		fmt.Printf("tree %d %t 0 start-failed %q\n", os.Getpid(), inGroup, err.Error())
		os.Exit(3)
	}
	escaped := exec.Command(os.Args[0])
	escaped.Env = environment("idle")
	escaped.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	breakaway := "refused"
	if err = escaped.Start(); err == nil {
		breakaway = fmt.Sprintf("escaped-%d", escaped.Process.Pid)
	}
	fmt.Printf("tree %d %t %d %s\n", os.Getpid(), inGroup, grandchild.Process.Pid, breakaway)
	time.Sleep(2 * time.Minute)
}

// tree is a started group: its leader, its grandchild and the owner's hold on the group.
type tree struct {
	worker     *Worker
	cmd        *exec.Cmd
	exited     chan struct{} // closed once the leader has been waited for
	grandchild *Process      // held from the start, so its PID names it until the test closes the handle
	inGroup    bool
	breakaway  string
}

func startTree(t *testing.T) *tree {
	t.Helper()
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("tree")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	worker, err := StartGroup(cmd)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		worker.Close()
		_ = cmd.Wait()
		t.Fatalf("the leader said nothing: %v", err)
	}
	var pid, grandchildPID int
	var inGroup bool
	var breakaway string
	if _, err = fmt.Sscanf(line, "tree %d %t %d %s", &pid, &inGroup, &grandchildPID, &breakaway); err != nil || pid != cmd.Process.Pid {
		worker.Close()
		_ = cmd.Wait()
		t.Fatalf("the leader said %q (%v)", strings.TrimSpace(line), err)
	}
	grandchild, err := OpenProcess(grandchildPID, 0)
	if err != nil {
		worker.Close()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	return &tree{worker, cmd, exited, grandchild, inGroup, breakaway}
}

// waitEnded blocks until the process has ended, which a handle signals; the bound only keeps a failing test from hanging.
func waitEnded(t *testing.T, name string, p *Process) {
	t.Helper()
	event, err := windows.WaitForSingleObject(p.handle, 30_000)
	if err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("%s still runs: event %d, %v", name, event, err)
	}
}

func (tr *tree) waitLeader(t *testing.T) {
	t.Helper()
	select {
	case <-tr.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("the group leader still runs")
	}
}

// The leader reports being in its Job Object when it runs, and its grandchild is born there.
func TestWindowsStartGroupPutsTheLeaderAndItsDescendantsInTheJobObject(t *testing.T) {
	tr := startTree(t)
	defer tr.grandchild.Close()
	defer func() {
		tr.worker.Close()
		tr.waitLeader(t)
	}()
	if !tr.inGroup {
		t.Fatal("the leader was not in its Job Object when it ran")
	}
	pids, err := tr.worker.Job.PIDs()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pids, tr.cmd.Process.Pid) {
		t.Fatalf("the leader is not in the Job Object: %v", pids)
	}
	member, err := tr.grandchild.InJob(tr.worker.Job)
	if err != nil || !member {
		t.Fatalf("the leader's child is not in the Job Object: %v %v", member, err)
	}
	verified, err := VerifyService(tr.worker.ID)
	if err != nil {
		t.Fatalf("the group cannot be verified from its identity: %v", err)
	}
	verified.Close()
}

// A group has no way out: a member that asks to break away is refused, not left running unseen.
func TestWindowsStartGroupRefusesBreakaway(t *testing.T) {
	tr := startTree(t)
	defer tr.grandchild.Close()
	defer func() {
		tr.worker.Close()
		tr.waitLeader(t)
	}()
	if tr.breakaway != "refused" {
		if pid, ok := strings.CutPrefix(tr.breakaway, "escaped-"); ok {
			var escaped int
			_, _ = fmt.Sscanf(pid, "%d", &escaped)
			if process, err := OpenProcess(escaped, windows.PROCESS_TERMINATE); err == nil {
				_ = process.Terminate()
				process.Close()
			}
		}
		t.Fatalf("a member left the Job Object: %s", tr.breakaway)
	}
}

// Terminating the group ends the leader and the grandchild, with the kill exit code.
func TestWindowsTerminatingTheGroupEndsEveryMember(t *testing.T) {
	tr := startTree(t)
	defer tr.grandchild.Close()
	if err := tr.worker.Job.Terminate(); err != nil {
		t.Fatal(err)
	}
	tr.waitLeader(t)
	waitEnded(t, "the grandchild", tr.grandchild)
	if code := tr.cmd.ProcessState.ExitCode(); code != TerminatedCode {
		t.Fatalf("the leader exited %d, not %d", code, TerminatedCode)
	}
	tr.worker.Close()
}

// The owner's lifetime is the group's: closing the group ends what the leader left running, and the name goes with it.
func TestWindowsClosingTheGroupEndsEveryMemberAndFreesItsName(t *testing.T) {
	tr := startTree(t)
	defer tr.grandchild.Close()
	name, err := tr.worker.ID.ServiceJobName()
	if err != nil {
		t.Fatal(err)
	}
	tr.worker.Close()
	tr.waitLeader(t)
	waitEnded(t, "the grandchild", tr.grandchild)
	if job, err := OpenWorkerJob(name); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		if err == nil {
			job.Close()
		}
		t.Fatalf("the Job Object still has its name after its owner closed it: %v", err)
	}
}

// A creation time that is not the process's is a reused PID: refused, whether for the process or for its group.
func TestWindowsStartedGroupRefusesAReusedProcessId(t *testing.T) {
	tr := startTree(t)
	defer tr.grandchild.Close()
	defer func() {
		tr.worker.Close()
		tr.waitLeader(t)
	}()
	stale := tr.worker.ID
	stale.Birth = strings.Replace(stale.Birth, ":", ".", 1)
	if _, err := VerifyService(stale); !errors.Is(err, ErrReused) {
		t.Fatalf("a stale identity verified the group: %v", err)
	}
	if process, err := OpenIdentified(stale, windows.PROCESS_TERMINATE); !errors.Is(err, ErrReused) {
		if err == nil {
			process.Close()
		}
		t.Fatalf("a stale identity opened the process: %v", err)
	}
	process, err := OpenIdentified(tr.worker.ID, 0)
	if err != nil {
		t.Fatalf("the recorded identity was refused: %v", err)
	}
	process.Close()
}

// The leader is in its Job Object at the instant it is resumed, not only some time after: the seam that resumes it checks
// membership first. A start that assigned after resuming would let the leader run, and start children, outside the group.
func TestWindowsStartGroupAssignsTheLeaderBeforeResumingIt(t *testing.T) {
	previous := resumeThread
	var resumes int
	var member error
	resumeThread = func(handle windows.Handle) (uint32, error) {
		resumes++
		owner, err := threadOwner(handle)
		if err != nil {
			member = err
			return previous(handle)
		}
		birth, err := Birth(int(owner))
		if err != nil {
			member = err
			return previous(handle)
		}
		group, err := VerifyService(Identity{int(owner), birth})
		if err == nil {
			group.Close()
		}
		member = err
		return previous(handle)
	}
	t.Cleanup(func() { resumeThread = previous })
	tr := startTree(t)
	defer tr.grandchild.Close()
	defer func() {
		tr.worker.Close()
		tr.waitLeader(t)
	}()
	if resumes != 1 || member != nil {
		t.Fatalf("the leader was resumed %d times, and was in its Job Object at the resume: %v", resumes, member)
	}
}

// A start that cannot finish leaves no process running and no Job Object open. The leader would exit with a code of its own
// the moment it ran, so a leader that is ended by the failure path, and never ran, is told from one that ran.
func TestWindowsStartGroupThatCannotResumeKillsTheLeader(t *testing.T) {
	previous := resumeThread
	var identity Identity
	resumeThread = func(handle windows.Handle) (uint32, error) {
		owner, err := threadOwner(handle)
		if err != nil {
			return 0, err
		}
		birth, err := Birth(int(owner))
		if err != nil {
			return 0, err
		}
		identity = Identity{int(owner), birth}
		return 0, errors.New("refused for the test")
	}
	t.Cleanup(func() { resumeThread = previous })
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("exit5")
	started := make(chan error, 1)
	go func() {
		worker, err := StartGroup(cmd)
		if err == nil {
			worker.Close()
			err = errors.New("a leader that could not be resumed was reported started")
		}
		started <- err
	}()
	select {
	case err := <-started:
		if err == nil || !strings.Contains(err.Error(), "refused for the test") {
			t.Fatalf("the start answered %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the failed start left the leader suspended and was not able to reap it")
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 5 {
		t.Fatalf("the leader was not ended by the failure path before it ran: %v", cmd.ProcessState)
	}
	name, err := identity.ServiceJobName()
	if err != nil {
		t.Fatal(err)
	}
	if job, err := OpenWorkerJob(name); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		if err == nil {
			job.Close()
		}
		t.Fatalf("the failed start left its Job Object open: %v", err)
	}
	if _, err := StartGroup(exec.Command(`C:\no\such\program.exe`)); err == nil {
		t.Fatal("a program that does not exist started")
	}
}

// A leader that is not yet in the job when assignment fails is ended only by the failure path's own kill: the Job Object has
// nothing to close it for. Without that kill the suspended leader would never exit and the start would never return.
func TestWindowsStartGroupThatCannotAssignKillsTheLeader(t *testing.T) {
	previous := assignProcess
	var identity Identity
	assignProcess = func(_, process windows.Handle) error {
		pid, err := windows.GetProcessId(process)
		if err != nil {
			return err
		}
		birth, err := Birth(int(pid))
		if err != nil {
			return err
		}
		identity = Identity{int(pid), birth}
		return errors.New("assignment refused for the test")
	}
	t.Cleanup(func() { assignProcess = previous })
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("exit5")
	started := make(chan error, 1)
	go func() {
		worker, err := StartGroup(cmd)
		if err == nil {
			worker.Close()
			err = errors.New("a leader that could not be assigned was reported started")
		}
		started <- err
	}()
	select {
	case err := <-started:
		if err == nil || !strings.Contains(err.Error(), "assignment refused for the test") {
			t.Fatalf("the start answered %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the failed start left the leader suspended and was not able to reap it")
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() == 5 {
		t.Fatalf("the leader was not ended by the failure path before it ran: %v", cmd.ProcessState)
	}
	name, err := identity.ServiceJobName()
	if err != nil {
		t.Fatal(err)
	}
	if job, err := OpenWorkerJob(name); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		if err == nil {
			job.Close()
		}
		t.Fatalf("the failed start left its Job Object open: %v", err)
	}
}

var procGetProcessHandleCount = kernel32.NewProc("GetProcessHandleCount")

func handleCount(t *testing.T) uint32 {
	t.Helper()
	var count uint32
	if r, _, err := procGetProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&count))); r == 0 {
		t.Fatal(err)
	}
	return count
}

// Starting, ending and closing a group leaves no handle behind: a leak is at least a process and a Job Object handle a time.
func TestWindowsStartedGroupsLeaveNoHandlesOpen(t *testing.T) {
	cycle := func() {
		cmd := exec.Command(selfExe(t))
		cmd.Env = environment("idle")
		worker, err := StartGroup(cmd)
		if err != nil {
			t.Fatal(err)
		}
		worker.Close()
		_ = cmd.Wait()
	}
	cycle()
	const cycles = 40
	before := handleCount(t)
	for range cycles {
		cycle()
	}
	// A leak costs at least one handle a cycle, and the leak this test names, a process and a Job Object handle, costs two: the count grows by at least the number of
	// cycles. Half of that is the limit, so one runtime handle that was open at the start and closed by the end cannot hide a leak, and it is well above the Go runtime's
	// own threads and timers, which came and went with the cycles (a run once grew by 6).
	if after := handleCount(t); after >= before+cycles/2 {
		t.Fatalf("%d cycles grew the handle count from %d to %d, a leak of at least one handle every two cycles", cycles, before, after)
	}
}
