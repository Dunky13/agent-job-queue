//go:build windows

package selfexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	holdEnvironment   = "SELFEXEC_TEST_HOLD"
	reportEnvironment = "SELFEXEC_TEST_REPORT"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(holdEnvironment); dir != "" {
		os.Exit(hold(dir))
	}
	if os.Getenv(reportEnvironment) == "1" {
		image, _ := ImagePath()
		os.Stdout.WriteString(image + "\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// hold is a program the test renames while it runs: it says it started, waits for the go-ahead, then reports what a
// self-spawn does and what os.Executable says.
func hold(dir string) int {
	if err := os.WriteFile(filepath.Join(dir, "started"), nil, 0o600); err != nil {
		return 2
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	executable, _ := os.Executable()
	cmd, err := Command()
	if err != nil {
		return 3
	}
	cmd.Env = append(os.Environ(), holdEnvironment+"=", reportEnvironment+"=1")
	spawned, err := cmd.Output()
	if err != nil {
		return 4
	}
	report := executable + "\n" + string(spawned)
	if err := os.WriteFile(filepath.Join(dir, "report"), []byte(report), 0o600); err != nil {
		return 5
	}
	return 0
}

// TestWindowsSelfSpawnAfterTheImageIsRenamed is the installer's case (ADR 0015): a running image is renamed and a new file is
// written under the original name. os.Executable keeps the original path, which would start the new build, and Command
// must start the renamed file the process runs.
func TestWindowsSelfSpawnAfterTheImageIsRenamed(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "agent-heavy.exe")
	renamed := filepath.Join(dir, "agent-heavy.old-1a2b3c4d.exe")
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, self, 0o700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(original)
	child.Env = append(os.Environ(), holdEnvironment+"="+dir)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	until(t, "the program to start", func() bool { return exists(filepath.Join(dir, "started")) })

	if err := os.Rename(original, renamed); err != nil {
		t.Fatalf("a running image must be renamable: %v", err)
	}
	// The new build, written under the original name.
	if err := os.WriteFile(original, []byte("the new build"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the renamed program failed: %v", err)
	}
	report, err := os.ReadFile(filepath.Join(dir, "report"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(report)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected report %q", report)
	}
	t.Logf("os.Executable says %s", lines[0])
	if !strings.EqualFold(lines[1], renamed) {
		t.Fatalf("the self-spawn ran %s, not the renamed image %s", lines[1], renamed)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
