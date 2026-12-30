package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func builtinAgentPatterns() []string {
	var patterns []string
	for _, runner := range integrationBuiltinRunners {
		patterns = append(patterns, runner.ProcessPatterns...)
	}
	return patterns
}

// fakeProbe answers like the kernel would for these processes: an absolute
// command is the executable path, and responsible names each helper's app.
func fakeProbe(processes []census.AppProcess, responsible map[int]int) processProbe {
	return processProbe{
		footprint: func(int) (int64, bool) { return 0, false },
		path: func(pid int) string {
			for _, process := range processes {
				if process.PID == pid && strings.HasPrefix(process.Command, "/") {
					return process.Command
				}
			}
			return ""
		},
		responsible: func(pid int) int { return responsible[pid] },
		app:         func(int) string { return "" },
	}
}

// groupOn groups processes with one platform's matching, whatever machine the test runs on.
func groupOn(goos string, processes []census.AppProcess, queueGroups map[int]bool, totalMemory int) []wire.Hog {
	probe := fakeProbe(processes, nil)
	probe.platform = hogPlatformFor(goos)
	return groupHogs(processes, builtinAgentPatterns(), queueGroups, float64(totalMemory), 501, probe)
}

func groupFake(processes []census.AppProcess, queueGroups map[int]bool, totalMemory int) []wire.Hog {
	return groupHogs(processes, builtinAgentPatterns(), queueGroups, float64(totalMemory), 501, fakeProbe(processes, nil))
}

func hogsByName(hogs []wire.Hog) map[string]wire.Hog {
	named := map[string]wire.Hog{}
	for _, hog := range hogs {
		named[hog.Category+":"+hog.Name] = hog
	}
	return named
}

func TestHogCategoriesMatchWholePaths(t *testing.T) {
	for command, want := range map[string][2]string{
		"/Applications/Docker.app/Contents/MacOS/com.docker.backend": {"containers", "Docker"},
		"/Applications/OrbStack.app/Contents/MacOS/OrbStack":         {"containers", "OrbStack"},
		"/opt/homebrew/bin/limactl":                                  {"containers", "Containers and VMs"},
		"/opt/homebrew/bin/colima":                                   {"containers", "Containers and VMs"},
		"/System/Library/Frameworks/Virtualization.framework/Versions/A/XPCServices/com.apple.Virtualization.VirtualMachine.xpc/Contents/MacOS/com.apple.Virtualization.VirtualMachine": {"containers", "Containers and VMs"},
		"/Applications/UTM.app/Contents/MacOS/UTM":                                                       {"containers", "UTM"},
		"/Applications/Parallels Desktop.app/Contents/MacOS/prl_vm_app":                                  {"containers", "Parallels Desktop"},
		"/Applications/VMware Fusion.app/Contents/Library/vmware-vmx":                                    {"containers", "VMware Fusion"},
		"/Applications/Xcode.app/Contents/Developer/Applications/Simulator.app/Contents/MacOS/Simulator": {"simulators", "Simulators and emulators"},
		"/Library/Developer/CoreSimulator/Volumes/iOS/usr/libexec/backboardd":                            {"simulators", "Simulators and emulators"},
		"launchd_sim": {"simulators", "Simulators and emulators"},
		"/opt/user/Library/Android/sdk/emulator/emulator":                {"simulators", "Simulators and emulators"},
		"/opt/user/sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64": {"simulators", "Simulators and emulators"},
		"/opt/user/.local/share/claude/versions/2.1.345":                 {"agents", "Agent sessions"},
		"claude":                     {"agents", "Agent sessions"},
		"/opt/user/.local/bin/codex": {"agents", "Agent sessions"},
		"/opt/homebrew/lib/node_modules/@openai/codex/vendor/aarch64-apple-darwin/codex/codex":                {"agents", "Agent sessions"},
		"/Applications/Safari.app/Contents/MacOS/Safari":                                                      {"browsers", "Safari"},
		"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary":                          {"browsers", "Google Chrome Canary"},
		"/Applications/Firefox.app/Contents/MacOS/firefox":                                                    {"browsers", "Firefox"},
		"/Applications/Arc.app/Contents/MacOS/Arc":                                                            {"browsers", "Arc"},
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge":                                      {"browsers", "Microsoft Edge"},
		"/Applications/Xcode.app/Contents/MacOS/Xcode":                                                        {"ides", "Xcode"},
		"/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper.app/Contents/MacOS/Code Helper": {"ides", "Visual Studio Code"},
		"/Applications/Cursor.app/Contents/MacOS/Cursor":                                                      {"ides", "Cursor"},
		"/Applications/IntelliJ IDEA CE.app/Contents/MacOS/idea":                                              {"ides", "IntelliJ IDEA CE"},
		"/Applications/Music.app/Contents/MacOS/Music":                                                        {"other", "Music"},
		"/usr/local/bin/kernel-name":                                                                          {"other", "kernel-name"},
		// The basename alone never decides a category.
		"/opt/user/notclaude":                {"other", "kernel-name"},
		"/opt/user/code/codex/scripts/serve": {"other", "kernel-name"},
	} {
		hogs := groupFake([]census.AppProcess{{PID: 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "kernel-name"}}, nil, 16*GiB)
		if len(hogs) != 1 || hogs[0].Category != want[0] || hogs[0].Name != want[1] {
			t.Errorf("%s: %+v, want %v", command, hogs, want)
		}
		if len(hogs) == 1 && (hogs[0].Suggestion == "") != (want[0] == "other") {
			t.Errorf("%s: suggestion %q", command, hogs[0].Suggestion)
		}
	}
}

func TestHogThresholdsFootprintAndQueueJobs(t *testing.T) {
	processes := []census.AppProcess{
		{PID: 1, PGID: 1, UID: 501, RSSBytes: GiB / 2, Command: "claude"},
		{PID: 2, PGID: 2, UID: 501, RSSBytes: GiB / 2, Command: "claude"},
		{PID: 3, PGID: 3, UID: 501, RSSBytes: GiB / 4, Command: "/bin/small", Name: "small"},
		{PID: 4, PGID: 4, UID: 501, RSSBytes: 1024, CPUPercent: 120, Command: "/bin/busy", Name: "busy"},
		{PID: 5, PGID: 9, UID: 501, RSSBytes: 1024, Command: "/bin/go", Name: "go"},
		{PID: 6, PGID: 6, UID: 0, RSSBytes: 3 * GiB, Command: "/bin/root", Name: "root"},
		{PID: 7, PGID: 7, UID: 501, RSSBytes: 2048, Command: "/bin/footprint", Name: "footprint"},
	}
	var refined []int
	probe := fakeProbe(processes, nil)
	probe.footprint = func(pid int) (int64, bool) {
		refined = append(refined, pid)
		return 2 * GiB, pid == 7
	}
	hogs := groupHogs(processes, builtinAgentPatterns(), map[int]bool{9: true}, float64(64*GiB), 501, probe)
	got := []string{}
	for _, hog := range hogs {
		got = append(got, hog.Category+":"+hog.Name)
	}
	// The queue's own processes are never attributed to an app.
	queued := groupFake([]census.AppProcess{{PID: 1, PGID: 9, UID: 0, RSSBytes: 2 * GiB, Command: "claude"}}, map[int]bool{9: true}, 64*GiB)
	if len(queued) != 1 || queued[0].Name != "Queue jobs" || queued[0].Suggestion != "" {
		t.Fatalf("queue jobs: %+v", queued)
	}
	if want := "other:root other:footprint agents:Agent sessions other:busy"; strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
	if agents := hogs[2]; agents.Processes != 2 || agents.MemoryBytes != GiB || agents.Suggestion != "2 sessions use 1.0 GiB: close idle sessions." {
		t.Fatalf("agents: %+v", agents)
	}
	if hogs[3].CPUCores != 1.2 || len(refined) != 6 {
		t.Fatalf("cpu %v, refined %v", hogs[4].CPUCores, refined)
	}
	// Ten percent of a small Mac is below 1 GiB.
	small := groupFake(processes[:1], nil, 4*GiB)
	if len(small) != 1 || small[0].Suggestion != "1 session uses 0.5 GiB: close idle sessions." {
		t.Fatalf("small Mac: %+v", small)
	}
}

func TestAgentSessionsIncludeWhatTheyStarted(t *testing.T) {
	processes := []census.AppProcess{
		{PID: 10, PPID: 2, UID: 501, RSSBytes: GiB / 4, Command: "claude"},
		{PID: 11, PPID: 2, UID: 501, RSSBytes: GiB / 4, Command: "claude"},
		{PID: 12, PPID: 10, UID: 501, RSSBytes: GiB, Command: "npm exec some-server", Name: "node"},
		{PID: 13, PPID: 12, UID: 501, RSSBytes: GiB / 2, Command: "node", Name: "node"},
		{PID: 14, PPID: 10, UID: 501, RSSBytes: 2 * GiB, Command: "/Applications/Google Chrome.app/x"},
		{PID: 15, PPID: 10, PGID: 9, UID: 501, RSSBytes: 2 * GiB, Command: "go"},
		{PID: 16, PPID: 2, UID: 501, RSSBytes: GiB, Command: "node", Name: "node"},
		{PID: 17, PPID: 18, UID: 501, RSSBytes: GiB, Command: "loop", Name: "loop"},
		{PID: 18, PPID: 17, UID: 501, Command: "loop", Name: "loop"},
	}
	got := map[string]wire.Hog{}
	for _, hog := range groupFake(processes, map[int]bool{9: true}, 16*GiB) {
		got[hog.Name] = hog
	}
	agents := got["Agent sessions"]
	if agents.Processes != 4 || agents.MemoryBytes != 2*GiB || agents.Suggestion != "2 sessions use 2.0 GiB: close idle sessions." {
		t.Fatalf("agents: %+v", agents)
	}
	if got["Google Chrome"].Category != "browsers" || got["Queue jobs"].Processes != 1 || got["node"].Processes != 1 || got["loop"].Processes != 2 {
		t.Fatalf("others: %+v", got)
	}
}

func TestHogsPublishNoPathsOrArguments(t *testing.T) {
	// Each command is a title or argument list; path is what the kernel says.
	processes, paths := []census.AppProcess{}, map[int]string{}
	for i, process := range []struct{ command, path string }{
		{"/opt/secretuser/SecretProject/bin/server", "/opt/secretuser/SecretProject/bin/server"},
		{"npm exec @secret/project --token=SECRET", "/usr/local/bin/node"},
		{"/usr/local/bin/node --data=/opt/u/ClientX.app/x", "/usr/local/bin/node"},
		{"/usr/local/bin/node build/ClientX.app/Contents/x", "/usr/local/bin/node"},
		{"/usr/local/bin/node /opt/secretuser/Secret.app/main.js", "/usr/local/bin/node"},
		{"tool --data=/opt/secretuser/Docker.app/x", ""},
		{"/opt/secretuser/.local/share/claude/versions/9.9.9", "/opt/secretuser/.local/share/claude/versions/9.9.9"},
	} {
		processes = append(processes, census.AppProcess{PID: i + 1, UID: 501, RSSBytes: 2 * GiB, Command: process.command, Name: "node"})
		paths[i+1] = process.path
	}
	probe := fakeProbe(processes, nil)
	probe.path = func(pid int) string { return paths[pid] }
	hogs := groupHogs(processes, builtinAgentPatterns(), nil, float64(16*GiB), 501, probe)
	names := []string{}
	for _, hog := range hogs {
		names = append(names, hog.Name)
	}
	slices.Sort(names)
	// Nothing but kernel names and category labels may appear.
	if want := []string{"Agent sessions", "Containers and VMs", "node"}; !slices.Equal(names, want) {
		t.Fatalf("names %q, want %q", names, want)
	}
	body, err := json.Marshal(hogs)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"ClientX", "ecret", "data", "token", "main", "server", "Users", "/usr"} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("%q leaked: %s", leak, body)
		}
	}
}

func TestNestedAgentSessionsCountOnce(t *testing.T) {
	processes := []census.AppProcess{
		{PID: 10, PPID: 2, UID: 501, RSSBytes: GiB, Command: "/opt/user/.local/bin/claude"},
		{PID: 11, PPID: 10, UID: 501, RSSBytes: GiB, Command: "/opt/user/.local/share/claude/versions/2.1.345"},
		{PID: 12, PPID: 11, UID: 501, Command: "bash", Name: "bash"},
		{PID: 13, PPID: 12, UID: 501, RSSBytes: GiB, Command: "codex"},
	}
	agents := hogsByName(groupFake(processes, nil, 16*GiB))["agents:Agent sessions"]
	if agents.Processes != 4 || agents.Suggestion != "1 session uses 3.0 GiB: close idle sessions." {
		t.Fatalf("agents: %+v", agents)
	}
}

func TestXcodeToolchainIsNotTheIDE(t *testing.T) {
	tools := "/Applications/Xcode.app/Contents/Developer/"
	processes := []census.AppProcess{
		{PID: 10, PPID: 2, UID: 501, RSSBytes: GiB, Command: "claude"},
		{PID: 11, PPID: 10, UID: 501, RSSBytes: GiB, Command: tools + "usr/bin/git", Name: "git"},
		{PID: 12, PPID: 2, UID: 501, RSSBytes: GiB, Command: tools + "Toolchains/XcodeDefault.xctoolchain/usr/bin/clang", Name: "clang"},
		{PID: 13, PPID: 2, UID: 501, RSSBytes: GiB, Command: "/Applications/Xcode.app/Contents/MacOS/Xcode", Name: "Xcode"},
	}
	got := hogsByName(groupFake(processes, nil, 16*GiB))
	if got["agents:Agent sessions"].Processes != 2 || got["other:clang"].Processes != 1 || got["ides:Xcode"].Processes != 1 || len(got) != 3 {
		t.Fatalf("toolchain: %+v", got)
	}
}

func TestWebViewsCountTowardTheirApp(t *testing.T) {
	webContent := "/System/Library/Frameworks/WebKit.framework/Versions/A/XPCServices/com.apple.WebKit.WebContent.xpc/Contents/MacOS/com.apple.WebKit.WebContent"
	processes := []census.AppProcess{
		{PID: 20, UID: 501, RSSBytes: GiB, Command: "/Applications/Safari.app/Contents/MacOS/Safari"},
		{PID: 21, UID: 501, RSSBytes: GiB, Command: webContent, Name: "com.apple.WebKit"},
		{PID: 30, UID: 501, RSSBytes: GiB, Command: "/System/Applications/Mail.app/Contents/MacOS/Mail"},
		{PID: 31, UID: 501, RSSBytes: GiB, Command: webContent, Name: "com.apple.WebKit"},
		{PID: 41, UID: 501, RSSBytes: GiB, Command: webContent, Name: "com.apple.WebKit"},
	}
	got := hogsByName(groupHogs(processes, nil, nil, float64(16*GiB), 501, fakeProbe(processes, map[int]int{21: 20, 31: 30, 41: 41})))
	// An unowned web view keeps its own name rather than passing for a browser.
	if got["browsers:Safari"].Processes != 2 || got["other:Mail"].Processes != 2 || got["other:com.apple.WebKit"].Processes != 1 || len(got) != 3 {
		t.Fatalf("web views: %+v", got)
	}
}

func TestHogListKeepsTheEightLargest(t *testing.T) {
	processes := []census.AppProcess{}
	for i := range 12 {
		processes = append(processes, census.AppProcess{PID: i + 2, UID: 501, RSSBytes: int64(i+1) * GiB, Name: fmt.Sprintf("app-%02d", i)})
	}
	hogs := groupFake(processes, nil, 16*GiB)
	if len(hogs) != 8 || hogs[0].Name != "app-11" || hogs[7].Name != "app-04" {
		t.Fatalf("hogs: %+v", hogs)
	}
}

func TestHogSuggestionsNameTheAction(t *testing.T) {
	for category, wants := range map[string][]string{
		"containers": {"docker stop", "Docker Desktop > Settings > Resources > Memory"},
		"simulators": {"xcrun simctl shutdown all", "adb emu kill"},
	} {
		suggestion := hogCategories[slices.IndexFunc(hogCategories, func(c hogCategory) bool { return c.id == category })].suggestion
		for _, want := range wants {
			if !strings.Contains(suggestion, want) {
				t.Errorf("%s does not say %q: %s", category, want, suggestion)
			}
		}
	}
}

// TestNoPlatformSuggestsAnotherPlatformsTools: an emulator is a hog on every platform, and only the Mac has Apple's tools.
func TestNoPlatformSuggestsAnotherPlatformsTools(t *testing.T) {
	for goos, command := range map[string]string{
		"darwin":  "/opt/user/Library/Android/sdk/emulator/emulator",
		"linux":   "/opt/user/Android/Sdk/emulator/qemu/linux-x86_64/qemu-system-x86_64",
		"windows": "C:/Users/user/AppData/Local/Android/Sdk/emulator/qemu/windows-x86_64/qemu-system-x86_64",
	} {
		hogs := groupOn(goos, []census.AppProcess{{PID: 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "qemu"}}, nil, 16*GiB)
		if len(hogs) != 1 || hogs[0].Category != "simulators" || !strings.Contains(hogs[0].Suggestion, "adb emu kill") {
			t.Fatalf("%s: %+v", goos, hogs)
		}
		if apple := strings.Contains(hogs[0].Suggestion, "xcrun"); apple != (goos == "darwin") {
			t.Errorf("%s suggests %q", goos, hogs[0].Suggestion)
		}
	}
}

func TestAppListingsRunConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	both := make(chan struct{})
	go func() {
		<-started
		<-started
		close(both)
	}()
	processes, err := listApps(func(arguments ...string) (string, error) {
		started <- struct{}{}
		select {
		case <-both:
		case <-time.After(5 * time.Second): // only reached if the calls are sequential
			return "", errors.New("the other listing never started")
		}
		if arguments[1] == census.NameColumns {
			return "7 sleep", nil
		}
		return "7 1 7 501 10 0.0 /bin/sleep", nil
	})
	if err != nil || len(processes) != 1 || processes[0].Name != "sleep" {
		t.Fatal(err, processes)
	}
}

func TestHogSampleFailuresLogOncePerStreak(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = writer
	t.Cleanup(func() { os.Stderr = stderr })
	var failure error
	c := &Controller{gate: &Gate{Receipts: t.TempDir()}, readApps: func() ([]census.AppProcess, error) { return nil, failure }}
	host := fixtureResourceHost()
	host["availableMemoryBytes"] = GiB
	start := time.Now()
	// Streaks of failures, split by one good sample.
	for i, failing := range []bool{true, true, true, false, true, true} {
		failure = nil
		if failing {
			failure = errors.New("ps failed")
		}
		c.sampleHogs(host, defaultResourceSettings(), true, start.Add(time.Duration(i)*hogInterval))
	}
	// Recovered resources end the streak, so the next failure is news again.
	c.sampleHogs(fixtureResourceHost(), defaultResourceSettings(), true, start.Add(6*hogInterval))
	c.sampleHogs(host, defaultResourceSettings(), true, start.Add(7*hogInterval))
	writer.Close()
	logged, err := io.ReadAll(reader)
	if err != nil || strings.Count(string(logged), "Resource hog sample failed") != 3 {
		t.Fatalf("%v: %q", err, logged)
	}
}

// testdata holds a real capture from a developer Mac: allowlisted rows only,
// with the user name, shell session ids and npm arguments replaced.
func TestHogsFromACapturedProcessTable(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	processes, err := census.Apps(read("ps-apps.txt"), read("ps-names.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A zero total drops the size threshold: the capture has resident size only,
	// without the footprint that names an idle Docker in a live sample.
	hogs := groupHogs(processes, builtinAgentPatterns(), nil, 0, 501, fakeProbe(processes, nil))
	found := hogsByName(hogs)
	if agents := found["agents:Agent sessions"]; agents.Processes <= 7 || !strings.HasPrefix(agents.Suggestion, "6 sessions use ") {
		t.Fatalf("Claude Code sessions: %+v", hogs)
	}
	if docker := found["containers:Docker"]; docker.Processes != 8 || docker.Suggestion == "" {
		t.Fatalf("Docker: %+v", hogs)
	}
	body, _ := json.Marshal(hogs)
	if strings.Contains(string(body), "EXAMPLE-SECRET") || strings.Contains(string(body), "/") {
		t.Fatalf("leaked: %s", body)
	}
}

func TestHogsAreSampledOnlyWhileShortOfResources(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	samples := 0
	var failure error
	c := &Controller{gate: &Gate{Receipts: t.TempDir()}, readApps: func() ([]census.AppProcess, error) {
		samples++
		return []census.AppProcess{{PID: 1, UID: 0, RSSBytes: 4 * GiB, Command: "claude"}}, failure
	}}
	start := time.Now()
	host := fixtureResourceHost()
	short := fixtureResourceHost()
	short["availableMemoryBytes"] = GiB // below the 1.6 GiB reserve of 16 GiB
	step := func(host Object, after time.Duration, wantSamples int, wantHogs bool) {
		t.Helper()
		c.sampleHogs(host, defaultResourceSettings(), true, start.Add(after))
		if samples != wantSamples || (c.hogs != nil) != wantHogs {
			t.Fatalf("at %v: %d samples, hogs %v", after, samples, c.hogs)
		}
	}
	step(host, 0, 0, false)
	step(short, 0, 1, true)
	step(short, 14*time.Second, 1, true)
	step(short, 15*time.Second, 2, true)
	step(host, 16*time.Second, 2, false)
	c.blockedSince = start
	step(host, hogBlockedAfter-time.Second, 2, false)
	step(host, hogBlockedAfter, 3, true)
	failure = errors.New("ps failed")
	step(host, hogBlockedAfter+hogInterval, 4, false)
}

func TestShortageClockRunsOnlyWhileAdaptiveWorkIsHeld(t *testing.T) {
	c := &Controller{}
	start := time.Now()
	decided := func(reason string) []schedulerCandidate {
		return []schedulerCandidate{{resources: Object{"decision": Object{"allowed": false, "reason": reason}}}}
	}
	held := decided("Waiting for predicted peak memory headroom")
	c.noteShortage(true, held, nil, start)
	c.noteShortage(true, held, nil, start.Add(time.Minute))
	if c.blockedSince != start {
		t.Fatalf("clock restarted: %v", c.blockedSince)
	}
	for name, clear := range map[string]func(){
		"own rules":     func() { c.noteShortage(true, decided("Waiting for the parallel job limit"), nil, start) },
		"nothing waits": func() { c.noteShortage(true, nil, nil, start) },
		"fixed mode":    func() { c.noteShortage(false, held, nil, start) },
	} {
		c.blockedSince = start
		clear()
		if !c.blockedSince.IsZero() {
			t.Errorf("%s kept the clock", name)
		}
	}
	c.noteShortage(true, nil, Object{"6": Object{"decision": Object{"allowed": false, "reason": "Waiting for CPU headroom for the lane reservation"}}}, start)
	if c.blockedSince != start {
		t.Fatal("a held lease did not start the clock")
	}
}

// Every listed shortage must be a reason admission really gives.
func TestResourceShortagesAreRealRefusals(t *testing.T) {
	given := map[string]bool{"Waiting for a stable recovery interval": true} // set by the controller
	settings := defaultResourceSettings()
	decide := func(brake, observing bool, change func(host, prediction Object)) {
		host, prediction := fixtureResourceHost(), fixturePrediction()
		change(host, prediction)
		_, reason := resourceDecision(host, prediction, nil, 8, 8, leaseReservations{}, admissionContext{settings: settings, brake: brake, brakeObserving: observing, headConfident: true})
		given[reason] = true
	}
	decide(false, false, func(host, _ Object) { host["memoryPressure"] = "warning" })
	decide(true, false, func(Object, Object) {})
	decide(true, true, func(Object, Object) {})
	decide(false, false, func(host, p Object) { host["availableMemoryBytes"] = 3 * GiB; p["memoryBytes"] = 2 * GiB })
	decide(false, false, func(host, _ Object) { host["cpuBusyCores"] = 7.0 })
	decide(false, false, func(host, p Object) { host["cpuBusyCores"] = 4.0; p["cpuCores"] = 4.0 })
	for _, lease := range []struct {
		available int
		busy      float64
		swap      int
	}{{3 * GiB, 0, 0}, {8 * GiB, 7, 0}, {8 * GiB, 0, 2 * 1024 * 1024}} {
		host := fixtureResourceHost()
		host["availableMemoryBytes"], host["cpuBusyCores"], host["swapOutBytesPerSecond"] = lease.available, lease.busy, lease.swap
		_, reason := leaseDecision(host, float64(2*GiB), 1, nil, leaseReservations{}, settings)
		given[reason] = true
	}
	for reason := range resourceShortages {
		if !given[reason] {
			t.Errorf("no decision produced %q", reason)
		}
	}
}

// The floor running over the headroom is a trigger by itself, the swap brake
// holds waiting jobs for the same clock, and idle queues never trigger.
func TestHogTriggersFollowTheFloorAndTheBrake(t *testing.T) {
	settings, now := defaultResourceSettings(), time.Now()
	over := fixtureResourceHost()
	over["availableMemoryBytes"] = GiB // under the 1.6 GiB reserve of 16 GiB
	for name, entry := range map[string]struct {
		host    Object
		running bool
		want    bool
	}{
		"floor over headroom":       {over, true, true},
		"over headroom but idle":    {over, false, false},
		"floor within the headroom": {fixtureResourceHost(), true, false},
	} {
		if got := shortOfResources(entry.host, settings, entry.running, time.Time{}, now); got != entry.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	for _, reason := range []string{"Waiting for swapping to settle", decisionBrakeObserving} {
		c := &Controller{}
		braked := []schedulerCandidate{{resources: Object{"decision": Object{"allowed": false, "reason": reason}}}}
		c.noteShortage(true, braked, nil, now)
		if !shortOfResources(fixtureResourceHost(), settings, false, c.blockedSince, now.Add(hogBlockedAfter)) {
			t.Fatalf("jobs held by the swap brake (%q) never triggered sampling", reason)
		}
	}
}

// macHogTable makes the controller's own listing match the macOS categories, whatever platform the test runs on.
func macHogTable(t *testing.T) {
	t.Helper()
	was := systemProbe.platform
	systemProbe.platform = hogPlatform{}
	t.Cleanup(func() { systemProbe.platform = was })
}

func TestControllerPublishesHogsInStatusWhenMemoryIsLow(t *testing.T) {
	macHogTable(t)
	g, snapshot, controller := laneControllerFixture(t, Object{}, false)
	// The hogs are named when the floor runs over the headroom, so one job runs.
	writeSchedulerSnapshot(t, g, snapshot)
	backend := controller.sampler.backend.(*fakeResourceBackend)
	controller.readApps = func() ([]census.AppProcess, error) {
		return []census.AppProcess{{PID: 1, UID: 0, RSSBytes: 4 * GiB, Command: "/Applications/Docker.app/x"}}, nil
	}
	published := func() []wire.Hog {
		t.Helper()
		if _, err := controller.Tick(); err != nil {
			t.Fatal(err)
		}
		view, err := SchedulingView(g)
		if err != nil {
			t.Fatal(err)
		}
		scheduler, err := decodeWire[wire.Scheduler](view)
		if err != nil {
			t.Fatal(err)
		}
		return scheduler.Hogs
	}
	if hogs := published(); hogs != nil {
		t.Fatalf("hogs with no job running: %v", hogs)
	}
	obj(snapshot["tasks"])["1"] = Object{"command": "sleep 60", "group": "default", "status": Object{"Running": Object{"start": time.Now().UTC().Format(time.RFC3339Nano)}}, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "priority": 0}
	writeSchedulerSnapshot(t, g, snapshot)
	backend.raw["availableMemoryBytes"] = GiB
	// The name comes from the kernel's path for PID 1, so only the category is asserted.
	if hogs := published(); len(hogs) != 1 || hogs[0].Category != "containers" || hogs[0].MemoryBytes != 4*GiB {
		t.Fatalf("hogs: %v", hogs)
	}
}

func TestAdviceNamesTheTopHogsWhenOtherAppsCausePressure(t *testing.T) {
	hogs := []wire.Hog{{Name: "Docker", MemoryBytes: 4 * GiB}, {Name: "Music", MemoryBytes: 2 * GiB}, {Name: "Safari", MemoryBytes: GiB}, {Name: "Mail", MemoryBytes: GiB / 2}}
	other := wire.Advice{Action: "keep", OtherAppsPressure: true, Reason: "Free memory there."}
	if got := nameHogs(other, hogs).Reason; got != "Free memory there. Largest now: Docker 4.0 GiB, Music 2.0 GiB, Safari 1.0 GiB." {
		t.Fatal(got)
	}
	if got := nameHogs(other, nil); got.Reason != other.Reason {
		t.Fatal("named hogs that are not shown:", got.Reason)
	}
	queue := wire.Advice{Action: "lower", Reason: "Lower the limit."}
	if got := nameHogs(queue, hogs); got.Reason != queue.Reason {
		t.Fatal("blamed apps for the queue's own pressure:", got.Reason)
	}
}
