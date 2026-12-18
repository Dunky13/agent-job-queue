//go:build unix

package backend

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// A trailing --json makes an action print only its message, and a refusal still fails as before.
func TestActionJSONPrintsOnlyTheMessage(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = write
	code, runErr := dispatch(g, []string{"scheduling", "fixed", "--json"})
	os.Stdout = stdout
	write.Close()
	output, _ := io.ReadAll(read)
	if code != 0 || runErr != nil || string(output) != `{"message":"Scheduling changed to Fixed."}`+"\n" {
		t.Fatalf("%d %v %q", code, runErr, output)
	}
	if _, runErr = dispatch(g, []string{"scheduling", "bogus", "--json"}); runErr == nil {
		t.Fatal("an invalid mode was accepted")
	}
}

// An unreadable headroom file must not hide the queue: the status still arrives, with the default headroom
// and a scheduler note that says what is wrong.
func TestStatusSurvivesUnreadableHeadroomSettings(t *testing.T) {
	g := testGate(t)
	fakeQueue(t, g, testSnapshot(Object{"3": Object{"status": Object{"Queued": Object{}}, "priority": 0, "path": g.State}}))
	if err := os.WriteFile(resourceSettingsPath(g), []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := StatusData(g)
	if err != nil {
		t.Fatal(err)
	}
	notes := status.Scheduler.Notes
	// The note reaches the dashboard and agents: it names the problem, never a path.
	if len(status.Jobs) != 1 || status.Jobs[0].StatusWord != "Waiting" || len(notes) == 0 || notes[len(notes)-1].Text != "Headroom settings unreadable" ||
		!strings.Contains(notes[len(notes)-1].Detail, "The headroom settings file cannot be read") || strings.Contains(notes[len(notes)-1].Detail, g.State) {
		t.Fatalf("%+v %+v", status.Jobs, notes)
	}
}

func TestHeadroomSettingsErrorsCarryNoPath(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	path := resourceSettingsPath(g)
	if err := os.WriteFile(path, []byte(`{"headroom.memory": 20}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // readable by others: not private
		t.Fatal(err)
	}
	if _, err := LoadResourceSettings(g); err == nil || err.Error() != "The headroom settings file is not private" {
		t.Fatalf("%v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil { // content that cannot be read as settings
		t.Fatal(err)
	}
	if _, err := LoadResourceSettings(g); err == nil || strings.Contains(err.Error(), g.State) || err.Error() != "The headroom settings file cannot be read" {
		t.Fatalf("%v", err)
	}
}

func TestSystemReadingLeavesTheDashboardControlsOut(t *testing.T) {
	queue := withoutActions(wire.Queue{Status: "running", Actions: wire.QueueActions{Resume: wire.Action{Enabled: true}}})
	data, err := json.Marshal(wire.System{Queue: queue})
	if err != nil || strings.Contains(string(data), `"actions"`) {
		t.Fatalf("%v %s", err, data)
	}
}
