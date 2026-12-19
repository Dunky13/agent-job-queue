//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkloadIdentitySourceRevisionTracksContextWithoutDiscardingLearning(t *testing.T) {
	directory := t.TempDir()
	bin := filepath.Join(directory, "bin")
	for _, path := range []string{bin, filepath.Join(directory, ".git")} {
		if e := os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
	}
	git := "#!/bin/sh\ncase \"$4\" in\n--path-format=absolute) printf '%s\\n%s\\n' \"$2\" \"$2/.git\" ;;\nHEAD) /bin/cat \"$2/revision\" ;;\n*) exit 1 ;;\nesac\n"
	if e := os.WriteFile(filepath.Join(bin, "git"), []byte(git), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin)
	if e := os.WriteFile(filepath.Join(directory, "revision"), []byte("first"), 0600); e != nil {
		t.Fatal(e)
	}
	first := identityForTest(t, []string{"go", "test", "./..."}, directory, map[string]string{"PATH": "/nonexistent"})
	if e := os.WriteFile(filepath.Join(directory, "revision"), []byte("second"), 0600); e != nil {
		t.Fatal(e)
	}
	second := identityForTest(t, []string{"go", "test", "./..."}, directory, map[string]string{"PATH": "/nonexistent"})
	if first["family"] != second["family"] || first["variant"] != second["variant"] || first["context"] == second["context"] {
		t.Fatal("A source revision reset resource learning or lost freshness context")
	}
}
