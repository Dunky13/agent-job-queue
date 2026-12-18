//go:build windows

package backend

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/winproc"
	"golang.org/x/sys/windows"
)

// A Windows process has no process group the kernel can signal as one. A queue worker's group is its named
// Job Object, named by the worker's PID and creation time, and a process that leads only itself, such as the
// daemon, has a group of one.

// cancelGrace is how long a worker's processes have to leave after CTRL_BREAK before their Job Object
// is terminated.
const cancelGrace = 5 * time.Second

func processGroup() int { return os.Getpid() }

// platformCensus lists every process; see winproc.Listing for what a Windows row says.
func platformCensus(observer census.Observer) (census.Table, error) {
	listing, err := winproc.Listing()
	if err != nil {
		return nil, errors.New("Cannot establish process identity; shared slot retained")
	}
	return census.Parse(listing, observer)
}

// workerGroup is a worker's group, held open: the leader's process handle pins its PID, and the Job Object
// handle keeps the Job Object's name, which a named Job Object loses when its last handle closes even while
// members live. The daemon keeps both from the moment it first sees the group until the group is empty.
type workerGroup struct {
	process *winproc.Process
	job     *winproc.Job
	pending int // escalations still using the handles
}

var heldGroups = struct {
	sync.Mutex
	byPID map[int]*workerGroup
}{byPID: map[int]*workerGroup{}}

// holdGroup returns the held group led by pgid, opening and keeping it on first use. It reports ESRCH when
// the group does not exist: no such process, or a process that leads no Job Object.
func holdGroup(pgid int) (*workerGroup, error) {
	heldGroups.Lock()
	defer heldGroups.Unlock()
	if group := heldGroups.byPID[pgid]; group != nil {
		return group, nil
	}
	process, err := winproc.OpenProcess(pgid, 0)
	if errors.Is(err, winproc.ErrExited) {
		return nil, syscall.ESRCH
	}
	if err != nil {
		return nil, err
	}
	if !process.Running() {
		process.Close()
		return nil, syscall.ESRCH
	}
	birth, err := process.Birth()
	if err == nil {
		var name string
		if name, err = winproc.WorkerJobName(pgid, birth); err == nil {
			var job *winproc.Job
			if job, err = winproc.OpenWorkerJob(name); err == nil {
				group := &workerGroup{process: process, job: job}
				heldGroups.byPID[pgid] = group
				return group, nil
			}
		}
	}
	process.Close()
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil, syscall.ESRCH
	}
	return nil, err
}

// releaseGroup lets go of a group once it is empty and nothing is escalating against it.
func releaseGroup(pgid int, group *workerGroup) {
	heldGroups.Lock()
	defer heldGroups.Unlock()
	if heldGroups.byPID[pgid] != group || group.pending > 0 {
		return
	}
	delete(heldGroups.byPID, pgid)
	group.job.Close()
	group.process.Close()
}

// forgetGroup lets go of a group the scheduler no longer samples, unless an escalation is still using it.
func forgetGroup(pgid int) {
	heldGroups.Lock()
	group := heldGroups.byPID[pgid]
	heldGroups.Unlock()
	if group != nil {
		releaseGroup(pgid, group)
	}
}

// groupPIDs lists the group's members, and lets the group go when it is empty.
func groupPIDs(pgid int, group *workerGroup) ([]int, error) {
	pids, err := group.job.PIDs()
	if err == nil && len(pids) == 0 {
		releaseGroup(pgid, group)
	}
	return pids, err
}

// groupProcesses returns a worker's Job Object members, or the process alone when it leads no Job Object.
func groupProcesses(table census.Table, pgid int) []census.Process {
	group, err := holdGroup(pgid)
	if errors.Is(err, syscall.ESRCH) {
		if process, present := table[pgid]; present && process.UID == -1 {
			return []census.Process{process}
		}
		return nil
	}
	if err != nil {
		return nil
	}
	pids, err := groupPIDs(pgid, group)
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

// ownWorkerGroup starts a queue worker with a hidden console and a process group of its own, so
// CTRL_BREAK reaches it and its command alone. The worker leaves the helpers' Job Object only when
// that Job Object allows it: CREATE_BREAKAWAY_FROM_JOB against one that forbids it fails the start.
func ownWorkerGroup(cmd *exec.Cmd) {
	breakaway, err := winproc.BreakawayFlag()
	if err != nil {
		cmd.Err = err
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE | windows.CREATE_NEW_PROCESS_GROUP | breakaway, HideWindow: true}
}

// trackWorkerGroup keeps the worker's group open from the moment its Job Object exists, so the daemon can
// still cancel the queue job if the worker exits and leaves descendants behind. The started command's own
// handle pins the PID until the group is held.
func trackWorkerGroup(cmd *exec.Cmd) {
	pid := cmd.Process.Pid
	go func() {
		for {
			if _, err := holdGroup(pid); err == nil {
				return
			}
			if process, err := winproc.OpenProcess(pid, 0); err != nil || !process.Running() {
				if process != nil {
					process.Close()
				}
				return
			} else {
				process.Close()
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
		err = job.AssignSelf()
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

// sendCtrlBreak runs the console helper: a console is per process, and the daemon must keep its own. The
// caller holds the group's leader handle, so the PID cannot name another process meanwhile.
func sendCtrlBreak(pgid int) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, "ctrl-break", strconv.Itoa(pgid))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	return cmd.Run()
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

// signalProcessGroup maps the Unix signals the queue sends onto Windows. Signal 0 probes. SIGKILL
// terminates the Job Object. The interrupting signals send CTRL_BREAK and then terminate whatever is
// left after cancelGrace. Stop and continue have no Windows form yet, so pausing a running job fails.
func signalProcessGroup(pgid int, signal syscall.Signal) error {
	group, err := holdGroup(pgid)
	if err != nil {
		return err
	}
	switch signal {
	case 0:
		pids, err := groupPIDs(pgid, group)
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return syscall.ESRCH
		}
		return nil
	case syscall.SIGKILL:
		return group.job.Terminate()
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT:
		if err = sendCtrlBreak(pgid); err != nil {
			return err
		}
		heldGroups.Lock()
		group.pending++
		heldGroups.Unlock()
		go func() {
			if !group.job.WaitEmpty(cancelGrace) {
				_ = group.job.Terminate()
			}
			heldGroups.Lock()
			group.pending--
			heldGroups.Unlock()
			_, _ = groupPIDs(pgid, group)
		}()
		return nil
	}
	return errors.New("Pausing a running job is not supported on Windows yet")
}

// readApps has no Windows form yet, so the hog list reports its failure and stays empty.
func readApps() ([]census.AppProcess, error) {
	return nil, errors.New("The app listing is not available on Windows yet")
}
