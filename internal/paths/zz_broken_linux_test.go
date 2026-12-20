//go:build linux

package paths

import "testing"

func TestLinuxDeliberatelyBroken(t *testing.T) { t.Fatal("deliberately broken: fails on Linux only") }
