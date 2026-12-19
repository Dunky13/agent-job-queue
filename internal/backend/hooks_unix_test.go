//go:build unix

package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHookBackgroundChildCannotOutliveTimeout(t *testing.T) {
	output := t.TempDir()
	r, plugin := hookRunnerFixture(t, fmt.Sprintf("#!/bin/sh\nsleep 60 &\necho $! > %q/child\nexit 0\n", output))
	r.timeout = 4 * time.Second
	r.dispatch(plugin, "lease.granted", Object{"event": "lease.granted"})
	fixtureUntil(t, 5*time.Second, func() bool { return acceptanceFileExists(filepath.Join(output, "child")) })
	body, err := os.ReadFile(filepath.Join(output, "child"))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(body)))
	r.wait()
	fixtureUntil(t, 2*time.Second, func() bool { return processGone(child) })
	if log := hookLog(t, r); !strings.Contains(log, "exit 0") {
		t.Fatalf("hook exit not logged: %q", log)
	}
}

func TestHookRetainsGroupLeaderUntilFinalSignal(t *testing.T) {
	output := t.TempDir()
	r, plugin := hookRunnerFixture(t, fmt.Sprintf("#!/bin/sh\nsleep 2 &\nprintf '%%s %%s' \"$$\" \"$(ps -o pgid= -p $$)\" > %q/identity\n", output))
	// The background sleep 2 must finish well before the deadline.
	r.timeout = 5 * time.Second
	r.dispatch(plugin, "lease.granted", Object{"event": "lease.granted"})
	defer r.wait()
	identity := filepath.Join(output, "identity")
	fixtureUntil(t, 5*time.Second, func() bool { return acceptanceFileExists(identity) })
	data, err := os.ReadFile(identity)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		t.Fatalf("invalid hook identity: %q", data)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := strconv.Atoi(fields[1])
	if err != nil || pgid <= 1 || pgid == processGroup() {
		t.Fatalf("invalid hook group: %q", data)
	}
	fixtureUntil(t, 5*time.Second, func() bool { return processGone(pid) })
	// An unreaped group leader reserves the numerical PGID until the runner's
	// last signal, even if all background members finish before the deadline.
	if err := signalProcess(pgid, 0); err != nil {
		t.Fatalf("hook group leader was reaped before final cleanup: %v", err)
	}
}

func TestHookSafetyIsCheckedAgainBeforeRun(t *testing.T) {
	output := t.TempDir()
	r, plugin := hookRunnerFixture(t, fmt.Sprintf("#!/bin/sh\ntouch %q/ran\n", output))
	if err := os.Chmod(filepath.Join(plugin.Dir, "hooks", "record"), 0o777); err != nil {
		t.Fatal(err)
	}
	r.dispatch(plugin, "lease.granted", Object{"event": "lease.granted"})
	r.wait()
	if acceptanceFileExists(filepath.Join(output, "ran")) {
		t.Fatal("a hook that became writable by others was run")
	}
	if log := hookLog(t, r); !strings.Contains(log, "skipped") {
		t.Fatalf("refusal not logged: %q", log)
	}
	if err := os.Chmod(filepath.Join(plugin.Dir, "hooks", "record"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plugin.Dir, 0o777); err != nil {
		t.Fatal(err)
	}
	r.dispatch(plugin, "lease.granted", Object{"event": "lease.granted"})
	r.wait()
	if acceptanceFileExists(filepath.Join(output, "ran")) {
		t.Fatal("a hook below a world-writable plugin directory was run")
	}
}
