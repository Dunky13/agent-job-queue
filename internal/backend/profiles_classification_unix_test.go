//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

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
