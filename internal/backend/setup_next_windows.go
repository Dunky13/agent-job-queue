//go:build windows

package backend

import "fmt"

// setupNext on Windows is decided by the installer and the app's own first run (ADR 0015); the Windows
// work package that owns them adds the decision here.
func setupNext(args []string) int {
	fmt.Println(`{"schemaVersion":1,"action":"none"}`)
	return 0
}
