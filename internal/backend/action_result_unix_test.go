//go:build unix

package backend

import (
	"io"
	"os"
	"strings"
	"testing"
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
	if err := os.WriteFile(resourceSettingsPath(g), []byte(`{"headroom.memory": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := StatusData(g)
	if err != nil {
		t.Fatal(err)
	}
	notes := status.Scheduler.Notes
	if len(status.Jobs) != 1 || status.Jobs[0].StatusWord != "Waiting" || len(notes) == 0 || notes[len(notes)-1].Text != "Headroom settings unreadable" ||
		!strings.Contains(notes[len(notes)-1].Detail, "whole percent from 5 to 50") {
		t.Fatalf("%+v %+v", status.Jobs, notes)
	}
}
