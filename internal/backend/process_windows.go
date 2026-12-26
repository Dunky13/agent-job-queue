//go:build windows

package backend

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/selfexec"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// A Windows process has no process group the kernel can signal as one. A queue worker's group is its named
// Job Object, named by the worker's PID and creation time, and a process that leads only itself, such as the
// daemon, has a group of one. The Job Object's name is per logon session (Local\), which is the session the app
// that supervises the daemon runs in; a daemon in another session would not see it.

// cancelGrace is how long a worker's processes have to leave after CTRL_BREAK before their Job Object
// is terminated. breakDeadline bounds the console helper that sends the break.
const (
	cancelGrace   = 5 * time.Second
	breakDeadline = 5 * time.Second
)

func processGroup() int { return os.Getpid() }

// inProcessGroup reports whether this process runs in the worker pgid: in its Job Object, which a child inherits whatever
// its own process id is, or below the worker through live parents, which covers an msys or Cygwin command that broke
// away from the Job Object (a process the lookups cannot read is not this group).
func inProcessGroup(pgid int, receipt Object) bool {
	members, err := ProcessGroupMembers(pgid)
	if err != nil {
		return false
	}
	self := os.Getpid()
	for _, member := range members {
		if pid, ok := integer(member["pid"]); ok && pid == self {
			return true
		}
	}
	// The worker's birth is the one its receipt recorded when it was claimed, not whatever now holds its PID.
	birth := ""
	for _, raw := range list(receipt["members"]) {
		member := obj(raw)
		if pid, ok := integer(member["pid"]); ok && pid == pgid {
			birth = census.NormalizeBirth(text(member["birth"]))
		}
	}
	return birth != "" && winproc.BelowWorker(self, pgid, birth)
}

// groupNote says why a group still exists when none of its recorded members is listed: the probe's answer, the Job Object's
// processes and the live descendants of its leader, each with its image name.
func groupNote(pgid int) string {
	note := fmt.Sprintf("; probe: %v", signalProcessGroup(pgid, 0))
	if group, err := acquireGroup(pgid); err == nil {
		if pids, pidsErr := group.job.PIDs(); pidsErr == nil {
			described := []string{}
			for _, pid := range pids {
				described = append(described, winproc.Describe(pid))
			}
			note += fmt.Sprintf("; job processes [%s]", strings.Join(described, ", "))
		}
		group.put()
	}
	if birth, known := leaderBirths.Load(pgid); known {
		if below, err := winproc.Descendants(pgid, birth.(string)); err == nil {
			described := []string{}
			for _, pid := range below {
				described = append(described, winproc.Describe(pid))
			}
			note += fmt.Sprintf("; descendants [%s]", strings.Join(described, ", "))
		}
	}
	return note
}

// platformCensus lists every process; see winproc.Listing for what a Windows row says.
func platformCensus(observer census.Observer) (census.Table, error) {
	listing, err := winproc.Listing()
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy: process listing failed:", err)
		return nil, errors.New("Cannot establish process identity; shared slot retained")
	}
	return census.Parse(listing, observer)
}

// workerGroup is a worker's group, held open: the leader's process handle pins its PID, and the Job Object
// handle keeps the Job Object's name, which a named Job Object loses when its last handle closes even while
// members live. The handles close when the last reference goes. The registry holds one (base) from the
// daemon's first sight of the group until the group is empty or forgotten; every caller that uses the group
// holds another while it does, so no handle value is used after it closed.
type workerGroup struct {
	pgid       int
	process    *winproc.Process
	job        *winproc.Job
	refs       int
	base       bool
	escalating bool
	// suspension is the threads this daemon paused, held so a resume starts exactly those; after a failed resume it is the
	// threads that did not resume. A restarted daemon has none and resumes with one ResumeThread for each thread of the Job
	// Object (see resumeGroup).
	suspension *winproc.Suspension
	// resumed is, for a resume without a held suspension, the threads an earlier failed attempt already took the pause's
	// count from, so the retry does not take another count from them.
	resumed map[uint32]bool
}

var heldGroups = struct {
	sync.Mutex
	byPID map[int]*workerGroup
}{byPID: map[int]*workerGroup{}}

// leaderBirths remembers the creation time a worker group's leader was recorded with, so a group that cannot be
// reopened can still be searched for survivors by their creation times (see winproc.Descendants).
var leaderBirths sync.Map

// noteGroupLeader records the leader's birth from a record's members, the way the ownership checks have it.
func noteGroupLeader(pgid int, members any) {
	for _, raw := range list(members) {
		member := obj(raw)
		if pid, ok := integer(member["pid"]); ok && pid == pgid {
			if birth := text(member["birth"]); birth != "" {
				leaderBirths.Store(pgid, census.NormalizeBirth(birth))
			}
		}
	}
}

// errNotJoined says a running leader is not in the Job Object its identity names: a worker that has not
// assigned itself yet, or a process that reuses a leader's PID.
var errNotJoined = errors.New("the process is not in the Job Object its identity names")

// errOrphans says a group cannot be reopened but processes that descend from its leader still run, so its
// slot must be kept: the same answer kill(-pgid, 0) gives on Unix while any member lives.
var errOrphans = errors.New("Processes started by a worker whose group cannot be reopened may still run")

// openGroup opens the leader and the Job Object of the group led by pgid, which the caller closes. It reports ESRCH when
// the group is not there: no such process, or no Job Object under the name the process's PID and creation time give.
func openGroup(pgid int) (*winproc.Process, *winproc.Job, error) {
	process, err := winproc.OpenProcess(pgid, 0)
	if errors.Is(err, winproc.ErrExited) {
		return nil, nil, syscall.ESRCH
	}
	if err != nil {
		return nil, nil, err
	}
	// An exited leader that another handle pins still has a creation time, which names its group.
	birth, err := process.Birth()
	var name string
	if err == nil {
		name, err = winproc.WorkerJobName(pgid, birth)
	}
	var job *winproc.Job
	if err == nil {
		job, err = winproc.OpenWorkerJob(name)
	}
	if err != nil {
		process.Close()
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, nil, syscall.ESRCH
		}
		return nil, nil, err
	}
	if process.Running() {
		if member, memberErr := process.InJob(job); memberErr != nil || !member {
			job.Close()
			process.Close()
			return nil, nil, errNotJoined
		}
	}
	return process, job, nil
}

// acquireGroup returns the group led by pgid with a reference the caller must put, opening and holding it on
// first use. It reports ESRCH when the group is not there.
func acquireGroup(pgid int) (*workerGroup, error) {
	heldGroups.Lock()
	defer heldGroups.Unlock()
	if group := heldGroups.byPID[pgid]; group != nil {
		group.refs++
		return group, nil
	}
	process, job, err := openGroup(pgid)
	if err != nil {
		return nil, err
	}
	group := &workerGroup{pgid: pgid, process: process, job: job, refs: 2, base: true}
	heldGroups.byPID[pgid] = group
	return group, nil
}

// closeIfDone closes the handles when nothing holds the group. The registry lock is held.
func (g *workerGroup) closeIfDone() {
	if g.refs > 0 {
		return
	}
	if heldGroups.byPID[g.pgid] == g {
		delete(heldGroups.byPID, g.pgid)
	}
	if g.suspension != nil {
		g.suspension.Release()
	}
	g.job.Close()
	g.process.Close()
}

func (g *workerGroup) put() {
	heldGroups.Lock()
	defer heldGroups.Unlock()
	g.refs--
	g.closeIfDone()
}

// releaseBase lets go of the registry's hold; the group lives on while a caller still uses it.
func (g *workerGroup) releaseBase() {
	heldGroups.Lock()
	defer heldGroups.Unlock()
	if g.base {
		g.base = false
		g.refs--
		g.closeIfDone()
	}
}

// settled is true for a group with no member and a leader that has exited: nothing is left to cancel or
// monitor. A running leader that has not joined yet leaves the Job Object empty, which is not settled.
func (g *workerGroup) settled() bool {
	pids, err := g.job.PIDs()
	return err == nil && len(pids) == 0 && !g.process.Running()
}

// forgetGroup lets go of a group the scheduler no longer samples. Callers still using it keep it open.
func forgetGroup(pgid int) {
	heldGroups.Lock()
	group := heldGroups.byPID[pgid]
	if group != nil {
		group.refs++
	}
	heldGroups.Unlock()
	if group != nil {
		group.releaseBase()
		group.put()
	}
}

// sweepWorkerGroups lets go of every held group that has settled: the daemon calls it each tick, so a group
// is dropped soon after its last descendant exits, whether or not anyone asked about it again.
func sweepWorkerGroups() {
	heldGroups.Lock()
	var held []*workerGroup
	for _, group := range heldGroups.byPID {
		if group.base && !group.escalating {
			group.refs++
			held = append(held, group)
		}
	}
	heldGroups.Unlock()
	for _, group := range held {
		if group.settled() {
			group.releaseBase()
		}
		group.put()
	}
}

// workerExited is called when a worker's Wait returns, so its group is dropped at once if nothing is left.
func workerExited(pid int) {
	heldGroups.Lock()
	group := heldGroups.byPID[pid]
	if group != nil {
		group.refs++
	}
	heldGroups.Unlock()
	if group != nil {
		if group.settled() {
			group.releaseBase()
		}
		group.put()
	}
}

// groupProcesses returns a worker's Job Object members. A process that leads no Job Object has the group the
// census gives it, which on Windows is itself.
func groupProcesses(table census.Table, pgid int) []census.Process {
	group, err := acquireGroup(pgid)
	if errors.Is(err, syscall.ESRCH) {
		return table.Group(pgid)
	}
	if err != nil {
		return nil
	}
	defer group.put()
	pids, err := group.job.PIDs()
	if err != nil {
		return nil
	}
	members := []census.Process{}
	for _, pid := range pids {
		if process, present := table[pid]; present {
			members = append(members, process)
		}
	}
	return members
}

// ownWorkerGroup starts a queue worker with a console of its own that has no window, and a process group of
// its own, so CTRL_BREAK reaches it and its command alone. A new visible console can be handed to Windows Terminal
// when that is the default terminal; a console with no window cannot. The worker leaves the helpers' Job Object only when
// that Job Object allows it: CREATE_BREAKAWAY_FROM_JOB against one that forbids it fails the start.
func ownWorkerGroup(cmd *exec.Cmd) {
	breakaway, err := winproc.BreakawayFlag()
	if err != nil {
		cmd.Err = err
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | breakaway}
}

// trackWorkerGroup holds the worker's group from the moment its Job Object has the worker in it, so the daemon
// can still cancel the queue job if the worker exits and leaves descendants behind. A handle opened right
// after the start pins the PID, so the loop never polls an unrelated process that reuses it.
func trackWorkerGroup(cmd *exec.Cmd) {
	pin, err := winproc.OpenProcess(cmd.Process.Pid, 0)
	if err != nil {
		return
	}
	if birth, birthErr := pin.Birth(); birthErr == nil {
		leaderBirths.Store(cmd.Process.Pid, birth)
	}
	go func() {
		defer pin.Close()
		for pin.Running() {
			group, err := acquireGroup(cmd.Process.Pid)
			if err == nil {
				group.put()
				return
			}
			if !errors.Is(err, syscall.ESRCH) && !errors.Is(err, errNotJoined) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

// workerJob stays open for the life of the worker; its Job Object persists while a handle or member exists.
var workerJob *winproc.Job

// joinWorkerGroup puts the worker in its own named Job Object before it starts the command. Go exposes no
// thread handle for a suspended start, so the worker assigns itself. A refusal ends the queue job with the
// reason in its log. A variable so a test can make the refusal reproducible.
var joinWorkerGroup = func() error {
	job, _, err := winproc.CreateWorkerJob()
	if err == nil {
		if err = job.AssignSelf(); err != nil {
			job.Close()
		}
	}
	if err != nil {
		return fmt.Errorf("The queue job was refused: %w", err)
	}
	workerJob = job
	return nil
}

func ctrlBreakMain(args []string) int {
	pid := 0
	if len(args) == 1 {
		pid, _ = strconv.Atoi(args[0])
	}
	if pid <= 1 {
		fmt.Fprintln(os.Stderr, "agent-heavy: ctrl-break needs a process group id")
		return exitUsage
	}
	if err := winproc.SendCtrlBreak(pid); err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	return 0
}

// sendCtrlBreak runs the console helper, which has a deadline: a console is per process, and the daemon must keep
// its own. The caller holds the group, whose leader handle keeps the PID from naming another process meanwhile.
func sendCtrlBreak(pgid int) error {
	cmd, err := selfexec.Command("ctrl-break", strconv.Itoa(pgid))
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		return err
	case <-time.After(breakDeadline):
		_ = cmd.Process.Kill()
		<-done
		return errors.New("the console helper did not finish in time")
	}
}

// signalProcess probes a group (a negative pid, signal 0) or a single process.
func signalProcess(pid int, signal syscall.Signal) error {
	if pid < 0 {
		return signalProcessGroup(-pid, signal)
	}
	if signal != 0 {
		return errors.New("Signalling a single process is not supported on Windows")
	}
	process, err := winproc.OpenProcess(pid, 0)
	if errors.Is(err, winproc.ErrExited) {
		return syscall.ESRCH
	}
	if err != nil {
		return err
	}
	defer process.Close()
	if !process.Running() {
		return syscall.ESRCH
	}
	return nil
}

// signalProcessGroup maps the Unix signals the queue sends onto Windows. Signal 0 probes. SIGKILL terminates the
// Job Object. The interrupting signals start one escalation per group, in the background: CTRL_BREAK, then
// termination of whatever is left after cancelGrace, or at once if the break cannot be sent. Stop suspends every thread
// of every process in the Job Object and continue resumes them (see pauseGroup).
func signalProcessGroup(pgid int, signal syscall.Signal) error {
	group, err := acquireGroup(pgid)
	if errors.Is(err, syscall.ESRCH) {
		// Descendants of a leader that is gone keep the group alive, as on Unix; refuse to call it empty. Without a
		// recorded birth there is no leader to follow, and the group is empty.
		recorded, known := leaderBirths.Load(pgid)
		if !known {
			return syscall.ESRCH
		}
		survivors, scanErr := winproc.Descendants(pgid, recorded.(string))
		if scanErr != nil {
			return fmt.Errorf("%w: %v", errOrphans, scanErr)
		}
		if len(survivors) > 0 {
			return fmt.Errorf("%w (processes %v)", errOrphans, survivors)
		}
		leaderBirths.Delete(pgid)
		return syscall.ESRCH
	}
	if err != nil {
		return err
	}
	switch signal {
	case 0:
		defer group.put()
		pids, err := group.job.PIDs()
		if err != nil {
			return err
		}
		if len(pids) == 0 && !group.process.Running() {
			return syscall.ESRCH
		}
		return nil
	case syscall.SIGKILL:
		defer group.put()
		fmt.Fprintf(os.Stderr, "agent-heavy: terminating the Job Object of queue job group %d\n", pgid)
		return group.job.Terminate()
	case sigStop:
		defer group.put()
		return pauseGroup(group)
	case sigCont:
		defer group.put()
		return resumeGroup(group)
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT:
		heldGroups.Lock()
		if group.escalating {
			heldGroups.Unlock()
			group.put()
			return nil
		}
		group.escalating = true
		heldGroups.Unlock()
		// The escalation keeps the reference it was given: the caller's own put is the escalation's to make.
		go func() {
			defer func() {
				heldGroups.Lock()
				group.escalating = false
				heldGroups.Unlock()
				group.put()
			}()
			if err := sendCtrlBreak(pgid); err != nil || !group.job.WaitEmpty(cancelGrace) {
				fmt.Fprintf(os.Stderr, "agent-heavy: terminating the Job Object of queue job group %d after its interrupt (%v)\n", pgid, err)
				_ = group.job.Terminate()
			}
		}()
		return nil
	}
	group.put()
	return fmt.Errorf("Signal %d has no Windows form", signal)
}

// pauseGroup suspends every thread of the worker's Job Object. The caller has verified the group's ownership from the
// row (PID plus creation time); every process is verified again as a member of the Job Object before its threads are
// touched. A refusal leaves nothing suspended: the threads this call stopped are resumed before it returns, and the
// error says what happened. A process that left the Job Object (an msys or Cygwin child can, issue 185) would keep
// running while the row said Paused, so one that is found refuses the pause the same way.
func pauseGroup(group *workerGroup) error {
	heldGroups.Lock()
	paused := group.suspension != nil
	heldGroups.Unlock()
	if paused {
		return errors.New("The job was not paused: it is already paused")
	}
	suspension, err := group.job.Suspend()
	if err != nil {
		return fmt.Errorf("The job was not paused: %v. Anything that had been paused was resumed", err)
	}
	if suspension.Threads() == 0 {
		return errors.New("The job was not paused: it has no running process")
	}
	outside, err := leftJobObject(group)
	if err != nil || len(outside) > 0 {
		cause := fmt.Sprintf("processes [%s] are outside its Job Object and would keep running", strings.Join(outside, ", "))
		if err != nil {
			cause = fmt.Sprintf("it could not be checked for processes outside its Job Object: %v", err)
		}
		if resumeErr := suspension.Resume(); resumeErr != nil {
			return fmt.Errorf("The job was not paused: %s. Resuming what had been paused also failed: %v", cause, resumeErr)
		}
		return fmt.Errorf("The job was not paused: %s. Anything that had been paused was resumed", cause)
	}
	heldGroups.Lock()
	group.suspension = suspension
	heldGroups.Unlock()
	return nil
}

// resumeHeld and resumeEverything are what resumeGroup calls, variables so a test can make a resume fail part way.
var (
	resumeHeld       = func(held *winproc.Suspension) error { return held.Resume() }
	resumeEverything = func(job *winproc.Job, done map[uint32]bool) error { _, err := job.ResumeAll(done); return err }
)

// resumeGroup starts what pauseGroup stopped. While this daemon holds the pause it resumes exactly the threads it
// suspended; a failure leaves the held suspension with the threads that did not resume, so the retry is exact too. After a
// daemon restart nothing is held, and it calls ResumeThread once for each thread of the Job Object, which takes back the
// pause's own count and leaves any other suspension (a runtime's, a debugger's) where it is; its retry after a failure skips
// the threads the failed attempt already took the pause's count from. A failure leaves the row Paused, so the operator can
// resume again.
func resumeGroup(group *workerGroup) error {
	heldGroups.Lock()
	held := group.suspension
	group.suspension = nil
	done := maps.Clone(group.resumed)
	heldGroups.Unlock()
	var err error
	if held != nil {
		if err = resumeHeld(held); err != nil {
			heldGroups.Lock()
			group.suspension = held
			heldGroups.Unlock()
		}
	} else {
		if done == nil {
			done = map[uint32]bool{}
		}
		err = resumeEverything(group.job, done)
		heldGroups.Lock()
		group.resumed = nil
		if err != nil {
			group.resumed = done
		}
		heldGroups.Unlock()
	}
	if err != nil {
		return fmt.Errorf("The job was not fully resumed: %v; resume it again to start the rest", err)
	}
	return nil
}

// consoleHost says path is a console window host Windows starts for a console process: conhost.exe in the system
// directory, or Windows Terminal's OpenConsole.exe in the packaged-apps directory. Such a host shows as the worker's
// child, belongs to no job and holds no work, so it is not a process that escaped. A process of another file with the
// same name is not exempt.
func consoleHost(path, systemDirectory, programFiles string) bool {
	path = strings.ToLower(filepath.ToSlash(path))
	system := strings.ToLower(filepath.ToSlash(systemDirectory))
	apps := strings.ToLower(filepath.ToSlash(programFiles)) + "/windowsapps/"
	return path == system+"/conhost.exe" || programFiles != "" && strings.HasPrefix(path, apps) && strings.HasSuffix(path, "/openconsole.exe")
}

// leftJobObject describes the live descendants of the worker that its Job Object does not hold.
func leftJobObject(group *workerGroup) ([]string, error) {
	birth, err := group.process.Birth()
	if err != nil {
		return nil, err
	}
	below, err := winproc.Descendants(group.pgid, birth)
	if err != nil {
		return nil, err
	}
	inside, err := group.job.PIDs()
	if err != nil {
		return nil, err
	}
	held := map[int]bool{}
	for _, pid := range inside {
		held[pid] = true
	}
	system, _ := windows.GetSystemDirectory()
	programFiles, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	outside := []string{}
	for _, pid := range below {
		if !held[pid] && !consoleHost(winproc.ImagePath(pid), system, programFiles) {
			outside = append(outside, winproc.Describe(pid))
		}
	}
	return outside, nil
}

// readApps lists every process for the hog list. Memory is each process's private working set (see winproc.App). Windows
// has no process groups, so a process leads its own; tagQueueGroups gives a queue job's processes their worker's group.
func readApps() ([]census.AppProcess, error) {
	apps, err := winproc.Apps()
	if err != nil {
		return nil, err
	}
	processes := make([]census.AppProcess, 0, len(apps))
	for _, app := range apps {
		uid := -2 // anyone else, as the census listing says
		if app.Mine {
			uid = os.Getuid()
		}
		// Without ".exe", so the patterns written for other systems' executable names (codex, claude) match too.
		command := filepath.ToSlash(app.Image)
		if len(command) > 4 && strings.EqualFold(command[len(command)-4:], ".exe") {
			command = command[:len(command)-4]
		}
		processes = append(processes, census.AppProcess{PID: app.PID, PPID: app.ParentPID, PGID: app.PID, UID: uid,
			RSSBytes: int64(app.MemoryBytes), CPUPercent: app.CPUPercent, Command: command, Name: command[strings.LastIndexByte(command, '/')+1:]})
	}
	return processes, nil
}

// tagQueueGroups sets the group of every process in a queue worker's Job Object to the worker's PID, which is the
// group the receipts name, so the hog list counts the queue's own jobs as Queue jobs and not as other apps. A worker
// that is gone or whose Job Object cannot be opened is skipped: its processes then count as the apps they are.
func tagQueueGroups(processes []census.AppProcess, queued map[int]bool) {
	for pgid := range queued {
		// Opened and closed here, not held: the hog sample reads receipts of jobs the scheduler never samples, and a held
		// group would pin their handles until a sweep this process does not run.
		process, job, err := openGroup(pgid)
		if err != nil {
			continue
		}
		pids, err := job.PIDs()
		job.Close()
		process.Close()
		if err != nil {
			continue
		}
		inJob := map[int]bool{}
		for _, pid := range pids {
			inJob[pid] = true
		}
		for i := range processes {
			if inJob[processes[i].PID] {
				processes[i].PGID = pgid
			}
		}
	}
}
