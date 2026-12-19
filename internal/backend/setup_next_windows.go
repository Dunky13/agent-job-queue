//go:build windows

package backend

import (
	"fmt"
	"os"
)

// setupNext on Windows is not available yet: the installer and the app's first run (ADR 0015) decide, and
// saying "none" would tell a shell that setup is complete. A bad command line is a usage error (2) as elsewhere;
// the right one fails (125), so no shell can mistake it for an answer.
func setupNext(args []string) int {
	if len(args) != 2 || args[0] != "next" || args[1] != "--json" {
		fmt.Fprintln(os.Stderr, "agent-heavy: Usage: agent-heavy setup next --json")
		return exitUsage
	}
	fmt.Fprintln(os.Stderr, "agent-heavy: setup next is not available on Windows yet")
	return 125
}
