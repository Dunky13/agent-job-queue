package backend

import (
	"bytes"
	"os"
	"testing"
)

func settingsOutput(t *testing.T, g *Gate, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if e := SettingsMain(g, args, &out); e != nil {
		t.Fatalf("settings %v: %v", args, e)
	}
	return out.String()
}

func TestSettingsRejectOutOfRangeUnknownAndMalformedInput(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	for _, args := range [][]string{
		{"set", "headroom.memory", "4"}, {"set", "headroom.memory", "51"}, {"set", "headroom.cpu", "0"},
		{"set", "headroom.cpu", "ten"}, {"set", "headroom.cpu", "10.5"}, {"set", "headroom.disk", "10"},
		{"set", "headroom.cpu"}, {"get", "headroom.disk"}, {}, {"reset"},
	} {
		if e := SettingsMain(g, args, &bytes.Buffer{}); e == nil {
			t.Errorf("settings %v was accepted", args)
		}
	}
	if _, e := os.Stat(resourceSettingsPath(g)); !os.IsNotExist(e) {
		t.Fatal("a refused change wrote the file")
	}
}

func TestSettingsFileIsStrict(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	for _, content := range []Object{
		{"headroom.memory": 10, "headroom.extra": 1}, {"headroom.memory": 3}, {"headroom.cpu": "10"}, {"headroom.cpu": 10.5}, {"headroom.memory": nil},
	} {
		if e := WritePrivate(resourceSettingsPath(g), content); e != nil {
			t.Fatal(e)
		}
		if _, e := LoadResourceSettings(g); e == nil {
			t.Errorf("accepted %v", content)
		}
		if e := SettingsMain(g, []string{"get"}, &bytes.Buffer{}); e == nil {
			t.Errorf("get accepted %v", content)
		}
	}
	// A missing key means the default.
	if e := WritePrivate(resourceSettingsPath(g), Object{"headroom.cpu": 20}); e != nil {
		t.Fatal(e)
	}
	loaded, e := LoadResourceSettings(g)
	if e != nil || loaded.CPUHeadroom != 20 || loaded.MemoryHeadroom != headroomDefault {
		t.Fatalf("%v %v", loaded, e)
	}
}
