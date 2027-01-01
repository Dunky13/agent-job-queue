package backend

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

// A correction rotates the scheduling generation, so until the controller's next pass its heartbeat is from the generation before and the scheduling view says
// "unavailable" with no host. The list read right after the correction must still grade what was learned on this machine, as the next read does.
func TestLearningListKeepsItsConfidenceUntilTheControllerHasCaughtUpWithACorrection(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	identity := observeClassified(t, store, "tests", "big", "Go tests", "go", "big")
	host := fixtureResourceHost()
	recordProfileOn(t, store, "recent", identity, text(host["machine"]), resourceNow())
	settings, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	boot, e := BootIdentity()
	if e != nil {
		t.Fatal(e)
	}
	status := Object{"generation": settings["generation"], "boot": boot, "sampledAt": resourceNow(), "updatedAt": "fixture", "host": host, "jobs": Object{}, "available": true, "admissionReady": true}
	confidence := func() string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := LearningCLI(g, []string{"list", "--json"}, nil, &out, &errs); code != 0 {
			t.Fatalf("list failed: %s%s", out.String(), errs.String())
		}
		var page struct{ Profiles []struct{ Confidence string } }
		if e := json.Unmarshal(out.Bytes(), &page); e != nil || len(page.Profiles) != 1 {
			t.Fatalf("the list is %s (%v)", out.String(), e)
		}
		return page.Profiles[0].Confidence
	}
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), status); e != nil {
		t.Fatal(e)
	}
	settled := confidence()
	if settled == "unknown" {
		t.Fatalf("a group with a recent run on the controller's machine is graded %q", settled)
	}
	// The correction: a new generation the controller's heartbeat does not carry yet.
	status["generation"] = "the generation before the correction"
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), status); e != nil {
		t.Fatal(e)
	}
	if view, e := SchedulingView(g); e != nil || view["available"] != false {
		t.Fatalf("the scheduling view is %v (%v), expected it unavailable until the controller has run again", view, e)
	}
	if got := confidence(); got != settled {
		t.Fatalf("right after a correction the list grades the group %q, and %q once the controller has run", got, settled)
	}
}
