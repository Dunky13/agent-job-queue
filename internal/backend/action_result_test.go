package backend

import (
	"strings"
	"testing"
)

func TestActionMessagesAreTheControllersSentences(t *testing.T) {
	for args, want := range map[string]string{
		"next 7":                 "Job #7 moved to the front of its lane.",
		"last 7":                 "Job #7 moved to the end of its lane.",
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
