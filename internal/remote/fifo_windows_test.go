//go:build windows

package remote

import "testing"

func makeFIFO(t *testing.T, path string) {
	t.Helper()
	t.Skip("FIFOs are not available on windows")
}
