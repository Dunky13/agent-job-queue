package trustedexec

import (
	"context"
	"runtime"
	"testing"
)

// On Unix every path is accepted, as before.
func TestUnixPathsAreAccepted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses these paths; see the Windows test")
	}
	for _, path := range []string{"/bin/ps", "/usr/bin/git", "/bin/launchctl"} {
		if err := Check(path); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if cmd := CommandContext(context.Background(), path); cmd.Err != nil {
			t.Fatalf("%s: %v", path, cmd.Err)
		}
	}
}
