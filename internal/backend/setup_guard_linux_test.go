//go:build linux

package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

// fakeProc stands in for /proc for one process: its descriptor reads follow a script, the last result repeating, and its
// other files are fixed, except that a stat or a comm can change after some reads.
type fakeProc struct {
	fd        []error // one result per read after the first, which the caller made; nil is readable
	files     map[string]string
	statAfter map[int]string // from the nth read of stat on, serve this text
	commAfter string         // from the second read of comm on, serve this name
	reads     int
	stats     int
	comms     int
	pauses    int
}

func (p *fakeProc) install(t *testing.T) {
	t.Helper()
	oldDir, oldFile, oldPause := readProcDir, readProcFile, pauseForProc
	t.Cleanup(func() { readProcDir, readProcFile, pauseForProc = oldDir, oldFile, oldPause })
	readProcDir = func(string) ([]os.DirEntry, error) {
		index := min(p.reads, len(p.fd)-1)
		p.reads++
		return nil, p.fd[index]
	}
	readProcFile = func(path string) ([]byte, error) {
		switch filepath.Base(path) {
		case "stat":
			p.stats++
			text := p.files["stat"]
			for from, replacement := range p.statAfter {
				if p.stats >= from {
					text = replacement
				}
			}
			return []byte(text), nil
		case "comm":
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

const (
	statRunning = "4242 (agent-heavy) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 777 1000000 100 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	statZombie  = "4242 (agent-heavy) Z 1 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 777 0 0 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	statOther   = "4242 (agent-heavy) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 999 1000000 100 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
)

func ownStatus(threads int) string {
	uid := os.Getuid()
	return fmt.Sprintf("Name:\tagent-heavy\nUid:\t%d\t%d\t%d\t%d\nThreads:\t%d\n", uid, uid, uid, uid, threads)
}

var errDenied = &os.PathError{Op: "open", Path: "/proc/4242/fd", Err: syscall.EACCES}

// The kernel refuses /proc/PID/fd to its owner while a helper execs or exits (a zombie not yet reaped, a child
// between fork and exec). Each case is a helper that setup must not misread as a holder it cannot see, or one it must
// keep refusing because it is still there, still unreadable and may hold the lock.
func TestUnreadableHolderSettlesOnlyWhenItStopsBeingUnreadable(t *testing.T) {
	agent := func(stat string, threads int) map[string]string {
		return map[string]string{"stat": stat, "comm": "agent-heavy\n", "status": ownStatus(threads)}
	}
	for name, test := range map[string]struct {
		proc        fakeProc
		wantEntries bool // the descriptors became readable
		wantSettled bool // no holder, or no process
		wantRefused bool // still unreadable: setup stays refused
		wantPauses  int
	}{
		"readable on the second look":                    {proc: fakeProc{fd: []error{nil}, files: agent(statRunning, 1)}, wantEntries: true, wantPauses: 1},
		"gone on the second look":                        {proc: fakeProc{fd: []error{os.ErrNotExist}, files: agent(statRunning, 1)}, wantSettled: true, wantPauses: 1},
		"a zombie that is its whole group holds nothing": {proc: fakeProc{fd: []error{errDenied}, files: agent(statZombie, 1)}, wantSettled: true},
		"a zombie leader whose group has threads":        {proc: fakeProc{fd: []error{errDenied}, files: agent(statZombie, 3)}, wantRefused: true, wantPauses: unreadableAttempts - 1},
		"a live helper that stays unreadable":            {proc: fakeProc{fd: []error{errDenied}, files: agent(statRunning, 4)}, wantRefused: true, wantPauses: unreadableAttempts - 1},
		"a zombie whose pid is reused meanwhile":         {proc: fakeProc{fd: []error{errDenied}, files: agent(statZombie, 1), statAfter: map[int]string{2: statOther}}, wantRefused: true, wantPauses: unreadableAttempts - 1},
		"a pid taken by a program that never holds it":   {proc: fakeProc{fd: []error{errDenied}, files: agent(statRunning, 4), commAfter: "ssh-agent\n"}, wantSettled: true},
		"another user's queue":                           {proc: fakeProc{fd: []error{errDenied}, files: map[string]string{"stat": statRunning, "comm": "agent-heavy\n", "status": "Uid:\t1\t1\t1\t1\nThreads:\t1\n"}}, wantSettled: true},
	} {
		proc := test.proc
		proc.install(t)
		entries, settled, err := settleUnreadable("4242", errDenied)
		if entries != nil || settled != test.wantSettled || (err != nil) != test.wantRefused || (test.wantEntries && (settled || err != nil)) {
			t.Errorf("%s: settled=%v err=%v, want settled=%v refused=%v entries=%v", name, settled, err, test.wantSettled, test.wantRefused, test.wantEntries)
		}
		if proc.pauses != test.wantPauses {
			t.Errorf("%s: %d pauses, want %d", name, proc.pauses, test.wantPauses)
		}
	}
}
