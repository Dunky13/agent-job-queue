package backend

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// linuxProbe answers as a Linux kernel does: an absolute command is the executable path, and apps maps a process to its
// systemd app unit's name.
func linuxProbe(processes []census.AppProcess, apps map[int]string) processProbe {
	probe := fakeProbe(processes, nil)
	probe.app = func(pid int) string { return apps[pid] }
	probe.categories = linuxHogCategories
	return probe
}

func TestLinuxHogCategoriesMatchWholePaths(t *testing.T) {
	for command, want := range map[string][2]string{
		// A root service shows only argv[0], so the bare name matches as well as the path.
		"dockerd":                                    {"containers", "Containers and VMs"},
		"/usr/bin/dockerd":                           {"containers", "Containers and VMs"},
		"/usr/bin/containerd-shim-runc-v2":           {"containers", "Containers and VMs"},
		"/usr/bin/podman":                            {"containers", "Containers and VMs"},
		"/usr/bin/qemu-system-x86_64":                {"containers", "Containers and VMs"},
		"/usr/sbin/libvirtd":                         {"containers", "Containers and VMs"},
		"/opt/docker-desktop/bin/com.docker.backend": {"containers", "Containers and VMs"},
		"/opt/user/Android/Sdk/emulator/qemu/linux-x86_64/qemu-system-x86_64": {"simulators", "Simulators and emulators"},
		"/opt/user/Android/Sdk/emulator/emulator":                             {"simulators", "Simulators and emulators"},
		"/usr/lib/firefox/firefox":                                            {"browsers", "Browsers"},
		"/usr/lib64/firefox/plugin-container":                                 {"browsers", "Browsers"},
		"/opt/google/chrome/chrome":                                           {"browsers", "Browsers"},
		"/usr/lib/chromium/chromium":                                          {"browsers", "Browsers"},
		"/opt/brave.com/brave/brave":                                          {"browsers", "Browsers"},
		"/snap/firefox/4793/usr/lib/firefox/firefox":                          {"browsers", "Browsers"},
		"/usr/share/code/code":                                                {"ides", "IDEs"},
		"/opt/user/.local/share/JetBrains/Toolbox/apps/goland/jbr/bin/java":   {"ides", "IDEs"},
		"/opt/android-studio/jbr/bin/java":                                    {"ides", "IDEs"},
		"/opt/user/.local/bin/codex":                                          {"agents", "Agent sessions"},
		"/usr/bin/rhythmbox":                                                  {"other", "kernel-name"},
		// The basename alone never decides a category, and the Mac's bundles are no category here (an app bundle still names itself).
		"/opt/user/notdockerd":                             {"other", "kernel-name"},
		"/Applications/Firefox.app/Contents/MacOS/firefox": {"other", "Firefox"},
		"/opt/user/projects/firefox-notes/serve":           {"other", "kernel-name"},
	} {
		processes := []census.AppProcess{{PID: 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "kernel-name"}}
		hogs := groupHogs(processes, builtinAgentPatterns(), nil, float64(16*GiB), 501, linuxProbe(processes, nil))
		if len(hogs) != 1 || hogs[0].Category != want[0] || hogs[0].Name != want[1] {
			t.Errorf("%s: %+v, want %v", command, hogs, want)
		}
		if len(hogs) == 1 && (hogs[0].Suggestion == "") != (want[0] == "other") {
			t.Errorf("%s: suggestion %q", command, hogs[0].Suggestion)
		}
	}
}

// An app the table names is listed under its systemd app unit's name, as an unknown one is; an agent session stays one
// group whatever terminal started it.
func TestLinuxHogsAreNamedByTheirAppUnit(t *testing.T) {
	processes := []census.AppProcess{
		{PID: 10, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/usr/lib/firefox/firefox", Name: "firefox"},
		{PID: 11, PPID: 10, UID: 501, RSSBytes: 1 * GiB, Command: "/usr/lib/firefox/plugin-container", Name: "plugin-container"},
		{PID: 20, PPID: 1, UID: 501, RSSBytes: 3 * GiB, Command: "/usr/bin/rhythmbox", Name: "rhythmbox"},
		{PID: 30, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/opt/user/.local/bin/claude", Name: "claude"},
	}
	apps := map[int]string{10: "firefox", 11: "firefox", 20: "rhythmbox", 30: "org.gnome.Terminal"}
	hogs := hogsByName(groupHogs(processes, builtinAgentPatterns(), nil, float64(16*GiB), 501, linuxProbe(processes, apps)))
	for key, processes := range map[string]int{"browsers:firefox": 2, "other:rhythmbox": 1, "agents:Agent sessions": 1} {
		if hog, ok := hogs[key]; !ok || hog.Processes != processes {
			t.Errorf("%s: %+v in %+v", key, hog, hogs)
		}
	}
}

func TestLinuxHogWordsNameNoMacAndNoMacTool(t *testing.T) {
	seen := map[string]bool{}
	for _, category := range linuxHogCategories {
		seen[category.id] = true
		for _, word := range []string{"Mac", "macOS", "Docker Desktop", "xcrun", ".app", "Xcode"} {
			if strings.Contains(category.suggestion, word) || strings.Contains(category.label, word) {
				t.Errorf("%s says %q: %q", category.id, word, category.suggestion)
			}
		}
	}
	// The same categories as the Mac's table, so every shell's chip names exist on both.
	for _, category := range hogCategories {
		if !seen[category.id] {
			t.Errorf("the Linux table has no %s category", category.id)
		}
	}
	if len(linuxHogCategories) != len(hogCategories) {
		t.Errorf("the tables differ in size: %d and %d", len(linuxHogCategories), len(hogCategories))
	}
}

func TestEachPlatformUsesItsOwnTable(t *testing.T) {
	if hogCategoriesFor("linux")[0].id != linuxHogCategories[0].id || hogCategoriesFor("darwin")[0].id != hogCategories[0].id || hogCategoriesFor("windows")[0].id != hogCategories[0].id {
		t.Fatal("a platform has the wrong hog table")
	}
}

func TestPlatformWordsKeepTheMacOnTheMacAndSayComputerElsewhere(t *testing.T) {
	const text = "This Mac's memory is short, so the Mac is swapping. The Mac pauses; this Mac waits."
	if got := platformWords("darwin", text); got != text {
		t.Errorf("macOS changed: %q", got)
	}
	want := "This computer's memory is short, so the computer is swapping. The computer pauses; this computer waits."
	for _, goos := range []string{"linux", "windows"} {
		if got := platformWords(goos, text); got != want {
			t.Errorf("%s: %q", goos, got)
		}
	}
	// The shared copy lists the same pairs, for the shells that format the Mac's static copy.
	raw, err := os.ReadFile("../../native/tests/fixtures/ui-copy.json")
	if err != nil {
		t.Fatal(err)
	}
	var copy struct {
		PlatformWords [][2]string `json:"platformWords"`
	}
	if err := json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	if len(copy.PlatformWords) != len(platformWordPairs) {
		t.Fatalf("ui-copy.json has %d pairs, the backend %d", len(copy.PlatformWords), len(platformWordPairs))
	}
	for i, pair := range platformWordPairs {
		if copy.PlatformWords[i] != pair {
			t.Errorf("pair %d: %v, want %v", i, copy.PlatformWords[i], pair)
		}
	}
	if got := brakeReasonSwapping; strings.Contains(got, "Mac") != (runtime.GOOS == "darwin") {
		t.Errorf("the swap brake's reason on %s: %q", runtime.GOOS, got)
	}
}
