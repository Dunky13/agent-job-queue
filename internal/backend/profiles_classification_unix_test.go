//go:build unix

package backend

import (
	"os"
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
func TestProfileMissingDirectoryIdentityNeverSpawnsGit(t *testing.T) {
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "spawned")
	if e := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	missing := filepath.Join(t.TempDir(), "deleted", "worktree")
	wantScope, wantRepository := profileDirectoryIdentity(missing)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, e := os.Stat(marker); e == nil {
		t.Fatal("Fixture: the reference computation should have used the real git")
	}
	identities := map[string]profileIdentity{}
	for range 2 {
		got := profileDescriptionIdentity(missing, identities)
		if got.scope != wantScope || got.repository != wantRepository || got.repository != "" {
			t.Fatal("A missing directory has a different identity", got, wantScope)
		}
	}
	for _, directory := range []string{"", "relative/path"} {
		if got := profileDescriptionIdentity(directory, identities); got != (profileIdentity{}) {
			t.Fatalf("%q was identified: %v", directory, got)
		}
	}
	if _, e := os.Stat(marker); e == nil {
		t.Fatal("git was spawned for a directory that does not exist")
	}
	profileDescriptionIdentity(t.TempDir(), identities)
	if _, e := os.Stat(marker); e != nil {
		t.Fatal("Fixture: an existing directory should consult git")
	}
}
