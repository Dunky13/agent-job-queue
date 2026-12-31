//go:build windows

package winproc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
)

const modeEnv = "WINPROC_TEST_MODE"

// heldOpen is the write end of the escaped child's stdin, kept reachable so it closes only when the worker dies.
var heldOpen io.WriteCloser

// TestMain turns the test binary into the processes the tests stand up: a worker, a stubborn worker,
// a daemon inside a restricted Job Object, a console helper, and a test parent standing in for the app.
func TestMain(m *testing.M) {
	switch os.Getenv(modeEnv) {
	case "":
		os.Exit(m.Run())
	case "worker":
		workerMain(false)
	case "stubborn":
		workerMain(true)
	case "sleeper":
		// It lives as long as the process that holds the write end of its stdin, so no test leaves it behind.
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "idle":
		fmt.Printf("idle %d\n", os.Getpid())
		time.Sleep(2 * time.Minute)
	case "ctrlbreak":
		pid, _ := strconv.Atoi(os.Args[1])
		if err := SendCtrlBreak(pid); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "tree":
		treeMain()
	case "exit5":
		// What a leader does the moment it runs, so a test can tell it ran from one that was ended before it could.
		os.Exit(5)
	case "counter":
		counterMain()
	case "spawner":
		spawnerMain()
	case "daemon":
		daemonMain()
	case "app":
		appMain()
	case "lifehelper":
		fmt.Printf("helper %d\n", os.Getpid())
		if !lifeline.Adopt(true) {
			fmt.Println("helper without lifeline")
			os.Exit(2)
		}
		// A runtime with nothing else running would end on a deadlock.
		time.Sleep(2 * time.Minute)
	}
	os.Exit(0)
}

// workerMain is a queue worker: it joins its own named Job Object, then waits for a break.
func workerMain(stubborn bool) {
	requireStandardIfAsked()
	job, _, err := CreateWorkerJob()
	if err == nil {
		err = job.AssignSelf()
	}
	if err != nil {
		fmt.Printf("worker 0 error %q\n", err.Error())
		os.Exit(3)
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	// A build tool inside the worker's Job Object may ask for breakaway.
	escaped := exec.Command(os.Args[0])
	escaped.Env = environment("sleeper")
	escaped.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	var holdErr error
	heldOpen, holdErr = escaped.StdinPipe()
	if err = errors.Join(holdErr, escaped.Start()); err != nil {
		fmt.Printf("worker %d breakaway-failed %q\n", os.Getpid(), err.Error())
	} else {
		fmt.Printf("worker %d breakaway-ok %d\n", os.Getpid(), escaped.Process.Pid)
	}
	<-interrupts
	for stubborn {
		<-interrupts
	}
	os.Exit(77)
}

// requireStandardIfAsked ends a child that was started as a standard user but still has administrator rights.
func requireStandardIfAsked() {
	if os.Getenv("WINPROC_STANDARD") == "" {
		return
	}
	if err := wintest.CheckProcessIsStandard(); err != nil {
		fmt.Printf("worker 0 error %q\n", err.Error())
		os.Exit(9)
	}
}

func environment(mode string, extra ...string) []string {
	return append(append(os.Environ(), modeEnv+"="+mode), extra...)
}

func startWorker(exe, mode string, flag uint32) (*exec.Cmd, int, error) {
	cmd, pid, _, err := startReporting(exe, mode, flag)
	return cmd, pid, err
}

// startReporting starts a worker the way the daemon does: a hidden console of its own, its own process
// group, and breakaway only when flag asks for it. It returns what the worker said after its PID.
func startReporting(exe, mode string, flag uint32) (*exec.Cmd, int, string, error) {
	cmd := exec.Command(exe)
	cmd.Env = environment(mode)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE | windows.CREATE_NEW_PROCESS_GROUP | flag, HideWindow: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, "", err
	}
	if err = cmd.Start(); err != nil {
		return nil, 0, "", err
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, 0, "", err
	}
	var pid int
	if _, err = fmt.Sscanf(line, "worker %d", &pid); err != nil || pid == 0 {
		_ = cmd.Process.Kill()
		return nil, 0, "", fmt.Errorf("worker said %q", line)
	}
	_, rest, _ := strings.Cut(strings.TrimSpace(line), strconv.Itoa(pid)+" ")
	return cmd, pid, rest, nil
}

// breakFunc sends CTRL_BREAK from a helper with no console of its own.
func breakFunc(exe string) func(int) error {
	return func(pid int) error {
		cmd := exec.Command(exe, strconv.Itoa(pid))
		cmd.Env = environment("ctrlbreak")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		return cmd.Run()
	}
}

func selfExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func identityOf(t *testing.T, pid int) Identity {
	t.Helper()
	birth, err := Birth(pid)
	if err != nil {
		t.Fatal(err)
	}
	return Identity{pid, birth}
}

func exitCode(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return cmd.ProcessState.ExitCode()
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the process did not exit")
		return -1
	}
}

// A queue job's worker is identified by PID, creation time and named Job Object, never its image. A
// re-adopted worker is cancelled from the record alone, after its image was renamed, by a break first.
func TestWindowsReadoptedWorkerIsCancelledAfterRenameByBreak(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "queue-old.exe"), filepath.Join(dir, "queue-new.exe")
	data, err := os.ReadFile(selfExe(t))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(first, data, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, pid, err := startWorker(first, "worker", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	// The installer renames the image of a running process.
	if err = wintest.RenameImage(first, second); err != nil {
		t.Fatal(err)
	}
	// What a restarted daemon has: the record, with no handle from the first run.
	identity := identityOf(t, pid)
	worker, err := Verify(identity)
	if err != nil {
		t.Fatalf("a worker whose image was renamed is not recognised: %v", err)
	}
	defer worker.Close()
	pids, err := worker.Job.PIDs()
	if err != nil || len(pids) != 1 || pids[0] != pid {
		t.Fatalf("job members %v, %v", pids, err)
	}
	if err = worker.Cancel(breakFunc(second), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 77 {
		t.Fatalf("exit code %d: the worker was terminated, so CTRL_BREAK did not reach it", code)
	}
	if _, err = Verify(identity); !errors.Is(err, ErrExited) {
		t.Fatalf("a cancelled worker verifies as %v", err)
	}
}

// A PID that is reused has another creation time, and a record naming the old one is refused. A process
// that is not in the Job Object the record names is refused too.
func TestWindowsReusedProcessIdIsRefused(t *testing.T) {
	cmd, pid, err := startWorker(selfExe(t), "worker", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	identity := identityOf(t, pid)
	worker, err := Verify(identity)
	if err != nil {
		t.Fatal(err)
	}
	worker.Close()
	other := identity
	other.Birth = strings.Replace(identity.Birth, ":", ".", 1)
	if _, err = Verify(other); !errors.Is(err, ErrReused) {
		t.Fatalf("a different creation time verified as %v", err)
	}
}

func TestWindowsProcessOutsideTheRecordedJobObjectIsRefused(t *testing.T) {
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("sleeper")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill() })
	identity := identityOf(t, cmd.Process.Pid)
	name, err := identity.JobName()
	if err != nil {
		t.Fatal(err)
	}
	// Someone else holds the name the record points at, and the process is not in it.
	squatter, err := createNamedJob(name, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	if err != nil {
		t.Fatal(err)
	}
	defer squatter.Close()
	if _, err = Verify(identity); !errors.Is(err, ErrNotMember) {
		t.Fatalf("a process outside its recorded Job Object verified as %v", err)
	}
}

// A named Job Object loses its name when its last handle closes, even while members live. That is why the
// daemon keeps a handle for the queue job's lifetime.
func TestWindowsJobObjectNameEndsWithItsLastHandle(t *testing.T) {
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("sleeper")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill() })
	identity := identityOf(t, cmd.Process.Pid)
	name, _ := identity.JobName()
	job, err := createNamedJob(name, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	if err != nil {
		t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(job.handle, process); err != nil {
		t.Fatal(err)
	}
	if again, err := OpenWorkerJob(name); err != nil {
		t.Fatalf("the Job Object cannot be reopened while a handle is open: %v", err)
	} else {
		again.Close()
	}
	job.Close()
	if reopened, err := OpenWorkerJob(name); err == nil {
		reopened.Close()
		t.Fatal("the name outlived its last handle")
	}
	if running, _ := OpenProcess(cmd.Process.Pid, 0); running == nil || !running.Running() {
		t.Fatal("the member died with the handle")
	} else {
		running.Close()
	}
}

// Cancelling holds the worker's process handle, which pins the PID: nothing sent to it can reach
// another process that reuses the number.
func TestWindowsCancelKeepsTheVerifiedProcessPinned(t *testing.T) {
	cmd, pid, err := startWorker(selfExe(t), "stubborn", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	worker, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	// The worker dies and the test lets go of its own handle, so only the verified Worker holds the PID.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	var pinned bool
	err = worker.Cancel(func(target int) error {
		holder, openErr := OpenProcess(target, 0)
		if openErr == nil {
			holder.Close()
		}
		pinned = openErr == nil
		return errors.New("no console left")
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !pinned {
		t.Fatal("the PID was free while a break was being sent to it")
	}
}

func TestWindowsCancelTerminatesAWorkerThatIgnoresTheBreak(t *testing.T) {
	cmd, pid, err := startWorker(selfExe(t), "stubborn", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	worker, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if err = worker.Cancel(breakFunc(selfExe(t)), 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != TerminatedCode {
		t.Fatalf("exit code %d, want the Job Object termination code %d", code, TerminatedCode)
	}
}

func TestWindowsWorkerJobNameInUseIsRefused(t *testing.T) {
	first, _, err := CreateWorkerJob()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, _, err := CreateWorkerJob(); !errors.Is(err, ErrJobExists) {
		if err == nil {
			second.Close()
		}
		t.Fatalf("a second job for the same process gave %v", err)
	}
}

// restrictedRun is a stand-in daemon inside a Job Object the test limits.
type restrictedRun struct {
	t      *testing.T
	handle windows.Handle
	stdin  io.Writer
	out    *bufio.Reader
	first  map[string]any
}

func (r *restrictedRun) read() map[string]any {
	r.t.Helper()
	line, err := r.out.ReadString('\n')
	if err != nil {
		r.t.Fatalf("no report: %v", err)
	}
	report := map[string]any{}
	if err = json.Unmarshal([]byte(line), &report); err != nil {
		r.t.Fatalf("report %q: %v", line, err)
	}
	return report
}

// finish lets the stand-in cancel its worker and returns its final report.
func (r *restrictedRun) finish() map[string]any {
	r.t.Helper()
	if _, err := io.WriteString(r.stdin, "finish\n"); err != nil {
		r.t.Fatal(err)
	}
	return r.read()
}

// restricted starts a stand-in daemon inside a Job Object with the given limits and returns its first report.
func restricted(t *testing.T, flags, ui uint32, standard bool) *restrictedRun {
	t.Helper()
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(handle) })
	if err = setLimits(handle, flags); err != nil {
		t.Fatal(err)
	}
	if ui != 0 {
		restrictions := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{UIRestrictionsClass: ui}
		if _, err = windows.SetInformationJobObject(handle, windows.JobObjectBasicUIRestrictions, uintptr(unsafe.Pointer(&restrictions)), uint32(unsafe.Sizeof(restrictions))); err != nil {
			t.Fatal(err)
		}
	}
	var stdin io.Writer
	var out io.Reader
	var process windows.Handle
	if standard {
		child, err := wintest.Start(selfExe(t), nil, environment("daemon", "WINPROC_STANDARD=1"), 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(child.Kill)
		stdin, out, process = child.Stdin, child.Stdout, child.Process
	} else {
		cmd := exec.Command(selfExe(t))
		cmd.Env = environment("daemon")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if out, err = cmd.StdoutPipe(); err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill() })
		stdin = in
		// The child waits for the go line, so it is in the Job Object before it does anything.
		if process, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(process)
	}
	if err = windows.AssignProcessToJobObject(handle, process); err != nil {
		t.Fatalf("cannot place a process in the test Job Object: %v", err)
	}
	if _, err = io.WriteString(stdin, "go\n"); err != nil {
		t.Fatal(err)
	}
	run := &restrictedRun{t: t, handle: handle, stdin: stdin, out: bufio.NewReader(out)}
	run.first = run.read()
	return run
}

// daemonMain stands in for the queue daemon inside a restricted Job Object: it reports what it may do and
// starts a worker the way the daemon does, then cancels it when told to finish.
func daemonMain() {
	requireStandardIfAsked()
	reader := bufio.NewReader(os.Stdin)
	_, _ = reader.ReadString('\n')
	report := map[string]any{}
	limits, err := ImmediateLimits()
	report["inJob"], report["breakaway"], report["ui"] = limits.InJob, limits.Breakaway, limits.UILimits
	if err != nil {
		report["error"] = err.Error()
	}
	flag, _ := BreakawayFlag()
	report["flag"] = flag != 0
	exe, _ := os.Executable()
	cmd, pid, startErr := startWorker(exe, "worker", flag)
	var worker *Worker
	if startErr != nil {
		report["startError"] = startErr.Error()
	} else {
		defer func() { _ = cmd.Process.Kill() }()
		report["worker"] = pid
		birth, _ := Birth(pid)
		identity := Identity{pid, birth}
		var verifyErr error
		if worker, verifyErr = Verify(identity); verifyErr != nil {
			report["verifyError"] = verifyErr.Error()
		}
	}
	// Breakaway is only allowed when the immediate Job Object says so.
	forced := exec.Command(exe)
	forced.Env = environment("sleeper")
	forced.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	forcedStdin, _ := forced.StdinPipe()
	if err = forced.Start(); err != nil {
		report["forcedBreakaway"] = err.Error()
	} else {
		report["forcedBreakaway"] = "started"
		_ = forcedStdin.Close()
		_ = forced.Wait()
	}
	line, _ := json.Marshal(report)
	fmt.Println(string(line))
	_, _ = reader.ReadString('\n')
	final := map[string]any{}
	if worker != nil {
		final["cancelled"] = worker.Cancel(breakFunc(exe), 15*time.Second) == nil
		worker.Close()
		_ = cmd.Wait()
		final["exit"] = cmd.ProcessState.ExitCode()
	}
	line, _ = json.Marshal(final)
	fmt.Println(string(line))
	os.Exit(0)
}

// A daemon inside a Job Object that does not allow breakaway (a terminal or IDE) starts, tracks and
// cancels a worker, because the worker nests its own Job Object, and it is not given the flag the
// Job Object would refuse.
func TestWindowsDaemonInsideAJobWithoutBreakawayStartsTracksAndCancelsAWorker(t *testing.T) {
	run := restricted(t, 0, 0, false)
	if run.first["inJob"] != true || run.first["breakaway"] != false || run.first["flag"] != false {
		t.Fatalf("immediate limits %v", run.first)
	}
	if run.first["worker"] == nil || run.first["verifyError"] != nil {
		t.Fatalf("worker not tracked: %v", run.first)
	}
	if message, _ := run.first["forcedBreakaway"].(string); message == "started" {
		t.Fatalf("CREATE_BREAKAWAY_FROM_JOB worked in a Job Object that forbids it: %v", run.first)
	}
	if final := run.finish(); final["cancelled"] != true || final["exit"] != float64(77) {
		t.Fatalf("worker not cancelled: %v", final)
	}
}

// With breakaway allowed the daemon uses it, and a command a worker starts with
// CREATE_BREAKAWAY_FROM_JOB runs instead of failing with access denied.
func TestWindowsBreakawayRunsWhereTheImmediateJobAllowsIt(t *testing.T) {
	run := restricted(t, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, 0, false)
	if run.first["breakaway"] != true || run.first["flag"] != true || run.first["forcedBreakaway"] != "started" {
		t.Fatalf("%v", run.first)
	}
	if final := run.finish(); final["cancelled"] != true {
		t.Fatalf("%v", final)
	}
}

// The same scenarios as a standard user, whose whole process (not a thread) is restricted: the daemon stand-in,
// the worker it starts, the worker's self-assignment, its breakaway and the cancel all run without administrator rights.
func TestWindowsDaemonInsideAJobWithoutBreakawayStartsTracksAndCancelsAWorkerAsStandardUser(t *testing.T) {
	run := restricted(t, 0, 0, true)
	if run.first["breakaway"] != false || run.first["flag"] != false || run.first["worker"] == nil || run.first["startError"] != nil || run.first["verifyError"] != nil {
		t.Fatalf("%v", run.first)
	}
	if final := run.finish(); final["cancelled"] != true || final["exit"] != float64(77) {
		t.Fatalf("worker not cancelled: %v", final)
	}
}

func TestWindowsBreakawayRunsWhereTheImmediateJobAllowsItAsStandardUser(t *testing.T) {
	run := restricted(t, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, 0, true)
	if run.first["breakaway"] != true || run.first["flag"] != true || run.first["forcedBreakaway"] != "started" || run.first["startError"] != nil {
		t.Fatalf("%v", run.first)
	}
	if final := run.finish(); final["cancelled"] != true {
		t.Fatalf("%v", final)
	}
}

// A worker started as a standard user joins its own Job Object (AssignSelf), starts a command that breaks away,
// and is cancelled by CTRL_BREAK from its recorded identity.
func TestWindowsWorkerJoinsItsJobObjectAndIsCancelledAsStandardUser(t *testing.T) {
	child, err := wintest.Start(selfExe(t), nil, environment("worker", "WINPROC_STANDARD=1"), windows.CREATE_NEW_CONSOLE|windows.CREATE_NEW_PROCESS_GROUP)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(child.Kill)
	line, err := bufio.NewReader(child.Stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var pid, escaped int
	if _, err = fmt.Sscanf(line, "worker %d breakaway-ok %d", &pid, &escaped); err != nil || pid != child.Pid {
		t.Fatalf("the standard-user worker said %q", line)
	}
	worker, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if err = worker.Cancel(breakFunc(selfExe(t)), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if event, err := windows.WaitForSingleObject(child.Process, 20000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("the worker did not exit: %v %v", event, err)
	}
	var code uint32
	if err = windows.GetExitCodeProcess(child.Process, &code); err != nil || code != 77 {
		t.Fatalf("exit code %d, %v: the worker was terminated, so CTRL_BREAK did not reach it", code, err)
	}
}

// A console with no window (CREATE_NO_WINDOW) still receives CTRL_BREAK, and unlike a new visible console it cannot be handed
// to Windows Terminal when that is the default terminal. The queue starts its workers this way.
func TestWindowsBreakReachesAWorkerStartedWithoutAWindow(t *testing.T) {
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("worker")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "worker ") || strings.HasPrefix(line, "worker 0") {
		t.Fatalf("the worker said %q, %v", line, err)
	}
	worker, err := Verify(identityOf(t, cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if err = worker.Cancel(breakFunc(selfExe(t)), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 77 {
		t.Fatalf("exit code %d: the break did not reach a worker with a windowless console", code)
	}
}

func TestWindowsWorkerJobObjectAllowsABuildToolToBreakAway(t *testing.T) {
	cmd, pid, result, err := startReporting(selfExe(t), "worker", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var escaped int
	if _, err = fmt.Sscanf(result, "breakaway-ok %d", &escaped); err != nil {
		t.Fatalf("a command started with CREATE_BREAKAWAY_FROM_JOB inside the worker did not run: %s", result)
	}
	worker, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatal(err)
	}
	// The process that broke away is no longer cancelled with the worker, like a process that
	// leaves its process group on macOS.
	members, err := worker.Job.PIDs()
	if err != nil || len(members) != 1 || members[0] != pid {
		t.Fatalf("job members %v, %v", members, err)
	}
	worker.Close()
	// The worker holds its own handle, so a restarted daemon can reopen the Job Object by name.
	reopened, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatalf("the Job Object cannot be reopened by name: %v", err)
	}
	reopened.Close()
}

// A worker joins its own Job Object under a parent
// that has UI limits, and is then in both.
func TestWindowsWorkerNestsItsJobObjectUnderAParentWithUILimits(t *testing.T) {
	run := restricted(t, 0, windows.JOB_OBJECT_UILIMIT_HANDLES, false)
	if run.first["ui"] != float64(windows.JOB_OBJECT_UILIMIT_HANDLES) {
		t.Fatalf("the parent's UI limits were not applied: %v", run.first)
	}
	if run.first["startError"] != nil || run.first["verifyError"] != nil || run.first["worker"] == nil {
		t.Fatalf("the worker could not nest: %v", run.first)
	}
	pid := int(run.first["worker"].(float64))
	process, err := OpenProcess(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	if in, err := process.InJob(&Job{run.handle}); err != nil || !in {
		t.Fatalf("the worker is not in the parent Job Object: %v %v", in, err)
	}
	worker, err := Verify(identityOf(t, pid))
	if err != nil {
		t.Fatalf("the worker is not in its own Job Object: %v", err)
	}
	worker.Close()
	if final := run.finish(); final["cancelled"] != true {
		t.Fatalf("%v", final)
	}
}

// A refused self-assignment names the Job Object the process is in, without guessing a cause.
func TestWindowsRefusedSelfAssignmentReportsTheImmediateLimits(t *testing.T) {
	// An invalid handle makes the real assignment fail.
	err := (&Job{}).AssignSelf()
	if err == nil || !strings.Contains(err.Error(), "cannot join the worker Job Object") || strings.Contains(err.Error(), "because") {
		t.Fatalf("%v", err)
	}
}

// helperReport is what the stand-in app printed: the helper and the queue job's worker.
type helperReport struct{ helper, worker int }

// The test parent stands in for the app: it is in a kill-on-close Job Object, holds the lifeline and
// starts a helper and a worker. Killing it ends the helper, and the queue job's worker, which broke
// away, keeps running. Each guard also works alone.
func TestWindowsKillingTheAppEndsTheHelpersButNotTheQueueJob(t *testing.T) {
	for name, guards := range map[string][2]bool{
		"kill-on-close job and lifeline": {true, true},
		"lifeline only":                  {false, true},
		"kill-on-close job only":         {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			app := exec.Command(selfExe(t))
			app.Env = environment("app")
			if !guards[0] {
				app.Env = append(app.Env, "WINPROC_NO_JOB=1")
			}
			if !guards[1] {
				app.Env = append(app.Env, "WINPROC_NO_LIFELINE=1")
			}
			out, err := app.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var appStderr strings.Builder
			app.Stderr = &appStderr
			if err = app.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = app.Process.Kill() })
			// A stuck app ends the test rather than the whole run.
			stuck := time.AfterFunc(60*time.Second, func() { _ = app.Process.Kill(); _ = out.Close() })
			defer stuck.Stop()
			reader := bufio.NewReader(out)
			var report helperReport
			var helperProcess, workerProcess windows.Handle
			for report.helper == 0 || report.worker == 0 {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("the app reported %+v then %v\n%s", report, err, appStderr.String())
				}
				if strings.HasPrefix(line, "app error") {
					t.Fatal(line)
				}
				var pid int
				if _, err = fmt.Sscanf(line, "helper %d", &pid); err == nil && report.helper == 0 {
					report.helper = pid
					helperProcess, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
					if err != nil {
						t.Fatal(err)
					}
				}
				if _, err = fmt.Sscanf(line, "worker %d", &pid); err == nil && report.worker == 0 {
					report.worker = pid
					workerProcess, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Cleanup(func() {
				_ = windows.TerminateProcess(workerProcess, 1)
				_ = windows.CloseHandle(workerProcess)
				_ = windows.CloseHandle(helperProcess)
			})
			if err = app.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			event, err := windows.WaitForSingleObject(helperProcess, 20000)
			if err != nil || event != windows.WAIT_OBJECT_0 {
				t.Fatalf("the helper outlived the app: %v %v", event, err)
			}
			var code uint32
			_ = windows.GetExitCodeProcess(helperProcess, &code)
			if guards[1] && !guards[0] && code != 143 {
				t.Fatalf("helper exit code %d: the lifeline did not end it", code)
			}
			if !guards[1] && code == 143 {
				t.Fatal("the lifeline ended a helper that had none")
			}
			if event, _ = windows.WaitForSingleObject(workerProcess, 500); event != uint32(windows.WAIT_TIMEOUT) {
				t.Fatal("the queue job's worker died with the app")
			}
		})
	}
}

// appMain is the test parent standing in for the app.
func appMain() {
	exe, _ := os.Executable()
	var flag uint32
	if os.Getenv("WINPROC_NO_JOB") == "" {
		if _, err := JoinKillOnClose(); err != nil {
			fmt.Println("app error", err)
			os.Exit(1)
		}
		flag, _ = BreakawayFlag()
	}
	mode := "lifehelper"
	if os.Getenv("WINPROC_NO_LIFELINE") != "" {
		mode = "idle"
	}
	helper := exec.Command(exe)
	helper.Env = environment(mode)
	helper.Stdout, helper.Stderr = os.Stdout, os.Stderr
	var parent *lifeline.Parent
	if mode == "lifehelper" {
		var err error
		if parent, err = lifeline.Attach(helper); err != nil {
			fmt.Println("app error", err)
			os.Exit(1)
		}
	}
	if err := helper.Start(); err != nil {
		fmt.Println("app error", err)
		os.Exit(1)
	}
	if parent != nil {
		parent.Started()
	}
	if mode == "idle" {
		// The idle helper prints its own PID as "idle N"; the app names it the way the others do.
		fmt.Printf("helper %d\n", helper.Process.Pid)
	}
	queued := exec.Command(exe)
	queued.Env = environment("worker")
	queued.Stdout, queued.Stderr = os.Stdout, os.Stderr
	queued.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | flag, HideWindow: true}
	if err := queued.Start(); err != nil {
		fmt.Println("app error", err)
		os.Exit(1)
	}
	time.Sleep(2 * time.Minute)
}

func TestWindowsBootIdentityIsAStableUUID(t *testing.T) {
	first, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := BootIdentity()
	if _, valid := census.ParseBootIdentity(first); !valid || first != second {
		t.Fatalf("boot identity %q then %q", first, second)
	}
}

// The boot time tracks the real boot (the tick count since boot says when that was), so it is not a constant.
func TestWindowsBootTimeMatchesTheTickCount(t *testing.T) {
	booted, err := BootTime()
	if err != nil {
		t.Fatal(err)
	}
	difference := time.Since(booted) - windows.DurationSinceBoot()
	if difference < -time.Minute || difference > time.Minute {
		t.Fatalf("boot time %v is %v off the tick count", booted, difference)
	}
}

// A standard user cannot open the System process, so the boot identity must not need a handle to it.
func TestWindowsBootIdentityAsStandardUser(t *testing.T) {
	elevated, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	wintest.AsStandardUser(t, func() {
		if _, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, systemProcess); err == nil {
			t.Log("this Windows build lets a standard user open the System process")
		}
		got, err := BootIdentity()
		if err != nil || got != elevated {
			t.Fatalf("boot identity as a standard user: %q, %v (elevated %q)", got, err, elevated)
		}
	})
}

// Verifying a recorded worker and reopening its Job Object work without administrator rights.
func TestWindowsVerifyAndOpenWorkerJobAsStandardUser(t *testing.T) {
	// The worker is a standard user's own process, so its default DACL names that user, as in real use.
	child, err := wintest.Start(selfExe(t), nil, environment("worker", "WINPROC_STANDARD=1"), windows.CREATE_NEW_CONSOLE|windows.CREATE_NEW_PROCESS_GROUP)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(child.Kill)
	if line, err := bufio.NewReader(child.Stdout).ReadString('\n'); err != nil || !strings.HasPrefix(line, "worker ") || strings.HasPrefix(line, "worker 0") {
		t.Fatalf("the worker said %q, %v", line, err)
	}
	pid := child.Pid
	identity := identityOf(t, pid)
	wintest.AsStandardUser(t, func() {
		birth, err := Birth(pid)
		if err != nil || birth != identity.Birth {
			t.Fatalf("birth as a standard user: %q, %v", birth, err)
		}
		worker, err := Verify(identity)
		if err != nil {
			t.Fatalf("a standard user cannot verify its own worker: %v", err)
		}
		defer worker.Close()
		if pids, err := worker.Job.PIDs(); err != nil || len(pids) != 1 || pids[0] != pid {
			t.Fatalf("job members %v, %v", pids, err)
		}
	})
}

// A standard user can create its worker Job Object and reopen it by name. Assigning the process itself is not
// covered here: it acts on the process token, which a thread token does not replace.
func TestWindowsWorkerJobObjectCanBeCreatedAndReopenedAsStandardUser(t *testing.T) {
	restore, err := wintest.Impersonate()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	job, _, err := CreateWorkerJob()
	if err != nil {
		t.Fatalf("a standard user cannot create its worker Job Object: %v", err)
	}
	defer job.Close()
	reopened, err := OpenWorkerJob(mustJobName(t))
	if err != nil {
		t.Fatalf("a standard user cannot reopen its Job Object: %v", err)
	}
	reopened.Close()
}

func mustJobName(t *testing.T) string {
	t.Helper()
	identity, err := SelfIdentity()
	if err != nil {
		t.Fatal(err)
	}
	name, err := identity.JobName()
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func TestWindowsBirthMatchesTheCensusForm(t *testing.T) {
	birth, err := Birth(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	table, err := census.Parse(fmt.Sprintf("%d %d 0 R %s\n", os.Getpid(), os.Getpid(), birth), census.Observer{PID: os.Getpid(), PGID: os.Getpid()})
	if err != nil || table[os.Getpid()].Birth != birth {
		t.Fatalf("census rejects birth %q: %v", birth, err)
	}
	if _, err = Birth(1 << 30); err == nil {
		t.Fatal("a process that does not exist has a birth")
	}
}

func TestWindowsHostAndProcessCounters(t *testing.T) {
	memory, err := HostMemory()
	if err != nil || memory.TotalPhys == 0 || memory.AvailPhys == 0 || memory.AvailPhys > memory.TotalPhys || memory.Load > 100 {
		t.Fatalf("host memory %+v, %v", memory, err)
	}
	first, err := HostCPUTimes()
	if err != nil || first.Kernel == 0 {
		t.Fatalf("host CPU times %+v, %v", first, err)
	}
	process, err := OpenProcess(os.Getpid(), windows.PROCESS_VM_READ)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	counters, err := process.Counters()
	if err != nil || counters.PrivateBytes == 0 || counters.CPUNanoseconds == 0 {
		t.Fatalf("process counters %+v, %v", counters, err)
	}
}

// Paging counters are cumulative since boot: the system has paged something in, and a later reading is never lower.
func TestWindowsPagingCountersAreCumulative(t *testing.T) {
	firstIn, firstOut, err := Paging()
	if err != nil {
		t.Fatal(err)
	}
	secondIn, secondOut, err := Paging()
	if err != nil {
		t.Fatal(err)
	}
	if secondIn < firstIn || secondOut < firstOut || firstIn != firstOut || secondIn != secondOut {
		t.Fatalf("pages in %d then %d, out %d then %d: both mirror the page-file writes and neither falls", firstIn, secondIn, firstOut, secondOut)
	}
}

var procSetSystemTime = kernel32.NewProc("SetSystemTime")

func setClock(at time.Time) error {
	at = at.UTC()
	value := windows.Systemtime{Year: uint16(at.Year()), Month: uint16(at.Month()), DayOfWeek: uint16(at.Weekday()), Day: uint16(at.Day()), Hour: uint16(at.Hour()), Minute: uint16(at.Minute()), Second: uint16(at.Second()), Milliseconds: uint16(at.Nanosecond() / 1e6)}
	if r, _, err := procSetSystemTime.Call(uintptr(unsafe.Pointer(&value))); r == 0 {
		return err
	}
	return nil
}

// Setting the clock does not change the boot identity: a change mid-boot would wedge shared slots.
func TestWindowsAloneBootIdentitySurvivesSteppingTheClock(t *testing.T) {
	// Setting the clock disturbs other tests and a killed run leaves it wrong, so CI runs this one alone
	// (see scripts/test-go-windows-clock.sh) and a plain `go test` leaves the clock alone.
	if os.Getenv("WINPROC_STEP_CLOCK") == "" {
		t.Skip("set WINPROC_STEP_CLOCK=1 to step the clock; CI does so in its own step")
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeSystemtimePrivilege"), &luid); err != nil {
		t.Fatal(err)
	}
	privileges := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}}}
	_ = windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil)
	// The cache would hide a change, so the process table is read afresh each time.
	before, err := readBootTime()
	if err != nil {
		t.Fatal(err)
	}
	const step = 10 * time.Minute
	before0 := time.Now()
	if err = setClock(before0.Add(step)); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("setting the clock needs an elevated token, which the hosted runners have")
		}
		t.Fatal(err)
	}
	// The clock goes back by the same step even if an assertion fails.
	defer func() { _ = setClock(time.Now().Add(-step)) }()
	if jumped := time.Now().Round(0).Sub(before0.Round(0)) - step; jumped < -time.Minute || jumped > time.Minute {
		t.Fatalf("the clock did not move about %v: %v off", step, jumped)
	}
	after, err := readBootTime()
	if err != nil {
		t.Fatal(err)
	}
	if !before.Equal(after) {
		t.Fatalf("boot time %v became %v when the clock was stepped", before, after)
	}
}

func TestWindowsSurvivorsFollowCreationTimes(t *testing.T) {
	const second = uint64(time.Second)
	births := map[int]uint64{11: 120 * second, 12: 90 * second, 13: 130 * second, 14: 119 * second, 16: 110 * second}
	birthOf := func(pid int) (uint64, bool, bool) {
		switch pid {
		case 20:
			return 0, true, false // gone
		case 21:
			return 0, false, true // cannot be opened
		}
		return births[pid], false, false
	}
	// The worker is PID 1, born at 100 s. 11 and 16 were started after it. 12 has a stale parent PID that matches and
	// predates the worker. 13 is 11's later child, 14 is 11's child but older than 11. 20 is gone. 21 cannot be opened.
	children := map[int][]int{1: {11, 12, 20, 21, 16}, 11: {13, 14}}
	if got, want := survivors(children, 1, 100*second, 0, birthOf), []int{11, 21, 16, 13}; !slices.Equal(got, want) {
		t.Fatalf("survivors %v, want %v (stale parents and older children are not survivors; an unreadable process is)", got, want)
	}
	// A live impostor holding the leader's PID since 115 s owns what was created after it: 11, and so 13.
	if got, want := survivors(children, 1, 100*second, 115*second, birthOf), []int{21, 16}; !slices.Equal(got, want) {
		t.Fatalf("with an impostor: %v, want %v", got, want)
	}
}

// A live process whose parent PID is stale, and which is older than the recorded worker, is not a survivor of it; its
// real child is, and a process holding the PID under another birth does not own the worker's children.
func TestWindowsDescendantsIgnoreAProcessOlderThanTheRecordedLeader(t *testing.T) {
	child := exec.Command(selfExe(t))
	child.Env = environment("sleeper")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = child.Wait() })
	own, err := Birth(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	found, err := Descendants(os.Getpid(), own)
	if err != nil || !slices.Contains(found, child.Process.Pid) {
		t.Fatalf("a child of the recorded process is missing: %v, %v", found, err)
	}
	born, err := Birth(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	nanos, _ := BirthNanos(born)
	later := time.Unix(0, int64(nanos)).UTC().Add(time.Second).Format(BirthLayout)
	found, err = Descendants(os.Getpid(), later)
	if err != nil || slices.Contains(found, child.Process.Pid) {
		t.Fatalf("a process older than the recorded leader counted as its survivor: %v, %v", found, err)
	}
}

// A birth that is not one fails the scan whether or not the PID has children: a corrupt record never reads as an empty group.
func TestWindowsDescendantsRefuseARecordedBirthThatIsNotOne(t *testing.T) {
	if _, err := Descendants(1<<30, "not a birth"); err == nil {
		t.Fatal("a corrupt recorded birth was accepted")
	}
}

// A command runs inline in a worker's slot only when a chain of live parents, none younger than its child, leads to the
// worker with its recorded birth. A stale parent PID that now names the worker's number must not satisfy it.
func TestWindowsParentChainToTheWorkerRefusesStaleAndUnreadableParents(t *testing.T) {
	const second = uint64(1e9)
	births := map[int]uint64{1: 100 * second, 2: 110 * second, 3: 120 * second, 4: 50 * second, 5: 130 * second}
	birthOf := func(pid int) (uint64, bool, bool) {
		born, ok := births[pid]
		return born, pid == 9, !ok && pid != 9
	}
	parents := map[int]int{2: 1, 3: 2, 4: 1, 5: 7, 7: 99}
	cases := []struct {
		name      string
		pid, root int
		recorded  uint64
		want      bool
	}{
		{"a grandchild through live parents", 3, 1, 100 * second, true},
		{"a child", 2, 1, 100 * second, true},
		{"older than the worker, with a stale parent PID that equals the worker's", 4, 1, 100 * second, false},
		{"a root that now has another birth", 3, 1, 90 * second, false},
		{"a parent that cannot be read", 5, 1, 100 * second, false},
		{"the worker itself", 1, 1, 100 * second, false},
		{"a parent that is gone", 6, 1, 100 * second, false},
	}
	parents[6] = 9
	births[6] = 140 * second
	for _, c := range cases {
		if got := chainReaches(parents, c.pid, c.root, c.recorded, birthOf); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// EnumPageFilesW counts pages, so the figure is pages times the page size, summed over every page file.
func TestPageFileUseSumsPagesAsBytes(t *testing.T) {
	pageFileLock.Lock()
	defer pageFileLock.Unlock()
	pageFilePages = 0
	for _, inUse := range []uintptr{3, 4} {
		if addPageFile(0, &enumPageFileInformation{TotalInUse: inUse}, 0) != 1 {
			t.Fatal("the callback must ask for the next page file")
		}
	}
	got, err := pageFileBytes(true, nil, pageFilePages)
	if err != nil || got != 7*uint64(os.Getpagesize()) {
		t.Fatalf("seven pages are %d bytes, %v", got, err)
	}
}

// No page file is no use, not a failure of the host sample; a real error is not hidden as none.
func TestNoPageFileReadsAsNoneAndARealErrorIsReturned(t *testing.T) {
	if got, err := pageFileBytes(false, syscall.Errno(0), 0); err != nil || got != 0 {
		t.Fatalf("a FALSE with no error read as %d, %v", got, err)
	}
	if _, err := pageFileBytes(false, windows.ERROR_ACCESS_DENIED, 0); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("a real error was %v", err)
	}
}

// The live figure is real page-file use: within the commit limit, which is physical memory plus the page files.
func TestPageFileInUseIsWithinTheCommitLimit(t *testing.T) {
	used, err := PageFileInUse()
	if err != nil {
		t.Fatal(err)
	}
	memory, err := HostMemory()
	if err != nil {
		t.Fatal(err)
	}
	if used > memory.TotalCommit {
		t.Fatalf("page file use %d exceeds the commit limit %d", used, memory.TotalCommit)
	}
}
