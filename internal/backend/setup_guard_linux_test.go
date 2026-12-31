//go:build linux

package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A lock held by a process outside the package chain, here this test binary, refuses setup; a free lock does not.
func TestSetupGuardRefusesAnUnownedHolder(t *testing.T) {
	state := t.TempDir()
	if err := setupGuard(state); err != nil {
		t.Fatalf("no lock is held, yet setup was refused: %v", err)
	}
	lock := filepath.Join(state, "queue-daemon.lock")
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	err = setupGuard(state)
	if err == nil || !strings.Contains(err.Error(), "queue-daemon.lock") {
		t.Fatalf("an unowned holder must refuse setup naming the lock, got %v", err)
	}
	// The page shows the refusal as a requirement with its own title, and says how to find the process.
	var refusal *setupRefusal
	if !errors.As(err, &refusal) || refusal.title != "Review the running queue process" || !strings.Contains(refusal.detail, "pgrep -a agent-") {
		t.Fatalf("the refusal must carry its title and the way out, got %#v", err)
	}
}

// A refusal is not for one try: setup next keeps asking while the holder is there, and says none once it is gone.
func TestSetupNextKeepsRefusingWhileAnUnownedHolderExists(t *testing.T) {
	state := t.TempDir()
	file, err := os.OpenFile(filepath.Join(state, "queue-daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	facts := setupFacts{account: "Linux", guard: func() error { return setupGuard(state) }}
	for try := 1; try <= 2; try++ {
		result, err := decideSetupNext(context.Background(), facts)
		if err != nil || result.Action != setupAsk || len(result.Issues) != 1 || result.Issues[0].ID != "queue-holder" {
			t.Fatalf("try %d: want a standing question, got %+v, %v", try, result, err)
		}
	}
	file.Close()
	if result, err := decideSetupNext(context.Background(), facts); err != nil || result.Action != setupNone {
		t.Fatalf("with the holder gone, want none, got %+v, %v", result, err)
	}
}

func TestUnreadableHolderMatters(t *testing.T) {
	const self = 1000
	for name, test := range map[string]struct {
		comm string
		uids []uint32
		want bool
	}{
		"our own helper":                 {"agent-heavy", []uint32{self, self, self, self}, true},
		"root's helper":                  {"agent-remote", []uint32{0, 0, 0, 0}, true},
		"another user's queue":           {"agent-heavy", []uint32{1001, 1001, 1001, 1001}, false},
		"our program that is no helper":  {"ssh-agent", []uint32{self, self, self, self}, false},
		"an agent with an unreadable id": {"agent-heavy", nil, true},
		"saved id is ours":               {"agent-heavy", []uint32{1001, 1001, self, 1001}, true},
	} {
		if got := unreadableHolderMatters(test.comm, test.uids, self); got != test.want {
			t.Errorf("%s: got %v, want %v", name, got, test.want)
		}
	}
	status := "Name:\tagent-heavy\nUid:\t1001\t1001\t1001\t1001\nGid:\t1\t1\t1\t1\n"
	if uids := procUIDs(status); len(uids) != 4 || uids[0] != 1001 {
		t.Errorf("procUIDs = %v", uids)
	}
	if procUIDs("Uid:\tx\n") != nil || procUIDs("") != nil {
		t.Error("a status without readable ids must give none")
	}
}

// fdRead is one scripted read of a process's descriptors.
type fdRead struct {
	entries []os.DirEntry
	err     error
}

// fakeProc stands in for /proc for one process: its descriptor reads follow a script, the last result repeating, and its
// other files are fixed, except that a comm can change after the first read.
type fakeProc struct {
	fd        []fdRead // one result per read after the first, which the caller made
	files     map[string]string
	commAfter string // from the second read of comm on, serve this name
	reads     int
	comms     int
	pauses    int
}

func (p *fakeProc) install(t *testing.T) {
	t.Helper()
	oldDir, oldFile, oldPause := readProcDir, readProcFile, pauseForProc
	t.Cleanup(func() { readProcDir, readProcFile, pauseForProc = oldDir, oldFile, oldPause })
	readProcDir = func(string) ([]os.DirEntry, error) {
		result := p.fd[min(p.reads, len(p.fd)-1)]
		p.reads++
		return result.entries, result.err
	}
	readProcFile = func(path string) ([]byte, error) {
		if filepath.Base(path) == "comm" {
			p.comms++
			if p.comms > 1 && p.commAfter != "" {
				return []byte(p.commAfter), nil
			}
		}
		if text, ok := p.files[filepath.Base(path)]; ok {
			return []byte(text), nil
		}
		return nil, os.ErrNotExist
	}
	pauseForProc = func(time.Duration) { p.pauses++ }
}

// A stat record: state, parent, group, session, tty, foreground group, flags, four fault counts, utime, stime, two child
// times, priority, nice, then num_threads (field 20) and the start time (field 22).
func statRecord(state string, threads int) string {
	return fmt.Sprintf("4242 (agent-heavy) %s 1 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 %d 0 777 0 0 18446744073709551615\n", state, threads)
}

func ownStatus() string {
	uid := os.Getuid()
	return fmt.Sprintf("Name:\tagent-heavy\nUid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid)
}

var errDenied = &os.PathError{Op: "open", Path: "/proc/4242/fd", Err: syscall.EACCES}

// The kernel refuses /proc/PID/fd to its owner while a helper execs or exits (a zombie not yet reaped, a child
// between fork and exec). Each case is a helper that setup must not misread as a holder it cannot see, or one it must
// keep refusing because it is still there, still unreadable and may hold the lock.
func TestUnreadableHolderSettlesOnlyWhenItStopsBeingUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "3"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := os.ReadDir(dir)
	if err != nil || len(listed) != 1 {
		t.Fatalf("a directory with one entry: %v %v", listed, err)
	}
	agent := func(stat string) map[string]string {
		return map[string]string{"stat": stat, "comm": "agent-heavy\n", "status": ownStatus()}
	}
	denied := []fdRead{{err: errDenied}}
	for name, test := range map[string]struct {
		proc        fakeProc
		first       error // the refusal the caller met; the permission error when nil
		wantEntries bool  // the descriptors became readable and come back
		wantSettled bool  // no holder, or no process
		wantRefused bool  // still unreadable, or refused for another reason: setup stays refused
		wantPauses  int
	}{
		"readable on the second look":                    {proc: fakeProc{fd: []fdRead{{entries: listed}}, files: agent(statRecord("S", 1))}, wantEntries: true, wantPauses: 1},
		"gone on the second look":                        {proc: fakeProc{fd: []fdRead{{err: os.ErrNotExist}}, files: agent(statRecord("S", 1))}, wantSettled: true, wantPauses: 1},
		"a zombie that is its whole group holds nothing": {proc: fakeProc{fd: denied, files: agent(statRecord("Z", 1))}, wantSettled: true},
		"a zombie leader whose group has threads":        {proc: fakeProc{fd: denied, files: agent(statRecord("Z", 3))}, wantRefused: true, wantPauses: unreadableAttempts},
		"a record the kernel never filled in":            {proc: fakeProc{fd: denied, files: agent(statRecord("Z", 0))}, wantRefused: true, wantPauses: unreadableAttempts},
		"a live helper that stays unreadable":            {proc: fakeProc{fd: denied, files: agent(statRecord("S", 4))}, wantRefused: true, wantPauses: unreadableAttempts},
		"a pid taken by a program that never holds it":   {proc: fakeProc{fd: denied, files: agent(statRecord("S", 4)), commAfter: "ssh-agent\n"}, wantSettled: true, wantPauses: 1},
		"another user's queue":                           {proc: fakeProc{fd: denied, files: map[string]string{"stat": statRecord("S", 1), "comm": "agent-heavy\n", "status": "Uid:\t1\t1\t1\t1\n"}}, wantSettled: true},
		"an error that is not a refusal":                 {proc: fakeProc{fd: []fdRead{{err: syscall.EIO}}, files: agent(statRecord("S", 1))}, first: syscall.EIO, wantRefused: true},
		"a refusal by EPERM is asked again too":          {proc: fakeProc{fd: []fdRead{{entries: listed}}, files: agent(statRecord("S", 1))}, first: &os.PathError{Op: "open", Path: "/proc/4242/fd", Err: syscall.EPERM}, wantEntries: true, wantPauses: 1},
		"a zombie whose comm has a parenthesis in it":    {proc: fakeProc{fd: denied, files: agent("4242 (agent-) Z) Z 1 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 777 0 0 18446744073709551615\n")}, wantSettled: true},
	} {
		proc := test.proc
		proc.install(t)
		first := test.first
		if first == nil {
			first = errDenied
		}
		budget := unreadableAttempts
		entries, settled, err := settleUnreadable("4242", first, &budget)
		if settled != test.wantSettled || (err != nil) != test.wantRefused || (len(entries) == 1) != test.wantEntries {
			t.Errorf("%s: entries=%v settled=%v err=%v, want entries=%v settled=%v refused=%v", name, entries, settled, err, test.wantEntries, test.wantSettled, test.wantRefused)
		}
		if proc.pauses != test.wantPauses {
			t.Errorf("%s: %d pauses, want %d", name, proc.pauses, test.wantPauses)
		}
	}
}

// The attempts to settle are one budget for the whole scan, not one per process: after it is used up a process that stays
// unreadable is refused at once, while a zombie that one read clears is still settled.
func TestUnreadableHoldersShareOneBudgetAcrossAScan(t *testing.T) {
	live := &fakeProc{fd: []fdRead{{err: errDenied}}, files: map[string]string{"stat": statRecord("S", 4), "comm": "agent-heavy\n", "status": ownStatus()}}
	live.install(t)
	budget := 5
	if _, settled, err := settleUnreadable("4242", errDenied, &budget); settled || err == nil || live.pauses != 5 || budget != 0 {
		t.Fatalf("the first process should use the whole budget and be refused: settled=%v err=%v pauses=%d budget=%d", settled, err, live.pauses, budget)
	}
	if _, settled, err := settleUnreadable("4243", errDenied, &budget); settled || err == nil || live.pauses != 5 {
		t.Fatalf("the next process should be refused without waiting: settled=%v err=%v pauses=%d", settled, err, live.pauses)
	}
	zombie := &fakeProc{fd: []fdRead{{err: errDenied}}, files: map[string]string{"stat": statRecord("Z", 1), "comm": "agent-heavy\n", "status": ownStatus()}}
	zombie.install(t)
	if _, settled, err := settleUnreadable("4244", errDenied, &budget); !settled || err != nil {
		t.Fatalf("a lone zombie is settled with the budget spent: settled=%v err=%v", settled, err)
	}
}

// A helper that holds the lock and answers "permission denied" to the first look at its descriptors is found by the
// second: the settled read's descriptors are scanned, not skipped.
func TestLockHolderReadableOnTheSecondLookIsStillFound(t *testing.T) {
	dir := t.TempDir()
	sleep, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Skip("no /bin/sleep to copy")
	}
	helper := filepath.Join(dir, "agent-heavy")
	if err := os.WriteFile(helper, sleep, 0o755); err != nil {
		t.Fatal(err)
	}
	// A multicall sleep (busybox) picks its applet from its own name and would not run as agent-heavy.
	if err := exec.Command(helper, "0").Run(); err != nil {
		t.Skipf("/bin/sleep is not a standalone program that runs under another name: %v", err)
	}
	lock := filepath.Join(dir, "queue-daemon.lock")
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	child := exec.Command(helper, "60")
	child.ExtraFiles = []*os.File{file}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	target := "/proc/" + strconv.Itoa(child.Process.Pid) + "/fd"
	oldDir, oldPause := readProcDir, pauseForProc
	t.Cleanup(func() { readProcDir, pauseForProc = oldDir, oldPause })
	refused := false
	readProcDir = func(path string) ([]os.DirEntry, error) {
		if path == target && !refused {
			refused = true
			return nil, &os.PathError{Op: "open", Path: path, Err: syscall.EACCES}
		}
		return os.ReadDir(path)
	}
	pauseForProc = func(time.Duration) {}
	holders, err := installLinuxHost{}.LockHolders(context.Background(), lock)
	if err != nil || !refused || !slices.Contains(holders, child.Process.Pid) {
		t.Fatalf("holders %v (err %v, refused once: %v), want the helper %d", holders, err, refused, child.Process.Pid)
	}
}
