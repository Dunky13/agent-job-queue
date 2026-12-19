//go:build unix

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// fixtureCommand runs the fixture commands the Unix install tests start this binary as.
func fixtureCommand(args []string) (int, bool) {
	switch args[0] {
	case fixtureSupervisingApp:
		return fixtureSuperviseHelpers(args[1]), true
	case "serve":
		// A supervised phone service stand-in: supervise runs it with its scrubbed environment, which keeps HOME.
		return fixtureHoldPhoneService(filepath.Join(os.Getenv("HOME"), ".local/state/agent-heavy/remote")), true
	case fixturePhoneService:
		return fixtureHoldPhoneService(args[1]), true
	}
	return 0, false
}

func prepareTestProcess() {
	syscall.Umask(0o077)
	// A race-built binary that exits zero sleeps a second first, so goroutines
	// still running can hit a race. Every fixture daemon, client and worker is
	// such a child, so that wait dominated the real-daemon tests. Races already
	// found still print and exit 66; this process reads GORACE only at start.
	if err := os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")); err != nil {
		panic(err)
	}
}

// testShell is the POSIX shell the fixtures run their scripts with.
const testShell = "/bin/sh"

// shortTempRoot is the root of private fixture directories, short enough for a socket path.
func shortTempRoot() string { return "/tmp" }

// ownTestProcess starts a fixture process in a process group of its own.
func ownTestProcess(cmd *exec.Cmd) { ownProcessGroup(cmd) }

// The tools fixtures run as queued commands.
const (
	testTrue  = "/usr/bin/true"
	testSleep = "/bin/sleep"
	testEnv   = "/usr/bin/env"
	testHead  = "/usr/bin/head"
)

// testProcessState is the ps state of a process: empty when it is gone, Z when it is a zombie.
func testProcessState(pid int) string {
	out, _ := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

// fixtureLifeline is how a daemon started by a fixture is asked to stop where a signal cannot: nil on Unix.
type fixtureLifeline interface{ Close() }

// startFixtureDaemon starts a fixture's daemon. A Unix daemon needs nothing else.
func startFixtureDaemon(cmd *exec.Cmd) (fixtureLifeline, error) { return nil, cmd.Start() }

// stopFixtureDaemon asks the daemon to shut down in order, as an app that quits does.
func stopFixtureDaemon(f *daemonFixture) error { return f.daemon.Process.Signal(syscall.SIGTERM) }

// testPath is the PATH a fixture's commands get: the system's tools after the test's own.
func testPath(path string) string { return path + ":" + ToolPath }

// diagnosticListing is the process table a failed test reports.
func diagnosticListing() (string, error) {
	out, err := exec.Command("/bin/ps", "-axo", "pid,ppid,pgid,stat,etime,command").CombinedOutput()
	return string(out), err
}

// requestGoroutineDump asks a process to print its goroutines, so a stuck state shows in its log.
func requestGoroutineDump(cmd *exec.Cmd) { _ = cmd.Process.Signal(syscall.SIGQUIT) }

// testChmod gives a path the mode, to make a safe file unsafe or an unsafe one safe.
func testChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// setTestMode is os.Chmod for fixtures: it gives a path a POSIX mode.
func setTestMode(path string, mode os.FileMode) error { return os.Chmod(path, mode) }

// directExitCases are the commands a direct run forwards the exit status of.
func directExitCases() []struct {
	argv []string
	code int
} {
	return []struct {
		argv []string
		code int
	}{{[]string{testShell, "-c", "kill -9 $$"}, 137}, {[]string{"/nonexistent/tool"}, 127}, {[]string{"/etc/hosts"}, 126}}
}

// shellPath is how the fixture shell prints a path.
func shellPath(path string) string { return path }
