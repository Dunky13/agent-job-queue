package backend

import (
	"errors"
	"strings"
	"testing"
)

func TestActionMessagesAreTheControllersSentences(t *testing.T) {
	for args, want := range map[string]string{
		"next 7":                 "Job #7 moved to the front of its lane.",
		"last 7":                 "Job #7 moved to the end of its lane.",
		"next 7 8":               "2 jobs moved to the front of their lanes.",
		"last 7 8 9":             "3 jobs moved to the end of their lanes.",
		"start 7":                "Job #7 requested to start outside the parallel limit.",
		"cancel 7":               "Cancellation requested for job #7.",
		"pause-job 7":            "Job #7 paused.",
		"resume-job 7":           "Job #7 resumed.",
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

// A daemon from before the list form reads only id, so it refuses the list without moving anything.
func TestMovingSeveralJobsExplainsAnOlderDaemon(t *testing.T) {
	g := &Gate{queueControl: func(operation string, payload Object) (Object, error) {
		if _, single := payload["id"]; single || operation != "next" {
			t.Errorf("sent %s %v", operation, payload)
		}
		return nil, errors.New("Invalid queue job ID")
	}}
	if _, err := dispatchCommand(g, []string{"next", "7", "8"}); err == nil || !strings.Contains(err.Error(), "restart the queue") {
		t.Fatal(err)
	}
}
