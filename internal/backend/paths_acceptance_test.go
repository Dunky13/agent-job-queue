//go:build unix

package backend

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

// runTestCLI runs this test binary as agent-heavy with exactly this environment.
func runTestCLI(t *testing.T, environment []string, args ...string) (string, string, error) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, args...)
	command.Env = environment
	var out, errors bytes.Buffer
	command.Stdout, command.Stderr = &out, &errors
	err = command.Run()
	return out.String(), errors.String(), err
}

// TestDaemonAndCLIShareThePathsInDifferentEnvironments is ADR 0016's acceptance
// test: the daemon starts with one XDG_STATE_HOME, a later CLI has another and
// no XDG_RUNTIME_DIR, and both reach the same state directory and socket.
func TestDaemonAndCLIShareThePathsInDifferentEnvironments(t *testing.T) {
	// A short name: unix socket paths are limited to about 100 bytes.
	home, err := os.MkdirTemp("", "aq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	// A stand-in for /run/user, so the production socket branch runs for real on Linux.
	runtimeRoot := filepath.Join(home, "rt")
	if err := os.MkdirAll(filepath.Join(runtimeRoot, strconv.Itoa(os.Getuid())), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HEAVY_TEST_RUNTIME_ROOT", runtimeRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "xdg-first"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	for _, name := range []string{"AGENT_HEAVY_STATE", "AGENT_HEAVY_CONFIG", "AGENT_HEAVY_LEGACY_SLOT", "AGENT_HEAVY_ACTIVE", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	base := []string{"AGENT_HEAVY_TEST_RUNTIME_ROOT=" + runtimeRoot, "HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_STATE_HOME=" + os.Getenv("XDG_STATE_HOME"), "XDG_DATA_HOME=" + os.Getenv("XDG_DATA_HOME"), "XDG_CONFIG_HOME=" + os.Getenv("XDG_CONFIG_HOME")}
	if _, stderr, err := runTestCLI(t, base, "setup"); err != nil {
		t.Fatalf("setup: %v %s", err, stderr)
	}
	location, err := paths.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(location.State), 0o700); err != nil {
		t.Fatal(err)
	}
	daemon := exec.Command(os.Args[0], "daemon")
	daemon.Env = base
	logPath := filepath.Join(t.TempDir(), "daemon.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	daemon.Stdout, daemon.Stderr = log, log
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- daemon.Wait() }()
	t.Cleanup(func() {
		_ = daemon.Process.Signal(syscall.SIGTERM)
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			_ = daemon.Process.Kill()
			<-ended
		}
	})
	// Another login's environment: its own XDG_STATE_HOME and no XDG_RUNTIME_DIR.
	other := []string{"AGENT_HEAVY_TEST_RUNTIME_ROOT=" + runtimeRoot, "HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_STATE_HOME=" + filepath.Join(home, "xdg-second")}
	var lastStatus string
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, stderr, err := runTestCLI(t, other, "status")
		if err == nil {
			break
		}
		lastStatus = stderr
		if time.Now().After(deadline) {
			body, _ := os.ReadFile(logPath)
			t.Fatalf("the daemon never answered: %s\ndaemon log: %s", lastStatus, body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if stdout, stderr, err := runTestCLI(t, other, "drain", "--for", "1h"); err != nil {
		t.Fatalf("drain: %v %s %s", err, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(location.State, "drain.json")); err != nil {
		t.Fatalf("the drain did not land in the recorded state directory %s: %v", location.State, err)
	}
	if _, err := os.Stat(filepath.Join(home, "xdg-second")); err == nil {
		t.Fatal("the CLI created state under its own XDG_STATE_HOME")
	}
	// A CLI that sees the same drain from yet another environment.
	if stdout, stderr, err := runTestCLI(t, other, "undrain", "--force"); err != nil {
		t.Fatalf("undrain: %v %s %s", err, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(location.State, "drain.json")); !os.IsNotExist(err) {
		t.Fatalf("undrain did not clear the recorded drain: %v", err)
	}
	socket := filepath.Join(paths.SocketDirectory(location.State), "queue.sock")
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("the daemon socket is not at the shared location: %v", err)
	}
	if runtime.GOOS == "linux" && socket != filepath.Join(runtimeRoot, strconv.Itoa(os.Getuid()), "agent-heavy", "queue.sock") {
		t.Fatalf("the Linux socket is not in the per-user runtime directory: %s", socket)
	}
	// A process pointed at another state directory is another queue: it neither
	// reaches this daemon nor shares its socket.
	elsewhere := append(slices.Clone(other), "AGENT_HEAVY_STATE="+filepath.Join(home, "elsewhere"))
	if _, stderr, err := runTestCLI(t, elsewhere, "status"); err == nil || !strings.Contains(stderr, "daemon unavailable") {
		t.Fatalf("AGENT_HEAVY_STATE elsewhere reached the recorded daemon: %v %s", err, stderr)
	}
}

// TestCommandsFailClosedWithoutARecord runs real commands on Linux with a
// record that does not exist: only the exempt commands run.
func TestCommandsFailClosedWithoutARecord(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the paths record exists on Linux only; macOS keeps fixed paths")
	}
	home := t.TempDir()
	environment := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_STATE_HOME=" + filepath.Join(home, "xdg"), "AGENT_HEAVY_TEST_REQUIRE_RECORD=1"}
	for _, args := range [][]string{{"status"}, {"drain"}, {"run", "--", "true"}, {"daemon"}} {
		_, stderr, err := runTestCLI(t, environment, args...)
		if err == nil || !strings.Contains(stderr, "open Agent Queue") {
			t.Errorf("%v ran without a record: %v %q", args, err, stderr)
		}
	}
	// Fail-closed commands never fall back to the XDG variables.
	if _, err := os.Stat(filepath.Join(home, "xdg")); err == nil {
		t.Error("a command created the XDG state directory without a record")
	}
	for _, args := range [][]string{{"--help"}, {"version", "--help"}, {"version"}} {
		if _, stderr, err := runTestCLI(t, environment, args...); err != nil {
			t.Errorf("%v failed without a record: %v %q", args, err, stderr)
		}
	}
}

// An existing but unsafe record is an error for version, not "not set up yet".
func TestVersionReportsAnUnsafeRecord(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the paths record exists on Linux only; macOS keeps fixed paths")
	}
	home := t.TempDir()
	record := filepath.Join(home, ".local/state/agent-heavy/paths.json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(record, 0o644); err != nil {
		t.Fatal(err)
	}
	environment := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "AGENT_HEAVY_TEST_REQUIRE_RECORD=1"}
	if _, stderr, err := runTestCLI(t, environment, "version"); err == nil || !strings.Contains(stderr, "open Agent Queue") {
		t.Fatalf("version accepted an unsafe record: %v %q", err, stderr)
	}
}
