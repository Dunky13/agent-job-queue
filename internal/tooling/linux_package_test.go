package tooling

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The package smoke test's package-manager calls keep their output for the log and have a limit of their own, so a stalled
// mirror fails in the step that stalled, naming it, and not with the job's timeout and no trace.
func runPackageManagerBound(t *testing.T, body string) (int, string, string) {
	t.Helper()
	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("coreutils timeout is not installed")
	}
	lib, err := filepath.Abs("../../scripts/package-manager-bound.sh")
	if err != nil {
		t.Fatal(err)
	}
	logs := t.TempDir()
	script := "fail() { echo \"FAILED: $*\" >&2; exit 1; }\nsource " + lib + "\n" + body
	command := exec.Command("/bin/bash", "-c", script)
	command.Env = append(os.Environ(), "PM_LOG_DIR="+logs, "PM_KILL_AFTER=1")
	output, err := command.CombinedOutput()
	code := 0
	if err != nil {
		exitError, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = exitError.ExitCode()
	}
	return code, string(output), logs
}

func TestPackageManagerOutputIsKeptAndAFailureShowsIt(t *testing.T) {
	code, output, logs := runPackageManagerBound(t, `pm 'installing the thing' 30 bash -c 'echo fetched a; echo "E: no such package" >&2'; echo after`)
	if code != 0 || !strings.Contains(output, "after") {
		t.Fatalf("a successful command must pass quietly, got status %d and %q", code, output)
	}
	if kept, err := os.ReadFile(filepath.Join(logs, "pm-1.log")); err != nil || !strings.Contains(string(kept), "fetched a") || !strings.Contains(string(kept), "E: no such package") {
		t.Fatalf("the output of a successful command must be kept in the log: %q, %v", kept, err)
	}
	code, output, _ = runPackageManagerBound(t, `pm 'installing the thing' 30 bash -c 'echo "E: unable to locate package x" >&2; exit 100'`)
	if code == 0 || !strings.Contains(output, "E: unable to locate package x") || !strings.Contains(output, "installing the thing failed with status 100") {
		t.Fatalf("a failure must show the command's own output and name the step, got status %d and %q", code, output)
	}
}

func TestAStalledPackageManagerFailsNamingWhatStalled(t *testing.T) {
	code, output, _ := runPackageManagerBound(t, `pm 'downloading build 7 (deb)' 1 bash -c 'echo "Get:1 http://mirror/pool x"; exec tail -f /dev/null'`)
	if code == 0 || !strings.Contains(output, "gave up after 1s on: downloading build 7 (deb)") || !strings.Contains(output, "Get:1 http://mirror/pool x") {
		t.Fatalf("a stalled command must end with its step named and the output so far shown, got status %d and %q", code, output)
	}
}

func TestAPackageManagerThatIgnoresTermIsKilledAndNamedAsStalled(t *testing.T) {
	code, output, _ := runPackageManagerBound(t, `pm 'downloading build 7 (rpm)' 1 bash -c 'trap "" TERM; echo "Downloading packages"; while :; do tail -f /dev/null; done'`)
	if code == 0 || !strings.Contains(output, "gave up after 1s on: downloading build 7 (rpm)") || !strings.Contains(output, "Downloading packages") {
		t.Fatalf("a command that ignores TERM must end named as stalled, with its output shown, got status %d and %q", code, output)
	}
}

func TestEveryPackageManagerCallInThePackageTestIsBoundedAndKeepsItsOutput(t *testing.T) {
	body, err := os.ReadFile("../../scripts/test-linux-package-inner.sh")
	if err != nil {
		t.Fatal(err)
	}
	managers := regexp.MustCompile(`\b(apt-get|dnf|pacman)\b`)
	bounded := regexp.MustCompile(`\bpm ['"]`)
	for number, line := range strings.Split(string(body), "\n") {
		code, _, _ := strings.Cut(line, "#")
		if !managers.MatchString(code) || strings.Contains(code, "apt_bound=") || strings.Contains(code, "dnf_bound=") {
			continue
		}
		if !bounded.MatchString(code) {
			t.Errorf("line %d runs a package manager outside pm, with no limit of its own: %s", number+1, strings.TrimSpace(line))
		}
		if strings.Contains(code, "/dev/null") {
			t.Errorf("line %d throws a package manager's output away: %s", number+1, strings.TrimSpace(line))
		}
	}
}
