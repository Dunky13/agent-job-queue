//go:build (!darwin || !cgo) && !linux && !windows

package backend

import "fmt"

func newPlatformResourceBackend(string) (ResourceBackend, error) {
	return nil, fmt.Errorf("macOS resource APIs are unavailable; resource monitoring requires macOS with native API support")
}

func processFootprint(int) (int64, bool) { return 0, false }

func processPath(int) string { return "" }

func responsiblePID(int) int { return 0 }

func processApp(int) string { return "" }
