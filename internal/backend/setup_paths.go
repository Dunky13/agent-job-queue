package backend

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

// SetupMain is the first-setup step that fixes where Agent Queue keeps its
// files (ADR 0016). It is the only command that writes the paths record, and
// one of the few that run without one. A record that exists is kept unchanged.
func SetupMain(args []string) int {
	if len(args) > 0 && args[0] == "next" {
		return setupNext(args)
	}
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "agent-heavy: usage: agent-heavy setup")
		return exitUsage
	}
	location, err := paths.EnsureRecord()
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	state, err := paths.StateOr(location.State)
	if err == nil {
		err = setupGuard(state)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-heavy:", err)
		return 125
	}
	fmt.Printf("State: %s\nData: %s\nConfig: %s\n", location.State, location.Data, filepath.Join(location.Config, "pueue.yml"))
	return 0
}
