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
	probe.platform = hogPlatformFor("linux")
	return probe
}

func TestLinuxHogCategoriesMatchWholePaths(t *testing.T) {
	const containers, emulators = "Containers and VMs", "Simulators and emulators"
	for command, want := range map[string][2]string{
		// A root service shows only argv[0], so the bare name matches as well as the path.
		"dockerd":                                    {"containers", containers},
		"/usr/bin/dockerd":                           {"containers", containers},
		"/usr/bin/containerd-shim-runc-v2":           {"containers", containers},
		"/usr/bin/podman":                            {"containers", containers},
		"/usr/bin/qemu-system-x86_64":                {"containers", containers},
		"/usr/sbin/libvirtd":                         {"containers", containers},
		"/opt/docker-desktop/bin/com.docker.backend": {"containers", containers},
		"/opt/user/Android/Sdk/emulator/qemu/linux-x86_64/qemu-system-x86_64": {"simulators", emulators},
		"/opt/user/Android/Sdk/emulator/emulator":                             {"simulators", emulators},
		// A browser or an editor is named by the program that matched.
		"/usr/lib/firefox/firefox":                                          {"browsers", "Firefox"},
		"/usr/lib64/firefox/plugin-container":                               {"browsers", "Firefox"},
		"/snap/firefox/4793/usr/lib/firefox/firefox":                        {"browsers", "Firefox"},
		"/opt/google/chrome/chrome":                                         {"browsers", "Google Chrome"},
		"/app/extra/chrome":                                                 {"browsers", "Google Chrome"},
		"/app/extra/msedge":                                                 {"browsers", "Microsoft Edge"},
		"/usr/lib/chromium/chromium":                                        {"browsers", "Chromium"},
		"/opt/brave.com/brave/brave":                                        {"browsers", "Brave"},
		"/usr/share/code/code":                                              {"ides", "Visual Studio Code"},
		"/app/extra/vscode/code":                                            {"ides", "Visual Studio Code"},
		"/opt/idea-IC-241.14494.240/jbr/bin/java":                           {"ides", "IntelliJ IDEA"},
		"/opt/user/.local/share/JetBrains/Toolbox/apps/goland/jbr/bin/java": {"ides", "GoLand"},
		"/opt/user/.local/share/JetBrains/Toolbox/apps/other/jbr/bin/java":  {"ides", "JetBrains IDE"},
		"/opt/android-studio/jbr/bin/java":                                  {"ides", "Android Studio"},
		"/opt/user/.local/bin/codex":                                        {"agents", "Agent sessions"},
		"/usr/bin/rhythmbox":                                                {"other", "kernel-name"},
		// The basename alone never decides a category, and the Mac's bundles are no category here (an app bundle still names itself).
		"/opt/user/notdockerd":                             {"other", "kernel-name"},
		"/Applications/Firefox.app/Contents/MacOS/firefox": {"other", "Firefox"},
		"/opt/user/projects/firefox-notes/serve":           {"other", "kernel-name"},
		// A program's install directory counts, and its basename or a folder that shares its name does not.
		"/usr/bin/epiphany":            {"browsers", "Epiphany"},
		"/usr/local/bin/epiphany":      {"other", "kernel-name"},
		"/usr/bin/gnome-builder":       {"ides", "GNOME Builder"},
		"/usr/local/bin/gnome-builder": {"other", "kernel-name"},
		"/opt/Cursor/cursor":           {"ides", "Cursor"},
		"/opt/vivaldi/vivaldi-bin":     {"browsers", "Vivaldi"},
		"/opt/rider/bin/rider":         {"ides", "Rider"},
		"/var/lib/builder/.local/share/JetBrains/Toolbox/apps/Rider/ch-0/241.1/bin/rider": {"ides", "Rider"},
		"/work/code/cursor/serve":      {"other", "kernel-name"},
		"/work/code/rider-notes/serve": {"other", "kernel-name"},
		"/srv/src/brave/tool":          {"other", "kernel-name"},
		"/work/proj/clion/bin/tool":    {"other", "kernel-name"},
		"/work/dev/vivaldi/run":        {"other", "kernel-name"},
		"/srv/src/chromium/out/tool":   {"other", "kernel-name"},
		"/srv/src/firefox/mach":        {"other", "kernel-name"},
		// Only a JetBrains IDEA install is IntelliJ IDEA.
		"/opt/user/idea-notes/serve": {"other", "kernel-name"},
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

// A matched hog is named by the program that matched, not by the systemd unit it inherited from whatever started it; an
// unmatched one is named by that unit, as before; an agent session stays one group whatever terminal started it.
func TestLinuxHogsAreNamedByWhatTheyAre(t *testing.T) {
	processes := []census.AppProcess{
		{PID: 10, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/usr/lib/firefox/firefox", Name: "firefox"},
		{PID: 11, PPID: 10, UID: 501, RSSBytes: 1 * GiB, Command: "/usr/lib/firefox/plugin-container", Name: "plugin-container"},
		{PID: 20, PPID: 1, UID: 501, RSSBytes: 3 * GiB, Command: "/usr/bin/rhythmbox", Name: "rhythmbox"},
		{PID: 30, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/opt/user/.local/bin/claude", Name: "claude"},
		// podman started from a terminal, and an emulator from the editor's terminal: the unit is the launcher's.
		{PID: 40, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/usr/bin/podman", Name: "podman"},
		{PID: 50, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/usr/bin/qemu-system-x86_64", Name: "qemu-system-x86_64"},
		{PID: 60, PPID: 1, UID: 501, RSSBytes: 2 * GiB, Command: "/usr/share/code/code", Name: "code"},
	}
	apps := map[int]string{10: "firefox", 11: "firefox", 20: "rhythmbox", 30: "org.gnome.Terminal", 40: "org.kde.konsole", 50: "code", 60: "org.kde.konsole"}
	hogs := hogsByName(groupHogs(processes, builtinAgentPatterns(), nil, float64(16*GiB), 501, linuxProbe(processes, apps)))
	for key, count := range map[string]int{
		"browsers:Firefox": 2, "other:rhythmbox": 1, "agents:Agent sessions": 1,
		"containers:Containers and VMs": 2, "ides:Visual Studio Code": 1,
	} {
		if hog, ok := hogs[key]; !ok || hog.Processes != count {
			t.Errorf("%s: %+v in %+v", key, hog, hogs)
		}
	}
	for name := range hogs {
		if strings.Contains(name, "konsole") || strings.Contains(name, "Terminal") {
			t.Errorf("a hog is named by its launcher: %s", name)
		}
	}
}

// Each platform's matching travels with its probe, so a test on any machine gets the platform it asks for: Windows folds case
// and adds its image paths to the Mac's table, and the Mac's table alone knows no Linux path.
func TestMatchingBelongsToTheProbeNotTheMachine(t *testing.T) {
	check := func(goos, command, want string) {
		t.Helper()
		processes := []census.AppProcess{{PID: 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "x"}}
		hogs := groupOn(goos, processes, nil, 16*GiB)
		got := ""
		if len(hogs) == 1 {
			got = hogs[0].Category
		}
		if got != want {
			t.Errorf("%s on %s: %q, want %q", command, goos, got, want)
		}
	}
	check("windows", "C:/Program Files/Google/Chrome/Application/chrome", "browsers")
	check("windows", "c:/program files/microsoft vs code/code", "ides")
	check("darwin", "C:/Program Files/Google/Chrome/Application/chrome", "other")
	check("linux", "C:/Program Files/Google/Chrome/Application/chrome", "other")
	check("darwin", "/usr/lib/firefox/firefox", "other")
	check("linux", "/usr/lib/firefox/firefox", "browsers")
	check("darwin", "/Applications/Safari.app/Contents/MacOS/Safari", "browsers")
	check("windows", "/Applications/Safari.app/Contents/MacOS/Safari", "browsers")
	check("linux", "/Applications/Safari.app/Contents/MacOS/Safari", "other")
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
	if hogPlatformFor("linux").categories[0].id != linuxHogCategories[0].id || hogPlatformFor("darwin").categories != nil || hogPlatformFor("windows").categories != nil {
		t.Fatal("a platform has the wrong hog table")
	}
	if !hogPlatformFor("windows").foldCase || hogPlatformFor("linux").foldCase || hogPlatformFor("darwin").foldCase {
		t.Fatal("only Windows folds case")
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
