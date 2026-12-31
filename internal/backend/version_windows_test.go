//go:build windows

package backend

import (
	"strings"
	"testing"
)

// `agent-heavy version` read service metadata that Windows has no reader for and failed with "service metadata reads are not
// supported on windows yet". It answers from the linked build now, with a profile that holds no installation record.
func TestVersionAnswersOnWindows(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	for _, args := range [][]string{{"version"}, {"version", "--json"}} {
		if code := VersionMain(args); code != 0 {
			t.Fatalf("agent-heavy %s exited %d", strings.Join(args, " "), code)
		}
	}
}
