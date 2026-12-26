//go:build unix

package backend

import (
	"os"
	"regexp"
	"testing"
)

// The Linux app writes its login entry only when it runs from the directory the packages install it in, and Go's install
// chain accepts the app from nowhere else (installLinuxPackageBin). The Rust constant repeats that directory, so the two are
// kept in step here (ADR 0016, "Autostart and helpers").
func TestLinuxAutostartInstallDirIsGos(t *testing.T) {
	raw, err := os.ReadFile("../../linux/src/autostart.rs")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?m)^pub const INSTALL_DIR: &str = "([^"]+)";`).FindSubmatch(raw)
	if match == nil {
		t.Fatal("linux/src/autostart.rs names no INSTALL_DIR")
	}
	if string(match[1]) != installLinuxPackageBin {
		t.Fatalf("the login entry is written for an app in %s, Go's install chain accepts %s", match[1], installLinuxPackageBin)
	}
}
