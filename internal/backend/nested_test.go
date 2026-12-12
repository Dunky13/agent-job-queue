package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent-heavy call made inside a running queued job runs inline in the
// outer job's slot, even at limit 1, and returns the inner command's status.
func TestRealDaemonNestedRunInsideAQueuedJobRunsInline(t *testing.T) {
	f := daemonAcceptance(t)
	acceptanceSetLimit(t, f, 1)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Jobs do not inherit AGENT_HEAVY_ variables, so the private queue is named again.
	script := `export AGENT_HEAVY_CONFIG="$2" AGENT_HEAVY_STATE="$3" AGENT_HEAVY_LEGACY_SLOT="$4"
"$1" run -- /bin/sh -c 'echo "inner $AGENT_HEAVY_ACTIVE"; exit 4'; echo $? > nested.code
"$1" run --lane qa -- /usr/bin/true; echo $? > lane.code`
	outer := f.launch("/bin/sh", "-c", script, "fixture", executable, f.gate.Config, f.gate.State, f.gate.Slot)
	out := outer.wait(t, 0)
	if readText(t, filepath.Join(f.root, "nested.code")) != "4\n" {
		t.Fatalf("the nested command must run inline and return its status: %q %q", out, outer.errors.String())
	}
	token := CommandToken(mustTask(t, f.gate, f.latestTask()))
	if !strings.Contains(out, "inner "+token) || !strings.Contains(out, "running this command inline in its slot") {
		t.Fatalf("nested output: %q", out)
	}
	if readText(t, filepath.Join(f.root, "lane.code")) != "2\n" {
		t.Fatal("a nested lane run must be refused")
	}
	if len(f.taskIDs()) != 1 {
		t.Fatalf("a nested run must not create a job: %v", f.taskIDs())
	}
}
