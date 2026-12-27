//go:build windows

package trustedexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The Unix tools the controllers name have no Windows meaning, and a rooted path is what a planted C:\bin would answer.
func TestWindowsRefusesUnixToolPathsAndFolderWritableByUsers(t *testing.T) {
	for _, path := range []string{`/bin/launchctl`, `\bin\launchctl`, `/usr/bin/git`, `C:\bin\launchctl.exe`, `C:\usr\bin\git.exe`, `launchctl`, `..\cmd.exe`, `C:cmd.exe`} {
		if err := Check(path); err == nil {
			t.Fatalf("%q was accepted", path)
		}
		cmd := CommandContext(context.Background(), path)
		if cmd.Err == nil {
			t.Fatalf("a command for %q would have started", path)
		}
		if err := cmd.Run(); !errors.Is(err, ErrRefused) {
			t.Fatalf("%q answered %v", path, err)
		}
	}
	if err := Check(filepath.Join(os.TempDir(), "tool.exe")); err == nil {
		t.Fatal("a program in the temporary folder was accepted")
	}
}

func TestWindowsAcceptsAProgramInTheWindowsDirectory(t *testing.T) {
	system := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	if err := Check(system); err != nil {
		t.Fatal(err)
	}
	cmd := CommandContext(context.Background(), system, "/c", "exit", "0")
	if cmd.Err != nil {
		t.Fatal(cmd.Err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
