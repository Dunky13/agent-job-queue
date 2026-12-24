//go:build unix

package backend

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// copyProgram is a copy of the test binary under name, which TestMain runs as agent-heavy or as the app.
func copyProgram(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestHolderChainFollowsAppSuperviseHelper runs the real chain, a test parent standing in for the app,
// its `supervise`, and the daemon that holds the lock, and checks each link the ownership check reads.
func TestHolderChainFollowsAppSuperviseHelper(t *testing.T) {
	w := newSuperviseWorld(t)
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	chain := installHolderChain{
		app:    copyProgram(t, dir, "AgentQueue"),
		heavy:  copyProgram(t, dir, "agent-heavy"),
		remote: filepath.Join(dir, "agent-remote"),
	}
	parent := w.command(nil, fixtureSupervisingApp, chain.heavy)
	parent.Path = chain.app
	parent.Args[0] = chain.app
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })
	var supervisePID int
	if _, err := fmt.Fscanf(bufio.NewReader(stdout), "supervise %d\n", &supervisePID); err != nil {
		t.Fatal(err)
	}
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	fixtureUntil(t, 30*time.Second, func() bool { _, err := g.QueueControl("build", nil); return err == nil })
	report, err := g.QueueControl("build", nil)
	if err != nil {
		t.Fatal(err)
	}
	daemon, _ := integer(report["pid"])
	if daemon == 0 || daemon == supervisePID {
		t.Fatalf("daemon %d, supervise %d", daemon, supervisePID)
	}

	if err := chain.owns("agent-heavy", daemon); err != nil {
		t.Fatalf("the app's own daemon is not owned: %v", err)
	}
	// The daemon's own worker is the same program with the daemon as its parent, not `supervise`.
	started, release := filepath.Join(w.home, "started"), filepath.Join(w.home, "release")
	job := w.command(nil, "run", "--", "/bin/sh", "-c", `touch "$1"; while [ ! -f "$2" ]; do sleep .05; done`, "fixture", started, release)
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600); _ = job.Wait() })
	fixtureUntil(t, 30*time.Second, func() bool { _, err := os.Stat(started); return err == nil })
	worker := 0
	if out, err := exec.Command("pgrep", "-P", strconv.Itoa(daemon)).Output(); err == nil {
		for _, field := range strings.Fields(string(out)) {
			pid, _ := strconv.Atoi(field)
			if exe, err := installProcessExecutable(pid); err == nil && exe == chain.heavy {
				worker = pid
			}
		}
	}
	if worker == 0 {
		t.Fatal("no worker of the daemon found")
	}
	if err := chain.owns("agent-heavy", worker); err == nil || !strings.Contains(err.Error(), "is not agent-heavy supervise") {
		t.Fatalf("a worker of the daemon passed for a helper of supervise: %v", err)
	}
	// A process no app started: a child this test starts and reaps, read through the real kernel like any other.
	stranger := exec.Command("/bin/sleep", "600")
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stranger.Process.Kill()
		_, _ = stranger.Process.Wait()
	})
	for name, test := range map[string]struct {
		chain installHolderChain
		pid   int
		want  string
	}{
		"a helper of another executable":            {installHolderChain{app: chain.app, heavy: filepath.Join(dir, "other"), remote: chain.remote}, daemon, "runs"},
		"another app":                               {installHolderChain{app: filepath.Join(dir, "Other"), heavy: chain.heavy, remote: chain.remote}, daemon, "app "},
		"the phone service's program":               {chain, daemon, ""},
		"supervise itself, whose parent is the app": {chain, supervisePID, "runs"},
		"the app itself":                            {chain, parent.Process.Pid, "runs"},
		"a process no app started":                  {chain, stranger.Process.Pid, "runs"},
		"no such process":                           {chain, 1 << 22, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			helper := "agent-heavy"
			if name == "the phone service's program" {
				helper = "agent-remote"
			}
			err := test.chain.owns(helper, test.pid)
			if err == nil || (test.want != "" && !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("owned or the wrong reason: %v", err)
			}
		})
	}

	if runtime.GOOS != "linux" {
		return
	}
	// A package upgrade replaced the files while the processes ran: their links read " (deleted)", and
	// only the recorded path with that suffix is accepted, and only on Linux's chain.
	for _, path := range []string{chain.heavy, chain.app} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := chain.owns("agent-heavy", daemon); err == nil {
		t.Fatal("a replaced binary was accepted without the Linux rule")
	}
	chain.deletedOK = true
	if err := chain.owns("agent-heavy", daemon); err != nil {
		t.Fatalf("the recorded paths with (deleted) were refused: %v", err)
	}
	other := chain
	other.heavy = filepath.Join(dir, "elsewhere")
	if err := other.owns("agent-heavy", daemon); err == nil {
		t.Fatal("a deleted executable was accepted for a path it was not recorded as")
	}
	other = chain
	other.app = filepath.Join(dir, "Elsewhere")
	if err := other.owns("agent-heavy", daemon); err == nil {
		t.Fatal("a deleted app was accepted for a path it was not recorded as")
	}
}

// The " (deleted)" text names an unlinked file, not a file that happens to carry the text in its name.
func TestHolderChainDeletedSuffixNeedsAnUnlinkedExecutable(t *testing.T) {
	chain := installLinuxChain("/usr/bin/agent-queue")
	if chain.heavy != "/usr/bin/agent-heavy" || chain.remote != "/usr/bin/agent-remote" || !chain.deletedOK {
		t.Fatalf("the Linux chain is not the package's: %+v", chain)
	}
	// This test binary runs from a file that still has a name.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	chain.heavy = self
	if chain.matches(os.Getpid(), self+" (deleted)", self) {
		t.Fatal("a still-linked executable was accepted as deleted")
	}
	if !chain.matches(os.Getpid(), self, self) {
		t.Fatal("the recorded path itself was refused")
	}
	chain.deletedOK = false
	if chain.matches(os.Getpid(), self+" (deleted)", self) {
		t.Fatal("(deleted) was accepted without the Linux rule")
	}
}

// Every process of the chain has its start time read before anything else about it, so a pid recycled between the
// reads shows up as a different start time.
func TestHolderChainReadsEachStartTimeFirst(t *testing.T) {
	var order []string
	saved := [4]any{readProcessStart, readProcessExecutable, readProcessParent, readProcessArguments}
	t.Cleanup(func() {
		readProcessStart, readProcessExecutable = saved[0].(func(int) (string, error)), saved[1].(func(int) (string, error))
		readProcessParent, readProcessArguments = saved[2].(func(int) (int, error)), saved[3].(func(int) ([]string, error))
	})
	programs := map[int]string{10: "/heavy", 20: "/heavy", 30: "/app"}
	parents := map[int]int{10: 20, 20: 30, 30: 2}
	readProcessStart = func(pid int) (string, error) { order = append(order, fmt.Sprintf("start %d", pid)); return "1", nil }
	readProcessExecutable = func(pid int) (string, error) {
		order = append(order, fmt.Sprintf("exe %d", pid))
		return programs[pid], nil
	}
	readProcessParent = func(pid int) (int, error) { return parents[pid], nil }
	readProcessArguments = func(int) ([]string, error) { return []string{"agent-heavy", "supervise"}, nil }
	if err := (installHolderChain{app: "/app", heavy: "/heavy", remote: "/remote"}).owns("agent-heavy", 10); err != nil {
		t.Fatal(err)
	}
	first := map[string]int{}
	for i, step := range order {
		if _, seen := first[step]; !seen {
			first[step] = i
		}
	}
	for _, pid := range []int{10, 20, 30} {
		start, exe := first[fmt.Sprintf("start %d", pid)], first[fmt.Sprintf("exe %d", pid)]
		if _, read := first[fmt.Sprintf("exe %d", pid)]; !read || start > exe {
			t.Fatalf("process %d: its executable was read before its start time: %v", pid, order)
		}
	}
}
