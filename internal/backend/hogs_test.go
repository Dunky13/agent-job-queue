package backend

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

func noFootprint(int) (int64, bool) { return 0, false }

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
		"/Applications/Xcode.app/Contents/Developer/Applications/Simulator.app/Contents/MacOS/Simulator": {"simulators", "Xcode"},
		"/Library/Developer/CoreSimulator/Volumes/iOS/usr/libexec/backboardd":                            {"simulators", "Simulators and emulators"},
		"launchd_sim": {"simulators", "Simulators and emulators"},
		"/Users/user/Library/Android/sdk/emulator/emulator":                {"simulators", "Simulators and emulators"},
		"/Users/user/sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64": {"simulators", "Simulators and emulators"},
		"/Users/user/.local/share/claude/versions/2.1.345":                 {"agents", "Agent sessions"},
		"claude":                       {"agents", "Agent sessions"},
		"/Users/user/.local/bin/codex": {"agents", "Agent sessions"},
		"/opt/homebrew/lib/node_modules/@openai/codex/vendor/codex/codex":                                                                    {"agents", "Agent sessions"},
		"/Applications/Safari.app/Contents/MacOS/Safari":                                                                                     {"browsers", "Safari"},
		"/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.WebContent.xpc/Contents/MacOS/com.apple.WebKit.WebContent": {"browsers", "Browsers"},
		"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary":                                                         {"browsers", "Google Chrome Canary"},
		"/Applications/Firefox.app/Contents/MacOS/firefox":                                                                                   {"browsers", "Firefox"},
		"/Applications/Arc.app/Contents/MacOS/Arc":                                                                                           {"browsers", "Arc"},
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge":                                                                     {"browsers", "Microsoft Edge"},
		"/Applications/Xcode.app/Contents/MacOS/Xcode":                                                                                       {"ides", "Xcode"},
		"/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper.app/Contents/MacOS/Code Helper":                                {"ides", "Visual Studio Code"},
		"/Applications/Cursor.app/Contents/MacOS/Cursor":                                                                                     {"ides", "Cursor"},
		"/Applications/IntelliJ IDEA CE.app/Contents/MacOS/idea":                                                                             {"ides", "IntelliJ IDEA CE"},
		"/Applications/Music.app/Contents/MacOS/Music":                                                                                       {"other", "Music"},
		"/usr/local/bin/kernel-name":                                                                                                         {"other", "kernel-name"},
		// The basename alone never decides a category.
		"/Users/user/notclaude": {"other", "kernel-name"},
	} {
		hogs := groupHogs([]census.AppProcess{{PID: 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "kernel-name"}}, builtinAgentPatterns(), nil, float64(16*GiB), 501, noFootprint)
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
	footprint := func(pid int) (int64, bool) {
		refined = append(refined, pid)
		return 2 * GiB, pid == 7
	}
	hogs := groupHogs(processes, builtinAgentPatterns(), map[int]bool{9: true}, float64(64*GiB), 501, footprint)
	got := []string{}
	for _, hog := range hogs {
		got = append(got, hog.Category+":"+hog.Name)
	}
	// The queue's own processes are never attributed to an app.
	queued := groupHogs([]census.AppProcess{{PID: 1, PGID: 9, UID: 0, RSSBytes: 2 * GiB, Command: "claude"}}, builtinAgentPatterns(), map[int]bool{9: true}, float64(64*GiB), 501, noFootprint)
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
	small := groupHogs(processes[:1], builtinAgentPatterns(), nil, float64(4*GiB), 501, noFootprint)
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
	for _, hog := range groupHogs(processes, builtinAgentPatterns(), map[int]bool{9: true}, float64(16*GiB), 501, noFootprint) {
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
	processes := []census.AppProcess{}
	for i, command := range []string{
		"/Users/secretuser/SecretProject/bin/server",
		"npm exec @secret/project --token=SECRET",
		"/usr/local/bin/node /Users/secretuser/Secret.app/main.js",
		"tool --data=/Users/secretuser/Secret.app/x",
		"/Users/secretuser/.local/share/claude/versions/9.9.9",
	} {
		processes = append(processes, census.AppProcess{PID: i + 1, UID: 501, RSSBytes: 2 * GiB, Command: command, Name: "node"})
	}
	body, err := json.Marshal(groupHogs(processes, builtinAgentPatterns(), nil, float64(16*GiB), 501, noFootprint))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"/", "ecret", "--"} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("%q leaked: %s", leak, body)
		}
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
	hogs := groupHogs(processes, builtinAgentPatterns(), nil, 0, 501, noFootprint)
	found := map[string]wire.Hog{}
	for _, hog := range hogs {
		found[hog.Category+":"+hog.Name] = hog
	}
	if agents := found["agents:Agent sessions"]; agents.Processes <= 7 || !strings.HasPrefix(agents.Suggestion, "7 sessions use ") {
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
	short["availableMemoryBytes"] = 2 * GiB // below the 2.4 GiB reserve of 16 GiB
	step := func(host Object, after time.Duration, wantSamples int, wantHogs bool) {
		t.Helper()
		c.sampleHogs(host, defaultResourceSettings(), start.Add(after))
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
	decide := func(change func(host, prediction Object), active []Object) {
		host, prediction := fixtureResourceHost(), fixturePrediction()
		change(host, prediction)
		_, reason := ResourceDecision(host, prediction, active, 8)
		given[reason] = true
	}
	decide(func(host, _ Object) { host["memoryPressure"] = "warning" }, nil)
	decide(func(host, _ Object) { host["swapOutBytesPerSecond"] = 2 * 1024 * 1024 }, nil)
	decide(func(host, p Object) { host["availableMemoryBytes"] = 3 * GiB; p["memoryBytes"] = 2 * GiB }, nil)
	decide(func(host, _ Object) { host["cpuBusyCores"] = 7.0 }, nil)
	decide(func(host, p Object) { host["cpuBusyCores"] = 4.0; p["cpuCores"] = 4.0 }, nil)
	for _, lease := range []struct {
		available int
		busy      float64
	}{{3 * GiB, 0}, {8 * GiB, 6}} {
		host := fixtureResourceHost()
		host["availableMemoryBytes"], host["cpuBusyCores"] = lease.available, lease.busy
		_, reason := leaseDecision(host, float64(2*GiB), 1, nil, leaseReservations{})
		given[reason] = true
	}
	for reason := range resourceShortages {
		if !given[reason] {
			t.Errorf("no decision produced %q", reason)
		}
	}
}

func TestControllerPublishesHogsInStatusWhenMemoryIsLow(t *testing.T) {
	g, _, controller := laneControllerFixture(t, Object{}, false)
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
		t.Fatalf("hogs with memory free: %v", hogs)
	}
	backend.raw["availableMemoryBytes"] = GiB
	if hogs := published(); len(hogs) != 1 || hogs[0].Name != "Docker" || hogs[0].MemoryBytes != 4*GiB {
		t.Fatalf("hogs: %v", hogs)
	}
}
