//go:build unix

package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// TestActionContractGolden pins the two small answers a shell parses besides a status: the sentence an accepted
// change prints (wire.Result) and the structured error a failed profiles command prints. The C# and Swift clients
// parse these fixtures. Regenerate with `go test -p 2 ./internal/backend -run '^TestActionContractGolden$' -update`.
func TestActionContractGolden(t *testing.T) {
	result, err := json.Marshal(wire.Result{Message: actionMessage([]string{"next", "12"})})
	if err != nil {
		t.Fatal(err)
	}
	var failure bytes.Buffer
	if code := LearningCLI(nil, []string{"bogus", "--json"}, nil, &failure, &bytes.Buffer{}); code != 125 {
		t.Fatalf("a bad operation exited %d", code)
	}
	for path, body := range map[string][]byte{
		"../../native/tests/fixtures/action-result.json":    result,
		"../../native/tests/fixtures/controller-error.json": bytes.TrimSpace(failure.Bytes()),
	} {
		var indented bytes.Buffer
		if err := json.Indent(&indented, body, "", "  "); err != nil {
			t.Fatal(err)
		}
		indented.WriteByte('\n')
		if *updateStatusContract {
			if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
			t.Errorf("%s is stale (%v). Regenerate it with: go test -p 2 ./internal/backend -run '^TestActionContractGolden$' -update", path, err)
		}
	}
}
