package backend

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The Windows app sends a learning change on the controller's standard input. If the app quits while it is writing, the controller reads a
// cut request: it must change nothing, and the whole request must change exactly one revision. So a change is sent or not, never half.
func TestLearningChangeFromCutInputChangesNothing(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	revision, e := store.Revision()
	if e != nil {
		t.Fatal(e)
	}
	request := fmt.Sprintf(`{"revision":%d,"feature":"scope:all","pin":"ignored"}`, revision)
	for cut := 0; cut < len(request); cut++ {
		var out, errs bytes.Buffer
		if code := LearningCLI(g, []string{"significance", group, "--json"}, strings.NewReader(request[:cut]), &out, &errs); code != 125 || !strings.Contains(out.String(), `"error"`) {
			t.Fatalf("a request cut after %d of %d bytes was not refused: %d %s", cut, len(request), code, out.String())
		}
		if now, e := store.Revision(); e != nil || now != revision {
			t.Fatalf("a request cut after %d bytes changed the learning: revision %d, was %d (%v)", cut, now, revision, e)
		}
	}
	var out, errs bytes.Buffer
	if code := LearningCLI(g, []string{"significance", group, "--json"}, strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(out.String(), errs.String())
	}
	if now, e := store.Revision(); e != nil || now != revision+1 {
		t.Fatalf("the whole request moved the revision to %d, want %d (%v)", now, revision+1, e)
	}
}
