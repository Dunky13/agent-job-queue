//go:build unix

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
