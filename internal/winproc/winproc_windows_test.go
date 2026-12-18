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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"golang.org/x/sys/windows"
)

const modeEnv = "WINPROC_TEST_MODE"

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
	case "ctrlbreak":
		pid, _ := strconv.Atoi(os.Args[1])
		if err := SendCtrlBreak(pid); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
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
		time.Sleep(2 * time.Minute)
	}
	os.Exit(0)
}

// heldOpen is the write end of the escaped child's stdin, kept reachable so it closes only when the worker dies.
var heldOpen io.WriteCloser

// workerMain is a queue worker: it joins its own named Job Object, then waits for a break.
func workerMain(stubborn bool) {
	if os.Getenv("WINPROC_FAIL_ASSIGN") != "" {
		assignSelf = func(windows.Handle) error { return windows.ERROR_ACCESS_DENIED }
	}
	job, err := CreateWorkerJob(WorkerJobName(os.Getpid()))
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
	var err2 error
	heldOpen, err2 = escaped.StdinPipe()
	if err = errors.Join(err2, escaped.Start()); err != nil {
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

func environment(mode string, extra ...string) []string {
	return append(append(os.Environ(), modeEnv+"="+mode), extra...)
}

// startWorker starts a worker the way the daemon does: a hidden console of its own, its own process
// group, and breakaway only when flag asks for it.
func startWorker(exe, mode string, flag uint32) (*exec.Cmd, int, error) {
	cmd, pid, _, err := startReporting(exe, mode, flag)
	return cmd, pid, err
}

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
	var rest string
	if _, err = fmt.Sscanf(line, "worker %d", &pid); err != nil || pid == 0 {
		_ = cmd.Process.Kill()
		return nil, 0, "", fmt.Errorf("worker said %q", line)
	}
	_, rest, _ = strings.Cut(strings.TrimSpace(line), strconv.Itoa(pid)+" ")
	return cmd, pid, rest, nil
}

// breakFunc sends CTRL_BREAK from a helper with no console of its own.
func breakFunc(exe string, pid int) func() error {
	return func() error {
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
// re-adopted worker is cancelled from the record alone, after its image was renamed, by a break
// first.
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
	if err = os.Rename(first, second); err != nil {
		t.Fatal(err)
	}
	// What a restarted daemon has: the record, with no handle from the first run.
	identity, err := Self(pid, WorkerJobName(pid))
	if err != nil {
		t.Fatal(err)
	}
	job, err := Verify(identity)
	if err != nil {
		t.Fatalf("a worker whose image was renamed is not recognised: %v", err)
	}
	defer job.Close()
	pids, err := job.PIDs()
	if err != nil || len(pids) != 1 || pids[0] != pid {
		t.Fatalf("job members %v, %v", pids, err)
	}
	if err = job.Cancel(breakFunc(second, pid), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 77 {
		t.Fatalf("exit code %d: the worker was terminated, so CTRL_BREAK did not reach it", code)
	}
	if _, err = Verify(identity); !errors.Is(err, ErrExited) {
		t.Fatalf("a cancelled worker verifies as %v", err)
	}
}

// A PID that is reused has another creation time, and a record naming the old one is refused.
func TestWindowsReusedProcessIdIsRefused(t *testing.T) {
	cmd, pid, err := startWorker(selfExe(t), "worker", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	identity, err := Self(pid, WorkerJobName(pid))
	if err != nil {
		t.Fatal(err)
	}
	job, err := Verify(identity)
	if err != nil {
		t.Fatal(err)
	}
	job.Close()
	other := identity
	other.Birth = strings.Replace(identity.Birth, ":", ".", 1)
	if _, err = Verify(other); !errors.Is(err, ErrReused) {
		t.Fatalf("a different creation time verified as %v", err)
	}
	// The same process under another worker's Job Object name is not that worker.
	other = identity
	other.Job = WorkerJobName(os.Getpid())
	if _, err = Verify(other); err == nil {
		t.Fatal("a process outside the recorded Job Object verified")
	}
}

func TestWindowsCancelTerminatesAWorkerThatIgnoresTheBreak(t *testing.T) {
	cmd, pid, err := startWorker(selfExe(t), "stubborn", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	identity, _ := Self(pid, WorkerJobName(pid))
	job, err := Verify(identity)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if err = job.Cancel(breakFunc(selfExe(t), pid), 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 1 {
		t.Fatalf("exit code %d, want the Job Object termination code 1", code)
	}
}

func TestWindowsWorkerJobNameInUseIsRefused(t *testing.T) {
	name := WorkerJobName(os.Getpid()) + "-duplicate"
	first, err := CreateWorkerJob(name)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := CreateWorkerJob(name); !errors.Is(err, ErrJobExists) {
		if err == nil {
			second.Close()
		}
		t.Fatalf("a second job with the same name gave %v", err)
	}
}

// restricted starts mode inside a Job Object with the given limits and returns its report line.
func restricted(t *testing.T, flags, ui uint32) map[string]any {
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
	cmd := exec.Command(selfExe(t))
	cmd.Env = environment("daemon")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	// The child waits for the go line, so it is in the Job Object before it does anything.
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(handle, process); err != nil {
		t.Fatalf("cannot place a process in the test Job Object: %v", err)
	}
	if _, err = io.WriteString(stdin, "go\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("no report: %v\n%s", err, stderr.String())
	}
	report := map[string]any{}
	if err = json.Unmarshal([]byte(line), &report); err != nil {
		t.Fatalf("report %q: %v", line, err)
	}
	return report
}

// daemonMain stands in for the queue daemon inside a restricted Job Object: it reports what it may
// do, starts a worker the way the daemon does and cancels it.
func daemonMain() {
	bufio.NewReader(os.Stdin).ReadString('\n')
	report := map[string]any{}
	limits, err := ImmediateLimits()
	report["inJob"], report["breakaway"], report["ui"] = limits.InJob, limits.Breakaway, limits.UILimits
	if err != nil {
		report["error"] = err.Error()
	}
	flag, _ := BreakawayFlag()
	report["flag"] = flag != 0
	exe, _ := os.Executable()
	cmd, pid, err := startWorker(exe, "worker", flag)
	if err != nil {
		report["startError"] = err.Error()
	} else {
		defer cmd.Process.Kill()
		identity, _ := Self(pid, WorkerJobName(pid))
		job, verifyErr := Verify(identity)
		if verifyErr != nil {
			report["verifyError"] = verifyErr.Error()
		} else {
			report["cancelled"] = job.Cancel(breakFunc(exe, pid), 15*time.Second) == nil
			job.Close()
			cmd.Wait()
			report["exit"] = cmd.ProcessState.ExitCode()
		}
	}
	// Breakaway is only allowed when the immediate Job Object says so.
	forced := exec.Command(exe)
	forced.Env = environment("sleeper")
	forced.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	if err = forced.Start(); err != nil {
		report["forcedBreakaway"] = err.Error()
	} else {
		report["forcedBreakaway"] = "started"
		_ = forced.Process.Kill()
	}
	line, _ := json.Marshal(report)
	fmt.Println(string(line))
	os.Exit(0)
}

// A daemon inside a Job Object that does not allow breakaway (a terminal or IDE) starts, tracks and
// cancels a worker, because the worker nests its own Job Object, and it is not given the flag the
// Job Object would refuse.
func TestWindowsDaemonInsideAJobWithoutBreakawayStartsTracksAndCancelsAWorker(t *testing.T) {
	report := restricted(t, 0, 0)
	if report["inJob"] != true || report["breakaway"] != false || report["flag"] != false {
		t.Fatalf("immediate limits %v", report)
	}
	if report["cancelled"] != true || report["exit"] != float64(77) {
		t.Fatalf("worker not tracked and cancelled: %v", report)
	}
	if message, _ := report["forcedBreakaway"].(string); message == "started" {
		t.Fatalf("CREATE_BREAKAWAY_FROM_JOB worked in a Job Object that forbids it: %v", report)
	}
}

// With breakaway allowed the daemon uses it, and a command a worker starts with
// CREATE_BREAKAWAY_FROM_JOB runs instead of failing with access denied.
func TestWindowsBreakawayRunsWhereTheImmediateJobAllowsIt(t *testing.T) {
	report := restricted(t, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, 0)
	if report["breakaway"] != true || report["flag"] != true {
		t.Fatalf("immediate limits %v", report)
	}
	if report["cancelled"] != true || report["forcedBreakaway"] != "started" {
		t.Fatalf("%v", report)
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
	if process, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(escaped)); openErr == nil {
		defer windows.CloseHandle(process)
		defer windows.TerminateProcess(process, 1)
	}
	identity, _ := Self(pid, WorkerJobName(pid))
	job, err := Verify(identity)
	if err != nil {
		t.Fatal(err)
	}
	// The process that broke away is no longer cancelled with the worker, like a process that
	// leaves its process group on macOS.
	members, err := job.PIDs()
	if err != nil || len(members) != 1 || members[0] != pid {
		t.Fatalf("job members %v, %v", members, err)
	}
	// Without kill-on-close, closing the last handle leaves the worker running, so a restarted
	// daemon can reopen the Job Object by name.
	job.Close()
	reopened, err := OpenWorkerJob(WorkerJobName(pid))
	if err != nil {
		t.Fatalf("the Job Object cannot be reopened by name: %v", err)
	}
	reopened.Close()
	if running, _ := OpenProcess(pid, 0); running == nil || !running.Running() {
		t.Fatal("the worker did not outlive its Job Object handle")
	} else {
		running.Close()
	}
}

// Windows can refuse the assignment (the spec expects it where a terminal's Job Object sets UI
// limits, though a Job Object that sets none nests fine, as the tests above show). The worker then
// does not run the command, and the error names the UI limits it found.
func TestWindowsSelfAssignmentUnderUILimitsRefusesWithAReason(t *testing.T) {
	t.Setenv("WINPROC_FAIL_ASSIGN", "1")
	report := restricted(t, 0, windows.JOB_OBJECT_UILIMIT_HANDLES)
	message, _ := report["startError"].(string)
	if !strings.Contains(message, "UI limits") || !strings.Contains(message, "Job Object") {
		t.Fatalf("the worker was not refused with a reason: %v", report)
	}
}

// The test parent stands in for the app: it is in a kill-on-close Job Object, holds the lifeline and
// starts a helper and a worker. Killing it ends the helper, and the queue job's worker, which broke
// away, keeps running.
func TestWindowsKillingTheAppEndsTheHelpersButNotTheQueueJob(t *testing.T) {
	for _, withJob := range []bool{true, false} {
		t.Run(map[bool]string{true: "kill-on-close job and lifeline", false: "lifeline only"}[withJob], func(t *testing.T) {
			mode := "app"
			extra := []string{}
			if !withJob {
				extra = append(extra, "WINPROC_NO_JOB=1")
			}
			app := exec.Command(selfExe(t))
			app.Env = environment(mode, extra...)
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
			var helper, worker int
			var helperProcess, workerProcess windows.Handle
			for helper == 0 || worker == 0 {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("the app reported %d, %d then %v\n%s", helper, worker, err, appStderr.String())
				}
				if strings.HasPrefix(line, "app error") {
					t.Fatal(line)
				}
				if _, err = fmt.Sscanf(line, "helper %d", &helper); err == nil {
					helperProcess, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(helper))
					if err != nil {
						t.Fatal(err)
					}
				}
				if _, err = fmt.Sscanf(line, "worker %d", &worker); err == nil {
					workerProcess, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(worker))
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
			if !withJob && code != 143 {
				t.Fatalf("helper exit code %d: the lifeline did not end it", code)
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
	var read, write windows.Handle
	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	if err := windows.CreatePipe(&read, &write, &inheritable, 0); err != nil {
		fmt.Println("app error", err)
		os.Exit(1)
	}
	// Only the helper inherits the read end; no child may hold the write end.
	_ = windows.SetHandleInformation(write, windows.HANDLE_FLAG_INHERIT, 0)
	helper := exec.Command(exe)
	helper.Env = append(environment("lifehelper"), lifeline.Env+"="+strconv.FormatUint(uint64(read), 10))
	helper.Stdout, helper.Stderr = os.Stdout, os.Stderr
	helper.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(read)}}
	if err := helper.Start(); err != nil {
		fmt.Println("app error", err)
		os.Exit(1)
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
