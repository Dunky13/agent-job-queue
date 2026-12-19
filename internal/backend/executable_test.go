package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExecutableSearchPreservesSymlinkParentTraversal(t *testing.T) {
	directory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "target", "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target/child", filepath.Join(directory, "link")); err != nil {
		t.Fatal(err)
	}
	fixtureExecutable(t, filepath.Join(directory, "target", "fixture"), "#!/bin/sh\nprintf target", 0700)
	fixtureExecutable(t, filepath.Join(directory, "fixture"), "#!/bin/sh\nprintf wrong", 0700)
	var output bytes.Buffer
	if err := runExecutableObserved([]string{"fixture"}, directory, map[string]string{"PATH": "link/.."}, &output, &output, nil); err != nil || output.String() != "target" {
		t.Fatalf("PATH was cleaned before kernel traversal: output=%q err=%v", output.String(), err)
	}
}
