package backend

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestUpdateRestartMarkerRules(t *testing.T) {
	g := testGate(t)
	boot, err := BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	dead := 99000
	for signalProcess(dead, 0) == nil {
		dead++
	}
	self, err := queueDaemonIdentity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	valid := func() Object {
		return Object{"version": 1, "boot": boot, "daemonPid": dead, "daemonBirth": "Mon Jan  1 00:00:00 2024", "build": 390,
			"preparedAt": now.Format(time.RFC3339Nano), "expiresAt": now.Add(time.Hour).Format(time.RFC3339Nano)}
	}
	cases := []struct {
		name   string
		own    int
		change func(Object)
		ok     bool
	}{
		{"valid", 391, func(Object) {}, true},
		{"same build", 390, func(Object) {}, true},
		{"another boot", 391, func(m Object) { m["boot"] = "00000000-0000-4000-8000-000000000000" }, false},
		{"expired", 391, func(m Object) { m["expiresAt"] = now.Add(-time.Second).Format(time.RFC3339Nano) }, false},
		{"live old daemon", 391, func(m Object) { m["daemonPid"], m["daemonBirth"] = self.PID, self.Birth }, false},
		{"unknown version", 391, func(m Object) { m["version"] = 2 }, false},
		{"extra field", 391, func(m Object) { m["extra"] = true }, false},
		{"unknown daemon build", 0, func(Object) {}, false},
		{"marker build too old", 391, func(m Object) { m["build"] = minimumAdoptableBuild - 1 }, false},
		{"marker build newer than the daemon", 390, func(m Object) { m["build"] = 391 }, false},
		{"no marker build", 391, func(m Object) { delete(m, "build") }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			marker := valid()
			c.change(marker)
			if err := WritePrivate(updateRestartPath(g), marker); err != nil {
				t.Fatal(err)
			}
			if err := updateRestartAdoptable(g, now, c.own); (err == nil) != c.ok {
				t.Fatalf("adoptable = %v, want %v", err, c.ok)
			}
		})
	}
	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "marker.json")
		if err := WritePrivate(target, valid()); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(updateRestartPath(g))
		if err := os.Symlink(target, updateRestartPath(g)); err != nil {
			t.Fatal(err)
		}
		if err := updateRestartAdoptable(g, now, 391); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a symlink must be refused: %v", err)
		}
	})
	t.Run("not private", func(t *testing.T) {
		_ = os.Remove(updateRestartPath(g))
		if err := WritePrivate(updateRestartPath(g), valid()); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(updateRestartPath(g), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := updateRestartAdoptable(g, now, 391); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a marker the account does not keep private must be refused: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		_ = os.Remove(updateRestartPath(g))
		if err := updateRestartAdoptable(g, now, 391); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no marker is not an error to report: %v", err)
		}
	})
}

func TestUpdateRestartPrepareRefusalCancelsAndReportsCancelFailure(t *testing.T) {
	notReady := func(ops *[]string, cancel error) func(string) (Object, error) {
		return func(op string) (Object, error) {
			*ops = append(*ops, op)
			if op == "cancel-restart" {
				return Object{}, cancel
			}
			return Object{"ready": false}, nil
		}
	}
	var ops []string
	if code, err := prepareUntilReady(notReady(&ops, nil), 0, io.Discard); code != 1 || err == nil || !strings.Contains(err.Error(), "dispatch resumed") {
		t.Fatalf("a refused prepare must exit 1 and say dispatch resumed: %d %v", code, err)
	}
	if !slices.Equal(ops, []string{"prepare-restart", "cancel-restart"}) {
		t.Fatalf("the refusal must cancel the restart: %v", ops)
	}
	ops = nil
	code, err := prepareUntilReady(notReady(&ops, errors.New("socket gone")), 0, io.Discard)
	if code != 1 || err == nil || strings.Contains(err.Error(), "dispatch resumed") || !strings.Contains(err.Error(), "socket gone") {
		t.Fatalf("a failed cancel must be reported, not claimed as resumed: %d %v", code, err)
	}
	ops = nil
	failing := func(op string) (Object, error) {
		ops = append(ops, op)
		return nil, errors.New("daemon refused " + op)
	}
	code, err = prepareUntilReady(failing, time.Minute, io.Discard)
	if code != 125 || !slices.Equal(ops, []string{"prepare-restart", "cancel-restart"}) || !strings.Contains(err.Error(), "daemon refused cancel-restart") {
		t.Fatalf("a prepare error must still cancel and report both failures: %d %v %v", code, ops, err)
	}
}

func fileExistsPath(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestUpdateRestartPrepareRefusalNamesAdoption(t *testing.T) {
	adopting := func(string) (Object, error) { return Object{"ready": false, "adopting": true}, nil }
	if _, err := prepareUntilReady(adopting, 0, io.Discard); err == nil || !strings.Contains(err.Error(), "resuming after an update") {
		t.Fatalf("an adoption in progress needs its own message: %v", err)
	}
}
