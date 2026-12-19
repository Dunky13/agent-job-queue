//go:build unix

package backend

import (
	"os"
	"strings"
	"testing"
)

func TestSettingsDefaultsGetAndSetRoundTrip(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	if got := settingsOutput(t, g, "get"); got != `{"headroom.cpu":10,"headroom.memory":10,"headroomRange":{"cpuError":"CPU headroom is a whole percent from 5 to 50.","max":50,"memoryError":"Memory headroom is a whole percent from 5 to 50.","min":5,"text":"From 5 to 50 percent."}}`+"\n" {
		t.Fatalf("defaults: %q", got)
	}
	if got := settingsOutput(t, g, "set", "headroom.memory", "25"); !strings.Contains(got, "headroom.memory 25 saved") {
		t.Fatalf("set: %q", got)
	}
	settingsOutput(t, g, "set", "headroom.cpu", "5")
	if got := settingsOutput(t, g, "get"); got != `{"headroom.cpu":5,"headroom.memory":25,"headroomRange":{"cpuError":"CPU headroom is a whole percent from 5 to 50.","max":50,"memoryError":"Memory headroom is a whole percent from 5 to 50.","min":5,"text":"From 5 to 50 percent."}}`+"\n" {
		t.Fatalf("saved: %q", got)
	}
	saved, e := LoadResourceSettings(g)
	if e != nil || saved.MemoryHeadroom != 25 || saved.CPUHeadroom != 5 {
		t.Fatalf("%v %v", saved, e)
	}
	// The change reaches the next decision: 25 percent of 16 GiB is the reserve.
	host := fixtureResourceHost()
	if reserve := headroomReserve(host, saved); reserve != float64(4*GiB) {
		t.Fatalf("reserve %v", reserve)
	}
	if budget := headroomCPUBudget(host, saved); budget != 7.6 {
		t.Fatalf("budget %v", budget)
	}
	info, e := os.Stat(resourceSettingsPath(g))
	if e != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file must be private: %v %v", info, e)
	}
}
