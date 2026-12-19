package backend

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// With no daemon at all the gate does not wait for one: the restart is the paused one of ADR 0005.
func TestUpdateGateWithNoDaemonDoesNotWaitForOne(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	t.Setenv("AGENT_HEAVY_STATE", state)
	t.Setenv("AGENT_HEAVY_TEST_HOME", home)
	for _, name := range []string{"AGENT_HEAVY_CONFIG", "AGENT_HEAVY_LEGACY_SLOT", "AGENT_HEAVY_ACTIVE", "AGENT_HEAVY_TEST_REMOTE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	command := exec.Command(os.Args[0], "update-gate", "run", "--json")
	command.Env = append(os.Environ(), "HOME="+home)
	var out, errs bytes.Buffer
	command.Stdout, command.Stderr = &out, &errs
	if err := command.Run(); err != nil {
		t.Fatalf("%v %s", err, errs.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[1], `{"phase":"ready","message":"No queue daemon is running`) || !strings.Contains(lines[1], `"adoptable":false`) {
		t.Fatalf("progress:\n%s", out.String())
	}
	if fileExistsPath(filepath.Join(state, "drain.json")) || fileExistsPath(filepath.Join(state, "update-drain.json")) {
		t.Fatal("a gate with no daemon wrote a drain")
	}
}
