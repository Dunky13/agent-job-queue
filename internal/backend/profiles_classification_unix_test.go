//go:build unix

package backend

import (
	"path/filepath"
	"testing"
)

func TestFailedHistoryPassDoesNotHoldAdmissions(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	// A vocabulary this build does not know fails the catalog read the pass needs.
	family := profileDigest([]any{"future"})
	if e = store.connection(true, func(c profileSQL) error {
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{"INSERT INTO learning_profiles VALUES (?,NULL,NULL,NULL,1,0,?)", []any{family, 1e12}},
			{"INSERT INTO learning_members VALUES (?,?,NULL,NULL,NULL,?)", []any{family, family, 1e12}},
			{"INSERT INTO learning_classification VALUES (?,NULL,'future','other')", []any{family}},
			{"UPDATE learning_similarity_state SET version=1 WHERE id=1", nil},
		} {
			if e := profileExec(c, statement.query, statement.args...); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	sampler := NewResourceSampler(g.State, &admissionFixtureBackend{pressure: "normal", processCount: map[int]uint64{}})
	if e = serveScheduler(g, sampler, true); e != nil {
		t.Fatal("A failed history pass stopped the controller:", e)
	}
	status, e := ReadPrivate(filepath.Join(g.State, "resource-status.json"))
	if e != nil || status["host"] == nil || status["reason"] == "Resource collection failed; admissions held" {
		t.Fatalf("A failed history pass held admissions: %v %v", status, e)
	}
	if e = store.connection(false, func(c profileSQL) error {
		row, e := profileRow(c, "SELECT version FROM learning_similarity_state WHERE id=1")
		if e == nil && metric(row["version"]) >= profileClassificationVersion {
			t.Error("Fixture: the pass should have failed, not completed")
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}
