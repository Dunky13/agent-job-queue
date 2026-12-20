//go:build windows

package paths

import "testing"

func TestWindowsDeliberatelyBroken(t *testing.T) { t.Fatal("deliberately broken: fails on Windows only") }
