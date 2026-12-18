//go:build unix

package backend

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
		"this test, which no app started":           {chain, os.Getpid(), "runs"},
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
