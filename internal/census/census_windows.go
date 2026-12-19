//go:build windows

package census

import "os"

// A Windows process leads only itself in the census; a worker's real group is its Job Object.
func processGroup() int { return os.Getpid() }
