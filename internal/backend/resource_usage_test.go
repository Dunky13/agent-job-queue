package backend

import (
	"fmt"
	"testing"
)

// A decision describes a waiting job. A job the queue started since the
// controller wrote its status does not keep the refusal it had.
func TestStatusDropsTheDecisionOfAJobThatHasStarted(t *testing.T) {
	refused := Object{"prediction": statusPrediction(), "observed": nil, "decision": Object{"allowed": false, "reason": "An unfamiliar job is next"}}
	scenario := statusScenario{name: "startedSinceTheLastTick", mode: "adaptive", resources: statusResources("adaptive", Object{statusRunningToken: refused, statusQueuedToken: refused}, Object{}), snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{
		"1": statusCommand(statusRunningToken, Object{"Running": Object{"start": "2026-10-18T21:07:00.000001+02:00"}}, 0),
		"2": statusCommand(statusQueuedToken, Object{"Queued": Object{}}, 0),
	}}}
	data, e := StatusData(prepareStatusScenario(t, scenario))
	if e != nil {
		t.Fatal(e)
	}
	for _, job := range data.Jobs {
		waiting := job.State == "queued"
		if (job.Resources.Decision != nil) != waiting {
			t.Fatalf("job %d (%s) decision %v", job.ID, job.State, fmt.Sprint(job.Resources.Decision))
		}
	}
}
