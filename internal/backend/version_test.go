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

func TestLinkedBuildReportIsTheVersionReportShape(t *testing.T) {
	for _, test := range []struct {
		version string
		build   int
		display string
		tracked bool
	}{
		{"", 0, "Agent Queue (untracked build)", false},
		{"", 7, "Agent Queue (build 7)", true},
		{"0.1.0", 7, "0.1.0 (build 7)", true},
		{"0.1.0", 0, "0.1.0 (untracked build)", false},
		{"not a version", 7, "Agent Queue (build 7)", true},
	} {
		got := linkedBuildReport(test.version, test.build)
		if got["displayVersion"] != test.display || got["tracked"] != test.tracked || got["commit"] != nil || (got["build"] == nil) == test.tracked {
			t.Errorf("%q build %d: %v", test.version, test.build, got)
		}
	}
}
