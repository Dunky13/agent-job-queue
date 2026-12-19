//go:build unix

package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// TestSuperviseStatusContractGolden pins the lines `supervise` writes on its status channel, as the real
// serializer produces them, for the shells that parse them (Swift today, C# in WP8). Regenerate with
// `go test -p 2 ./internal/backend -run '^TestSuperviseStatusContractGolden$' -update`.
func TestSuperviseStatusContractGolden(t *testing.T) {
	lines := []superviseLine{
		{Type: "startup", State: "starting", Message: "Starting the queue…"},
		{Type: "helper", Helper: helperQueue, Phase: phaseStarting},
		{Type: "helper", Helper: helperQueue, Phase: phaseRunning, PID: 4242},
		{Type: "helper", Helper: helperResources, Phase: phaseAdopted},
		{Type: "helper", Helper: helperRemote, Phase: phaseWaiting},
		{Type: "helper", Helper: helperRemote, Phase: phaseFailed, Reason: "agent-remote.exe on disk is build 7 but the running supervisor is build 8; run the update gate and restart Agent Queue instead"},
		{Type: "helper", Helper: helperQueue, Phase: phaseStopping},
		{Type: "helper", Helper: helperQueue, Phase: phaseStopped},
		{Type: "startup", State: "ready"},
		{Type: "startup", State: "failed", Message: "The queue could not start."},
		{Type: "error", Message: "Unknown command \"x\""},
		{Type: "stopped"},
	}
	var encoded []json.RawMessage
	for _, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, data)
	}
	body, err := json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, body, "", "  "); err != nil {
		t.Fatal(err)
	}
	indented.WriteByte('\n')
	const path = "../../native/tests/fixtures/supervise-status.json"
	if *updateStatusContract {
		if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
		t.Errorf("%s is stale (%v). Regenerate it with: go test -p 2 ./internal/backend -run '^TestSuperviseStatusContractGolden$' -update", path, err)
	}
}
