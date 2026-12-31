//go:build windows

package backend

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
	"golang.org/x/sys/windows"
)

func winUntil(t *testing.T, timeout time.Duration, what string, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s did not happen within %v", what, timeout)
}

func pidRunning(pid int) bool {
	process, err := winproc.OpenProcess(pid, 0)
	if err != nil {
		return false
	}
	defer process.Close()
	return process.Running()
}

// exitStatusOf says how a process ended, for a failure report: 1 is what TerminateProcess and a terminated Job Object leave.
func exitStatusOf(pid int) string {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "unknown, its handle cannot be opened: " + err.Error()
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err = windows.GetExitCodeProcess(handle, &code); err != nil {
		return "unknown: " + err.Error()
	}
	return strconv.FormatUint(uint64(code), 10)
}

func killPid(pid int) {
	if process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.TerminateProcess(process, 1)
		_ = windows.CloseHandle(process)
	}
}

// winQueue is a private daemon and its callers, with the test binary as agent-heavy.
type winQueue struct {
	t           *testing.T
	root, exe   string
	marks       string
	environment []string
	gate        *Gate
	log         *os.File
	mu          sync.Mutex
	processes   []*exec.Cmd
	children    []*wintest.Child
	standard    bool
}

// copyExecutable makes a copy of the test binary the daemon can run from and the test can rename.
func copyExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err = os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func newWinQueue(t *testing.T, standard bool) *winQueue {
	t.Helper()
	// A short path keeps the socket under the 108-byte AF_UNIX limit.
	root, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	g := testGate(t)
	g.State = filepath.Join(root, "state")
	g.Config = filepath.Join(root, "config.yml")
	g.Slot = filepath.Join(root, "slot")
	g.Jobs = filepath.Join(g.State, "jobs")
	g.Receipts = filepath.Join(g.State, "receipts")
	g.Metadata = filepath.Join(g.State, "metadata")
	g.Cancelled = filepath.Join(g.State, "cancelled")
	// A standard-user daemon prepares its own directories: ones the elevated test made belong to Administrators.
	if !standard {
		if err = g.Prepare(); err != nil {
			t.Fatal(err)
		}
	}
	environment := map[string]string{}
	for key, value := range envMap() {
		if !strings.HasPrefix(key, "AGENT_HEAVY_") && !strings.HasPrefix(key, "PUEUE_") {
			environment[key] = value
		}
	}
	environment["AGENT_HEAVY_CONFIG"] = g.Config
	environment["AGENT_HEAVY_STATE"] = g.State
	environment["AGENT_HEAVY_LEGACY_SLOT"] = g.Slot
	g.ControlEnv = environment
	// The app fixtures write their helpers' output here; a failure prints it.
	environment[helperLogVariable] = filepath.Join(root, "helpers.log")
	log, err := os.Create(filepath.Join(root, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	q := &winQueue{t: t, standard: standard, root: root, exe: exe, marks: filepath.Join(root, "marks"), environment: envList(environment), gate: g, log: log}
	if err = os.MkdirAll(q.marks, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.close)
	return q
}

func (q *winQueue) close() {
	snapshot, _ := q.gate.Snapshot()
	for key, raw := range obj(snapshot["tasks"]) {
		if id, err := strconv.Atoi(key); err == nil {
			if name, _, _ := TaskStatus(obj(raw)); name != "Done" {
				_ = Cancel(q.gate, id)
			}
		}
	}
	if pid := readPid(filepath.Join(q.marks, "started")); pid > 0 {
		killPid(pid)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, cmd := range q.processes {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
	for _, child := range q.children {
		child.Kill()
	}
	if q.t.Failed() {
		if snapshot != nil {
			data, _ := json.Marshal(snapshot)
			q.t.Logf("queue snapshot: %s", data)
			for key := range obj(snapshot["tasks"]) {
				if id, err := strconv.Atoi(key); err == nil {
					q.t.Logf("cleanup of job %d from the test process: %v", id, Cleanup(q.gate, id))
				}
			}
		}
		_ = filepath.WalkDir(q.root, func(path string, entry os.DirEntry, err error) error {
			if err == nil && !strings.HasSuffix(path, ".sock") {
				q.t.Logf("file: %s", strings.TrimPrefix(path, q.root))
			}
			return nil
		})
		body, _ := os.ReadFile(filepath.Join(q.root, "daemon.log"))
		q.t.Logf("daemon log:\n%s", body)
		logs, _ := os.ReadDir(filepath.Join(q.gate.State, "logs"))
		for _, entry := range logs {
			body, _ = os.ReadFile(filepath.Join(q.gate.State, "logs", entry.Name()))
			q.t.Logf("output of job %s:\n%s", entry.Name(), body)
		}
		helpers, _ := os.ReadFile(filepath.Join(q.root, "helpers.log"))
		q.t.Logf("helpers' output (daemon or supervise, started by the app fixture):\n%s", helpers)
		entries, _ := os.ReadDir(q.gate.Jobs)
		for _, entry := range entries {
			body, _ = os.ReadFile(filepath.Join(q.gate.Jobs, entry.Name()))
			q.t.Logf("job log %s:\n%s", entry.Name(), body)
		}
	}
	_ = q.log.Close()
	_ = os.RemoveAll(q.root)
}

func readPid(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func (q *winQueue) track(cmd *exec.Cmd) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.processes = append(q.processes, cmd)
}

// winDaemon is a started daemon: a plain child, or one started under a restricted standard-user token.
type winDaemon struct {
	pid  int
	kill func()
}

// startDaemon starts the daemon from exe and waits until it answers. A standard-user queue starts it under a
// restricted token, so the daemon, the workers and their commands all run without administrator rights.
func (q *winQueue) startDaemon(exe string) *winDaemon {
	q.t.Helper()
	var daemon *winDaemon
	if q.standard {
		child, err := wintest.Start(exe, []string{"daemon"}, append(append([]string{}, q.environment...), "QUEUE_TEST_REQUIRE_STANDARD=1"), 0)
		if err != nil {
			q.t.Fatal(err)
		}
		go func() { _, _ = io.Copy(q.log, child.Stdout) }()
		q.mu.Lock()
		q.children = append(q.children, child)
		q.mu.Unlock()
		daemon = &winDaemon{child.Pid, func() { _ = windows.TerminateProcess(child.Process, 1) }}
	} else {
		cmd := exec.Command(exe, "daemon")
		cmd.Env = q.environment
		cmd.Stdout, cmd.Stderr = q.log, q.log
		if err := cmd.Start(); err != nil {
			q.t.Fatal(err)
		}
		q.track(cmd)
		daemon = &winDaemon{cmd.Process.Pid, func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }}
	}
	q.waitDaemon()
	return daemon
}

func (q *winQueue) waitDaemon() {
	q.t.Helper()
	winUntil(q.t, 15*time.Second, "the daemon answering", func() bool { _, err := q.gate.Snapshot(); return err == nil })
}

type winClient struct {
	cmd  *exec.Cmd
	out  bytes.Buffer
	done chan error
}

// run submits a queued command, as `agent-heavy run -- argv`.
func (q *winQueue) run(argv ...string) *winClient {
	q.t.Helper()
	client := &winClient{done: make(chan error, 1)}
	client.cmd = exec.Command(q.exe, append([]string{"run", "--"}, argv...)...)
	client.cmd.Env = q.environment
	client.cmd.Dir = q.root
	client.cmd.Stdout, client.cmd.Stderr = &client.out, &client.out
	if err := client.cmd.Start(); err != nil {
		q.t.Fatal(err)
	}
	q.track(client.cmd)
	go func() { client.done <- client.cmd.Wait() }()
	return client
}

// plain runs the command that has no break handler.
func (q *winQueue) plain() *winClient {
	return q.run(q.exe, "fixture-plain", q.marks)
}

// resultCode is the exit status the finished job's row records.
func (q *winQueue) resultCode(id int) int {
	q.t.Helper()
	task, err := q.gate.Task(id)
	if err != nil || task == nil {
		q.t.Fatalf("no task %d: %v", id, err)
	}
	_, details, err := TaskStatus(task)
	if err != nil {
		q.t.Fatal(err)
	}
	code, err := ResultCode(details["result"])
	if err != nil {
		q.t.Fatalf("the job row holds a result no client can read: %v (%v)", err, details["result"])
	}
	return code
}

func (q *winQueue) hold(mode ...string) *winClient {
	return q.run(append([]string{q.exe, "fixture-hold", q.marks}, mode...)...)
}

func (q *winQueue) waitStarted() int {
	q.t.Helper()
	var pid int
	winUntil(q.t, 30*time.Second, "the queued command starting", func() bool { pid = readPid(filepath.Join(q.marks, "started")); return pid > 0 })
	return pid
}

func (q *winQueue) onlyTask() int {
	q.t.Helper()
	id := -1
	winUntil(q.t, 15*time.Second, "the queue job", func() bool {
		snapshot, err := q.gate.Snapshot()
		if err != nil || len(obj(snapshot["tasks"])) != 1 {
			return false
		}
		for key := range obj(snapshot["tasks"]) {
			id, _ = strconv.Atoi(key)
		}
		return true
	})
	return id
}

func (q *winQueue) waitDone(id int) {
	q.t.Helper()
	winUntil(q.t, 40*time.Second, "the queue job finishing", func() bool {
		task, err := q.gate.Task(id)
		if err != nil || task == nil {
			return false
		}
		name, _, _ := TaskStatus(task)
		return name == "Done"
	})
}

func (q *winQueue) cancel(id int) {
	q.t.Helper()
	if err := Cancel(q.gate, id); err != nil {
		q.t.Fatal(err)
	}
}

func (q *winQueue) mark(name string) bool {
	_, err := os.Stat(filepath.Join(q.marks, name))
	return err == nil
}

// CTRL_BREAK reaches the running command through the worker's hidden console, so a command that handles
// it ends in order.
func TestWindowsQueueCancelDeliversTheBreakToTheRunningCommand(t *testing.T) {
	queueCancelDeliversTheBreak(t, false)
}

func queueCancelDeliversTheBreak(t *testing.T, standard bool) {
	q := newWinQueue(t, standard)
	q.startDaemon(q.exe)
	q.hold()
	pid := q.waitStarted()
	id := q.onlyTask()
	q.cancel(id)
	winUntil(t, 20*time.Second, "the command receiving CTRL_BREAK", func() bool { return q.mark("interrupted") })
	q.waitDone(id)
	winUntil(t, 10*time.Second, "the command exiting", func() bool { return !pidRunning(pid) })
}

// A command that ignores the break is ended by terminating the worker's Job Object after the grace period.
func TestWindowsQueueCancelTerminatesACommandThatIgnoresTheBreak(t *testing.T) {
	queueCancelTerminatesAStubbornCommand(t, false)
}

// A native process the command started is gone after the job is cancelled, as TestRealDaemonCancellationRemovesDescendants
// shows on Unix; a Git Bash child escapes the job instead (#185).
func TestWindowsQueueCancelRemovesDescendants(t *testing.T) {
	q := newWinQueue(t, false)
	q.startDaemon(q.exe)
	q.hold("descendant")
	q.waitStarted()
	var child int
	winUntil(t, 15*time.Second, "the descendant starting", func() bool { child = readPid(filepath.Join(q.marks, "descendant")); return child > 0 })
	id := q.onlyTask()
	q.cancel(id)
	winUntil(t, 40*time.Second, "the descendant ending", func() bool { return !pidRunning(child) })
	q.waitDone(id)
}

func queueCancelTerminatesAStubbornCommand(t *testing.T, standard bool) {
	q := newWinQueue(t, standard)
	q.startDaemon(q.exe)
	q.hold("stubborn")
	pid := q.waitStarted()
	id := q.onlyTask()
	q.cancel(id)
	winUntil(t, 40*time.Second, "the Job Object termination", func() bool { return !pidRunning(pid) })
	if q.mark("interrupted") {
		t.Fatal("a command that swallows the break exited in order")
	}
	q.waitDone(id)
	// Terminating the Job Object ends the worker with 137, which a cancelled job records as an interrupt.
	if code := q.resultCode(id); code != 130 {
		t.Fatalf("a terminated cancelled job recorded %d, want 130", code)
	}
}

// A restarted daemon re-adopts a running queue job from its record (PID, creation time, named Job Object)
// and cancels it, though the daemon's image was renamed meanwhile, as the installer does.
func TestWindowsQueueReadoptedJobIsCancelledAfterRestartAndImageRename(t *testing.T) {
	queueReadoptsAndCancelsAfterRename(t, false)
}

func queueReadoptsAndCancelsAfterRename(t *testing.T, standard bool) {
	q := newWinQueue(t, standard)
	old := copyExecutable(t, q.root, "queue-old.exe")
	q.exe = old
	first := q.startDaemon(old)
	q.hold()
	pid := q.waitStarted()
	id := q.onlyTask()
	renamed := filepath.Join(q.root, "queue-new.exe")
	if err := wintest.RenameImage(old, renamed); err != nil {
		t.Fatal(err)
	}
	first.kill()
	if !pidRunning(pid) {
		t.Fatal("the queue job did not survive its daemon")
	}
	q.startDaemon(renamed)
	q.cancel(id)
	winUntil(t, 20*time.Second, "the re-adopted command receiving CTRL_BREAK", func() bool { return q.mark("interrupted") })
	q.waitDone(id)
	winUntil(t, 10*time.Second, "the command exiting", func() bool { return !pidRunning(pid) })
}

// A daemon inside a Job Object that forbids breakaway (a terminal or IDE) starts, tracks and cancels a worker.
func TestWindowsQueueDaemonInAJobWithoutBreakawayStartsTracksAndCancelsAWorker(t *testing.T) {
	q := newWinQueue(t, false)
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(job) })
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	daemon := q.startDaemon(q.exe)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(daemon.pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	// The daemon starts nothing until a job arrives, so it is inside before it spawns a worker.
	if err = windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatal(err)
	}
	q.hold()
	pid := q.waitStarted()
	id := q.onlyTask()
	q.cancel(id)
	winUntil(t, 20*time.Second, "the command receiving CTRL_BREAK", func() bool { return q.mark("interrupted") })
	q.waitDone(id)
	winUntil(t, 10*time.Second, "the command exiting", func() bool { return !pidRunning(pid) })
}

// The queue job keeps running after the test parent standing in for the app, which holds the lifeline and
// the helpers' Job Object, is killed, and the daemon, its helper, ends.
func TestWindowsQueueJobKeepsRunningWhenTheAppIsKilled(t *testing.T) {
	q := newWinQueue(t, false)
	app := exec.Command(q.exe, "fixture-app", q.exe)
	app.Env = q.environment
	out, err := app.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = app.Start(); err != nil {
		t.Fatal(err)
	}
	q.track(app)
	var line [64]byte
	n, err := out.Read(line[:])
	if err != nil {
		t.Fatalf("the app said nothing: %v", err)
	}
	daemonPID, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(string(line[:n]), "daemon")))
	if err != nil {
		t.Fatalf("the app said %q", line[:n])
	}
	q.waitDaemon()
	q.hold()
	pid := q.waitStarted()
	id := q.onlyTask()
	watch := q.watchJob(id, pid)
	watch.report("before the app was killed")
	if err = app.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	winUntil(t, 20*time.Second, "the helper ending with the app", func() bool { return !pidRunning(daemonPID) })
	watch.report("after the helper ended")
	if !pidRunning(pid) {
		t.Fatalf("the queue job died with the app (its command ended with %s)", exitStatusOf(pid))
	}
	q.startDaemon(q.exe)
	q.cancel(id)
	winUntil(t, 20*time.Second, "the command receiving CTRL_BREAK", func() bool { return q.mark("interrupted") })
	q.waitDone(id)
}

// A helper whose lifeline closes shuts down through its ordinary path, so its exit status is 0 and not an abrupt end.
func TestWindowsQueueDaemonShutsDownInOrderWhenItsLifelineCloses(t *testing.T) {
	q := newWinQueue(t, false)
	daemon := exec.Command(q.exe, "daemon")
	daemon.Env = q.environment
	daemon.Stdout, daemon.Stderr = q.log, q.log
	parent, err := lifeline.Attach(daemon)
	if err != nil {
		t.Fatal(err)
	}
	if err = daemon.Start(); err != nil {
		t.Fatal(err)
	}
	parent.Started()
	q.track(daemon)
	q.waitDaemon()
	parent.Close()
	done := make(chan error, 1)
	go func() { done <- daemon.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the daemon ended abruptly: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the daemon did not end when its lifeline closed")
	}
}

// A command a queued job runs may create a process with CREATE_BREAKAWAY_FROM_JOB.
func TestWindowsQueueRunsACommandThatBreaksAwayFromItsJob(t *testing.T) {
	queueRunsABreakawayCommand(t, false)
}

func queueRunsABreakawayCommand(t *testing.T, standard bool) {
	q := newWinQueue(t, standard)
	q.startDaemon(q.exe)
	client := q.run(q.exe, "fixture-breakaway")
	select {
	case err := <-client.done:
		if err != nil || !strings.Contains(client.out.String(), "breakaway-ok") {
			t.Fatalf("the command did not run: %v %q", err, client.out.String())
		}
	case <-time.After(40 * time.Second):
		t.Fatal("the command did not finish")
	}
}

// A worker that cannot join its own group does not run the command; the error says why.
func TestWindowsWorkerThatCannotJoinItsGroupRefusesTheQueueJob(t *testing.T) {
	g, _ := edgeQueueStore(t)
	original := joinWorkerGroup
	defer func() { joinWorkerGroup = original }()
	joinWorkerGroup = func() error { return errors.New("The queue job was refused: cannot join the worker Job Object") }
	code, err := ExecuteAttempt(g, 1, strings.Repeat("a", 32), strings.Repeat("b", 32))
	if code != 125 || err == nil || !strings.Contains(err.Error(), "cannot join the worker Job Object") {
		t.Fatalf("code %d, %v", code, err)
	}
}

// A recorded identity is a PID with its creation time: a PID that now has another creation time is refused.
func TestWindowsGroupIdentityRefusesAReusedProcessId(t *testing.T) {
	clearHeldGroups(t)
	worker := exec.Command(os.Args[0], "fixture-worker")
	stdin, err := worker.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := worker.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = worker.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = worker.Wait() }()
	var line [32]byte
	n, err := out.Read(line[:])
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(line[:n])))
	if err != nil || convErr != nil {
		t.Fatalf("the worker said %q", line[:n])
	}
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	birth, err := winproc.Birth(pid)
	if err != nil {
		t.Fatal(err)
	}
	marker := func(recorded string) Object {
		return Object{"pgid": pid, "pid": pid, "boot_uuid": boot, "members": []Object{{"pid": pid, "birth": recorded}}}
	}
	if owned, err := VerifyGroupIdentity(marker(birth)); err != nil || !owned {
		t.Fatalf("the recorded process was not recognised: %v %v", owned, err)
	}
	if owned, err := VerifyGroupIdentity(marker("Mon Jan 2 15:04:05.0000000 2006")); owned || err == nil {
		t.Fatalf("a PID with another creation time was accepted: %v %v", owned, err)
	}
}

// The same acceptance scenarios with the daemon, its workers and their commands running as a standard user.
func TestWindowsQueueCancelDeliversTheBreakToTheRunningCommandAsStandardUser(t *testing.T) {
	queueCancelDeliversTheBreak(t, true)
}

func TestWindowsQueueCancelTerminatesACommandThatIgnoresTheBreakAsStandardUser(t *testing.T) {
	queueCancelTerminatesAStubbornCommand(t, true)
}

func TestWindowsQueueReadoptedJobIsCancelledAfterRestartAndImageRenameAsStandardUser(t *testing.T) {
	queueReadoptsAndCancelsAfterRename(t, true)
}

func TestWindowsQueueRunsACommandThatBreaksAwayFromItsJobAsStandardUser(t *testing.T) {
	queueRunsABreakawayCommand(t, true)
}

// A resent cancel can reach a worker after its command has ended and before it has published its outcome. The
// worker must live through that break, as it does on Unix through ignoreInterruptsAfterCommand.
func TestWindowsWorkerSurvivesABreakAfterItsCommandEnded(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "fixture-after-command")
	child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill() }()
	lines := bufio.NewReader(out)
	if line, err := lines.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("the worker said %q, %v", line, err)
	}
	if err = sendCtrlBreak(child.Process.Pid); err != nil {
		t.Fatal(err)
	}
	// The break is delivered after the helper returns, so wait until the worker reports having seen it, and only then
	// close its stdin: a worker the break ended would not report, and could not exit cleanly.
	if line, err := lines.ReadString('\n'); err != nil || strings.TrimSpace(line) != "interrupted" {
		t.Fatalf("the worker did not survive the break: %q, %v", line, err)
	}
	_ = stdin.Close()
	if err = child.Wait(); err != nil {
		t.Fatalf("the break ended the worker: %v", err)
	}
}

// A command with no break handler (a console tool) exits 0xC000013A on CTRL_BREAK. That is more than the 255 a job
// row holds, and must read as an interrupt for cancel and wait clients.
func TestWindowsQueueCancelOfACommandWithoutABreakHandlerRecordsAnInterrupt(t *testing.T) {
	q := newWinQueue(t, false)
	q.startDaemon(q.exe)
	q.plain()
	pid := q.waitStarted()
	id := q.onlyTask()
	q.cancel(id)
	q.waitDone(id)
	winUntil(t, 10*time.Second, "the command exiting", func() bool { return !pidRunning(pid) })
	if code := q.resultCode(id); code != 130 {
		t.Fatalf("a cancelled console tool recorded %d, want 130", code)
	}
}

// The daemon ends a group that ignores the break by itself: one cancel request, no client escalating to a kill.
func TestWindowsDaemonTerminatesAGroupThatIgnoresTheBreakWithoutTheClient(t *testing.T) {
	q := newWinQueue(t, false)
	q.startDaemon(q.exe)
	q.hold("stubborn")
	pid := q.waitStarted()
	id := q.onlyTask()
	if _, err := q.gate.QueueControl("cancel", Object{"id": id}); err != nil {
		t.Fatal(err)
	}
	winUntil(t, 3*time.Second+cancelGrace+10*time.Second, "the daemon's own termination", func() bool { return !pidRunning(pid) })
	q.waitDone(id)
	if code := q.resultCode(id); code != 130 {
		t.Fatalf("recorded %d, want 130", code)
	}
}

// A worker that cannot join its group is refused for real: the row ends 125 with the reason in the job log, and
// the command never starts.
func TestWindowsRefusedJoinNeverStartsTheCommand(t *testing.T) {
	q := newWinQueue(t, false)
	q.startDaemon(q.exe)
	if err := os.WriteFile(filepath.Join(q.gate.State, "test-refuse-join"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client := q.hold()
	id := q.onlyTask()
	q.waitDone(id)
	if q.mark("started") {
		t.Fatal("the command ran although its worker could not join a group")
	}
	if code := q.resultCode(id); code != 125 {
		t.Fatalf("a refused job recorded %d, want 125", code)
	}
	select {
	case <-client.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the caller was not told")
	}
	log, _ := os.ReadFile(q.gate.LogPath(id))
	if !strings.Contains(string(log), "The queue job was refused") {
		t.Fatalf("the job log does not say why: %q", log)
	}
}

// clearHeldGroups drops what a test left in the process-wide registry.
func clearHeldGroups(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		heldGroups.Lock()
		defer heldGroups.Unlock()
		for pgid, group := range heldGroups.byPID {
			group.refs = 0
			group.closeIfDone()
			delete(heldGroups.byPID, pgid)
		}
	})
}

// startFixtureWorker starts a child that joins its own Job Object, as a worker does.
func startFixtureWorker(t *testing.T) (pid int, stop func()) {
	t.Helper()
	pid, _, stop = startFixtureProcess(t, "fixture-worker")
	return pid, stop
}

// startFixtureProcess starts this binary as a fixture that prints its PID and then anything more it wants to report, on one
// line, and returns the PID, the rest of the line's fields and a way to end it by closing its stdin.
func startFixtureProcess(t *testing.T, args ...string) (pid int, rest []string, stop func()) {
	t.Helper()
	return startFixtureProcessIn(t, nil, args...)
}

// startFixtureProcessIn is startFixtureProcess with the environment the fixture runs in; nil is this process's own.
func startFixtureProcessIn(t *testing.T, environment []string, args ...string) (pid int, rest []string, stop func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, args...)
	child.Env = environment
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	var line [64]byte
	n, err := out.Read(line[:])
	fields := strings.Fields(string(line[:n]))
	pid, convErr := 0, errors.New("no process id")
	if len(fields) > 0 {
		pid, convErr = strconv.Atoi(fields[0])
	}
	if err != nil || convErr != nil {
		_ = child.Process.Kill()
		t.Fatalf("the fixture said %q", line[:n])
	}
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			_ = stdin.Close()
			_ = child.Wait()
		}
	}
	t.Cleanup(stop)
	return pid, fields[1:], stop
}

// A group stays usable for as long as any caller holds it: forgetting it, or sweeping it, never closes the handles
// a signal in progress is using, which could otherwise be reused for an unrelated Job Object.
func TestWindowsHeldGroupHandlesStayOpenWhileInUse(t *testing.T) {
	clearHeldGroups(t)
	pid, stop := startFixtureWorker(t)
	group, err := acquireGroup(pid)
	if err != nil {
		t.Fatal(err)
	}
	forgetGroup(pid)
	if _, err = group.job.PIDs(); err != nil {
		t.Fatalf("the Job Object handle was closed under a caller that still held it: %v", err)
	}
	stop()
	sweepWorkerGroups()
	if _, err = group.job.PIDs(); err != nil {
		t.Fatalf("a sweep closed a group a caller still held: %v", err)
	}
	group.put()
	heldGroups.Lock()
	_, held := heldGroups.byPID[pid]
	heldGroups.Unlock()
	if held {
		t.Fatal("the group stayed held after its last reference went")
	}
}

// A group whose leader has exited and that has no member is dropped by the daemon's sweep, so held groups do not accumulate.
func TestWindowsSweepDropsASettledGroup(t *testing.T) {
	clearHeldGroups(t)
	pid, stop := startFixtureWorker(t)
	group, err := acquireGroup(pid)
	if err != nil {
		t.Fatal(err)
	}
	group.put()
	sweepWorkerGroups()
	heldGroups.Lock()
	_, held := heldGroups.byPID[pid]
	heldGroups.Unlock()
	if !held {
		t.Fatal("a group with a running leader was dropped")
	}
	stop()
	winUntil(t, 10*time.Second, "the settled group being dropped", func() bool {
		sweepWorkerGroups()
		heldGroups.Lock()
		defer heldGroups.Unlock()
		_, still := heldGroups.byPID[pid]
		return !still
	})
}

// A group nobody held, whose leader is gone while a descendant still runs, is not empty: its slot stays retained
// until the descendant is gone, as kill(-pgid, 0) keeps it on Unix.
func TestWindowsOrphanedGroupKeepsItsSlotWhileADescendantRuns(t *testing.T) {
	clearHeldGroups(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	leader := exec.Command(exe, "fixture-leader")
	stdin, err := leader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := leader.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = leader.Start(); err != nil {
		t.Fatal(err)
	}
	var line [64]byte
	n, err := out.Read(line[:])
	var leaderPID, descendantPID int
	if _, scanErr := fmt.Sscanf(string(line[:n]), "leader %d %d", &leaderPID, &descendantPID); err != nil || scanErr != nil {
		_ = leader.Process.Kill()
		t.Fatalf("the leader said %q", line[:n])
	}
	defer killPid(descendantPID)
	// The daemon records the leader's birth when it starts the worker.
	birth, err := winproc.Birth(leaderPID)
	if err != nil {
		t.Fatal(err)
	}
	leaderBirths.Store(leaderPID, birth)
	t.Cleanup(func() { leaderBirths.Delete(leaderPID) })
	_ = stdin.Close()
	if err = leader.Wait(); err != nil {
		t.Fatal(err)
	}
	// A recorded birth later than the descendant's makes it an older process with a stale parent PID, not a survivor.
	nanos, _ := winproc.BirthNanos(birth)
	leaderBirths.Store(leaderPID, time.Unix(0, int64(nanos)).UTC().Add(time.Hour).Format(winproc.BirthLayout))
	if err = signalProcessGroup(leaderPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("a process older than the recorded leader kept the slot: %v", err)
	}
	leaderBirths.Store(leaderPID, birth)
	if err = signalProcessGroup(leaderPID, 0); err == nil || errors.Is(err, syscall.ESRCH) {
		t.Fatalf("a group with a live descendant probed as %v", err)
	}
	if exists, err := GroupExists(leaderPID); exists || err == nil {
		t.Fatalf("GroupExists freed the slot of a group with a live descendant: %v %v", exists, err)
	}
	killPid(descendantPID)
	winUntil(t, 10*time.Second, "the descendant exiting", func() bool { return !pidRunning(descendantPID) })
	if err = signalProcessGroup(leaderPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("an empty orphaned group probed as %v", err)
	}
}

// A live PID whose Job Object carries another creation time is not that worker: the name follows the process's own
// creation time, so a stale Job Object under an older birth is never opened for a reused PID.
func TestWindowsGroupOfAReusedPIDIsNotTheStaleJobObject(t *testing.T) {
	clearHeldGroups(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "fixture-idle")
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	stale, err := winproc.WorkerJobName(child.Process.Pid, "Mon Jan 2 15:04:05.0000000 2006")
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(stale)
	if err != nil {
		t.Fatal(err)
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(child.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatal(err)
	}
	if group, err := acquireGroup(child.Process.Pid); err == nil {
		group.put()
		t.Fatal("a PID whose Job Object carries another creation time was taken for its group")
	}
}

// A queued program writes to the job log through the handle the worker hands it as stdout and stderr, whatever runtime it
// was built on: an msys or Cygwin program (Git Bash's sh) exits with status 1 on a handle that grants append access alone.
// The output also lands after what the log already holds.
func TestWindowsQueuedProgramOutputReachesTheJobLog(t *testing.T) {
	for name, command := range map[string][]string{
		"an msys program":  {testShell, "-c", "echo out; echo err >&2"},
		"a native program": {"cmd", "/c", "echo out& echo err>&2"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "job.log")
			if err := os.WriteFile(path, []byte("head\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			log, err := openPrivate(path, openAppendNonblock)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(command[0], command[1:]...)
			cmd.Stdout, cmd.Stderr = log, log
			runErr := cmd.Run()
			_ = log.Close()
			body, _ := os.ReadFile(path)
			if runErr != nil {
				t.Errorf("the program failed: %v (log %q)", runErr, body)
			}
			text := string(body)
			if !strings.HasPrefix(text, "head\n") || !strings.Contains(text, "out") || !strings.Contains(text, "err") {
				t.Errorf("the output did not land after the existing log: %q", body)
			}
		})
	}
}

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// helperLogVariable names the file the app fixtures give their helper as its output.
const helperLogVariable = "QUEUE_TEST_HELPER_LOG"

// helperOutput opens the file that collects a fixture's helper output, or nil when there is none.
func helperOutput() *os.File {
	path := os.Getenv(helperLogVariable)
	if path == "" {
		return nil
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return file
}

// jobWatch holds handles to a queue job's worker and command before the app is killed, so that a death
// can be explained afterwards by exit status and Job Object membership, which a gone process no longer shows.
type jobWatch struct {
	t       *testing.T
	names   []string
	handles []windows.Handle
	job     *winproc.Job
}

// watchJob opens the worker the receipt names and the command by PID. A failure to open one is logged and
// the watch goes on with the rest: it only explains, it never decides a test.
func (q *winQueue) watchJob(id, commandPID int) *jobWatch {
	q.t.Helper()
	w := &jobWatch{t: q.t}
	workerPID := 0
	if receipt, err := q.gate.Receipt(id); err == nil && receipt != nil {
		workerPID, _ = integer(receipt["pid"])
	}
	for name, pid := range map[string]int{"worker": workerPID, "command": commandPID} {
		if pid <= 0 {
			q.t.Logf("jobWatch: no %s pid", name)
			continue
		}
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			q.t.Logf("jobWatch: cannot open the %s %d: %v", name, pid, err)
			continue
		}
		w.names = append(w.names, fmt.Sprintf("%s %d", name, pid))
		w.handles = append(w.handles, handle)
	}
	if workerPID > 0 {
		if birth, err := winproc.Birth(workerPID); err == nil {
			identity := winproc.Identity{PID: workerPID, Birth: birth}
			if name, nameErr := identity.JobName(); nameErr == nil {
				w.job, _ = winproc.OpenWorkerJob(name)
			}
		}
	}
	q.t.Cleanup(w.close)
	return w
}

func (w *jobWatch) close() {
	for _, handle := range w.handles {
		_ = windows.CloseHandle(handle)
	}
	if w.job != nil {
		w.job.Close()
		w.job = nil
	}
}

// report logs, for each watched process, whether it runs, its exit status and whether any Job Object holds it,
// and the members of the worker's Job Object. An exit status of 137 is agent-heavy terminating the Job Object,
// 0xC000013A is a console control event ending the process, and 1 is the test's own kill.
func (w *jobWatch) report(when string) {
	w.t.Helper()
	for i, handle := range w.handles {
		running := false
		if event, err := windows.WaitForSingleObject(handle, 0); err == nil {
			running = event == uint32(windows.WAIT_TIMEOUT)
		}
		var code uint32
		codeErr := windows.GetExitCodeProcess(handle, &code)
		var inJob int32
		var jobErr error
		if r, _, err := procIsProcessInJob.Call(uintptr(handle), 0, uintptr(unsafe.Pointer(&inJob))); r == 0 {
			jobErr = err
		}
		w.t.Logf("%s, %s: running=%v exit=0x%X (%v) inJob=%v (%v)", when, w.names[i], running, code, codeErr, inJob != 0, jobErr)
	}
	if w.job != nil {
		pids, err := w.job.PIDs()
		w.t.Logf("%s, worker Job Object members: %v (%v)", when, pids, err)
	}
}
