package backend

import (
	"os"
	"strings"
	"testing"
)

// testCleanups run after every test, for files shared by the whole test process.
var testCleanups []func()

// TestMain makes the test binary the agent-heavy program and the commands queued jobs run. Private queue
// fixtures execute this binary as their controller, which exercises the real CLI and worker implementation
// without a nested build. Each platform adds its own fixture commands (see fixtureCommand).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if strings.HasPrefix(os.Args[1], reexecFlag) {
			os.Exit(Main(os.Args[1:]))
		}
		if code, handled := fixtureCommand(os.Args[1:]); handled {
			os.Exit(code)
		}
		switch os.Args[1] {
		case "daemon", "supervise", "update-gate", "pause", "resume", "drain", "undrain", "idle", "update-restart", "execute-attempt", "execute", "cleanup", "run", "status", "wait", "cancel", "limit", "next", "last", "move", "priority", "start", "scheduler", "scheduling", "settings", "profiles", "agents", "updates", "version", "install", "setup", "ctrl-break":
			os.Exit(Main(os.Args[1:]))
		}
	}
	prepareTestProcess()
	code := m.Run()
	for _, cleanup := range testCleanups {
		cleanup()
	}
	os.Exit(code)
}
