//go:build windows

package backend

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `agent-heavy version` read service metadata that Windows has no reader for and failed with "service metadata reads are not
// supported on windows yet". It answers from the linked build now, with a profile that holds no installation record.
func TestVersionAnswersOnWindows(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	for _, args := range [][]string{{"version"}, {"version", "--json"}} {
		if code := VersionMain(args); code != 0 {
			t.Fatalf("agent-heavy %s exited %d", strings.Join(args, " "), code)
		}
	}
}

// The payload script links the release version and build as this does; the report must carry both, and the line say them.
func TestVersionOfALinkedWindowsBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-heavy.exe")
	link := "-X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=7 -X github.com/Dunky13/agent-job-queue/internal/buildinfo.version=0.1.0"
	build := exec.Command("go", "build", "-p", "2", "-trimpath", "-ldflags", link, "-o", path, "./cmd/agent-heavy")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := exec.Command(path, "version", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	if err := json.Unmarshal(out, &report); err != nil || report["version"] != "0.1.0" || report["build"] != float64(7) || report["tracked"] != true || report["displayVersion"] != "0.1.0 (build 7)" {
		t.Fatalf("%s, %v", out, err)
	}
	if out, err = exec.Command(path, "version").Output(); err != nil || strings.TrimSpace(string(out)) != "0.1.0 (build 7)" {
		t.Fatalf("%q, %v", out, err)
	}
}
