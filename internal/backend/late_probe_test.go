//go:build unix

package backend

import (
	"errors"
	"testing"
)

// TestRunProbesBeforeSubmittingWhenTheDrainEndedBeforeItWasRead: the entry probe
// was skipped because a drain was active, but the drain is gone by the time run
// reads it, so run goes on to submit. The skipped probe must run first.
func TestRunProbesBeforeSubmittingWhenTheDrainEndedBeforeItWasRead(t *testing.T) {
	g := testGate(t)
	probed := errors.New("late probe ran")
	g.lateProbe = func() error { return probed }
	code, err := RunInLaneOnDrain(g, []string{"true"}, "", "", drainWait)
	if code != 125 || !errors.Is(err, probed) {
		t.Fatalf("run reached the queue before its skipped probe: %d %v", code, err)
	}
}
