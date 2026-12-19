//go:build windows

package backend

import (
	"fmt"
	"os"
)

// setupNext on Windows is not available yet: the installer and the app's first run (ADR 0015) decide, and
// saying "none" would tell a shell that setup is complete. It fails instead, so no shell can mistake it.
func setupNext(args []string) int {
	fmt.Fprintln(os.Stderr, "agent-heavy: setup next is not available on Windows yet")
	return 125
}
