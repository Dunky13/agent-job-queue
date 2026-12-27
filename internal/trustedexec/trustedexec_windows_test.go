//go:build windows

package trustedexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Nothing is run through this package on Windows: not a Unix tool path, not a folder a user can write to, and not even a
// program in the system directory, because a name cannot show a location to be trustworthy.
func TestWindowsRefusesEveryPath(t *testing.T) {
	system := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	for _, path := range []string{`/bin/launchctl`, `\bin\launchctl`, `/usr/bin/git`, `C:\bin\launchctl.exe`, `launchctl`, `..\cmd.exe`, `C:cmd.exe`, system, "C:\\W\u0130NDOWS\\System32\\cmd.exe", filepath.Join(os.TempDir(), "tool.exe")} {
		if err := Check(path); !errors.Is(err, ErrRefused) {
			t.Fatalf("%q answered %v", path, err)
		}
		cmd := CommandContext(context.Background(), path)
		if cmd.Err == nil {
			t.Fatalf("a command for %q would have started", path)
		}
		if err := cmd.Run(); !errors.Is(err, ErrRefused) {
			t.Fatalf("%q answered %v", path, err)
		}
	}
}
