package backend

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func restartBuildInfo(t *testing.T, home string, build int) {
	t.Helper()
	dir := filepath.Join(home, ".local/share/agent-heavy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"schemaVersion":1,"repository":"Dunky13/agent-job-queue","version":"0.1.0","commit":"%s","build":%d}`, strings.Repeat("a", 40), build)
	if err := os.WriteFile(filepath.Join(dir, "build-info.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *daemonFixture) setBuild(build int) {
	restartBuildInfo(f.t, filepath.Join(f.root, "home"), build)
}

func (f *daemonFixture) markerPath() string { return updateRestartPath(f.gate) }

func (f *daemonFixture) jobRow(id int) queueJob {
	f.t.Helper()
	s, err := openQueueStore(f.gate.State, false)
	if err != nil {
		f.t.Fatal(err)
	}
	defer s.close()
	j, err := s.job(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

func fileExistsPath(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestUpdateRestartPrepareRefusalNamesAdoption(t *testing.T) {
	adopting := func(string) (Object, error) { return Object{"ready": false, "adopting": true}, nil }
	if _, err := prepareUntilReady(adopting, 0, io.Discard); err == nil || !strings.Contains(err.Error(), "resuming after an update") {
		t.Fatalf("an adoption in progress needs its own message: %v", err)
	}
}
