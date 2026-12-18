package backend

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestActionMessagesAreTheControllersSentences(t *testing.T) {
	for args, want := range map[string]string{
		"next 7":                 "Job #7 moved to the front of its lane.",
		"last 7":                 "Job #7 moved to the end of its lane.",
		"start 7":                "Job #7 requested to start outside the parallel limit.",
		"cancel 7":               "Cancellation requested for job #7.",
		"resume":                 "Queue resumed.",
		"undrain --keep-paused":  "Drain removed. New jobs are accepted.",
		"limit 3":                "Parallel job limit changed to 3.",
		"scheduling adaptive":    "Scheduling changed to Adaptive.",
		"drain --for 120m":       "Draining for 2 hours. New jobs are not accepted; queued and running jobs are unaffected.",
		"drain --for 30m --wait": "Draining for 30 minutes. New jobs are not accepted; queued and running jobs are unaffected.",
		"status":                 "",
		"settings set a b":       "",
	} {
		if got := actionMessage(strings.Fields(args)); got != want {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
}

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
