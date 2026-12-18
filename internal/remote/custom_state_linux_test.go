//go:build linux

package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

// A custom state, data and config directory from the paths record (ADR 0016) reaches every
// place agent-remote locates files: its own state, the install marker and the queue's job logs.
func TestRemoteFollowsTheRecordedDirectories(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	state, data, config := filepath.Join(root, "s/agent-heavy"), filepath.Join(root, "d/agent-heavy"), filepath.Join(root, "c/agent-heavy")
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HEAVY_TEST_REQUIRE_RECORD", "1")
	t.Setenv("AGENT_HEAVY_STATE", "")
	t.Setenv("AGENT_HEAVY_CONFIG", "")
	t.Setenv("AGENT_REMOTE_TEST_MODE", "")
	for _, directory := range []string{filepath.Dir(paths.RecordPath(home)), filepath.Join(state, "logs")} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	record := `{"version":1,"state":"` + state + `","data":"` + data + `","config":"` + config + `"}`
	if err := os.WriteFile(paths.RecordPath(home), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}

	p, err := newPaths()
	if err != nil {
		t.Fatal(err)
	}
	if p.state != filepath.Join(state, "remote") || p.config != filepath.Join(config, "remote.json") {
		t.Errorf("remote paths ignore the record: state %s, config %s", p.state, p.config)
	}
	if got, err := defaultDataDirectory(home); err != nil || got != data {
		t.Errorf("the pending-install marker is looked up in %s (%v), not the recorded data directory", got, err)
	}
	if got, err := queueState(); err != nil || got != state {
		t.Fatalf("queue state is %s (%v), not the recorded one", got, err)
	}

	logPath := filepath.Join(state, "logs/7.log")
	if err := os.WriteFile(logPath, []byte("recorded state\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(home, ".local/state/agent-heavy/logs")
	if err := os.MkdirAll(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	strayLog := filepath.Join(stray, "8.log")
	if err := os.WriteFile(strayLog, []byte("default state\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &queueAPI{run: func(context.Context, []string, []byte) (map[string]any, error) {
		return map[string]any{"jobs": []any{map[string]any{"id": 7, "logPath": logPath}, map[string]any{"id": 8, "logPath": strayLog}}}, nil
	}}
	read := func(id int64) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		api.log(w, httptest.NewRequest(http.MethodGet, "/api/jobs/log", nil), id)
		return w
	}
	if w := read(7); w.Code != 200 || !strings.Contains(w.Body.String(), "recorded state") {
		t.Errorf("a log under the recorded state: %d %s", w.Code, w.Body.String())
	}
	if w := read(8); w.Code != 502 {
		t.Errorf("a log under the default state, not the recorded one, was served: %d", w.Code)
	}
}
