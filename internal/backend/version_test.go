package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type updateFixture struct {
	root, app, state string
	manifest         Manifest
}

func updateTestFixture(t *testing.T) *updateFixture {
	t.Helper()
	directory := t.TempDir()
	info := metadataTestInfo(t, "20")
	commit := strings.Repeat("a", 40)
	info.Commit = &commit
	f := &updateFixture{root: filepath.Join(directory, "installed"), app: filepath.Join(directory, "Agent Queue.app"), state: filepath.Join(directory, "state"), manifest: Manifest{BuildInfo: info, Tag: "build-20-aaaaaaa", Asset: "Agent-Queue-0.1.0-universal.zip"}}
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestVersionCLIRejectsRemovedUpdatesCommand(t *testing.T) {
	if code := Main([]string{"updates", "check"}); code == 0 {
		t.Fatal("the removed updates command was accepted")
	}
	if code := VersionMain([]string{"version", "--build", "1"}); code != 2 {
		t.Fatalf("version accepted an unknown argument: %d", code)
	}
}
