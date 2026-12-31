package backend

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

const (
	hogInterval     = 15 * time.Second
	hogBlockedAfter = 2 * time.Minute
	hogFootprints   = 20
	hogLimit        = 8
)

// hogCategory is one row of the matching table; the first category with a
// matching path pattern wins. Patterns match ps's whole comm, not its basename.
type hogCategory struct {
	id, label, suggestion string
	patterns              []string
}

// hogCategories is the macOS table. The agents row's patterns come from the
// runner registry, and its suggestion is worded with the session count.
var hogCategories = []hogCategory{
	{"containers", "Containers and VMs", "Stop idle containers (docker ps, then docker stop) or shut down unused VMs. Docker's memory limit is in Docker Desktop > Settings > Resources > Memory.",
		[]string{"*/Docker.app/*", "*com.docker.*", "*/OrbStack.app/*", "*/limactl", "*/colima", "*com.apple.Virtualization.VirtualMachine*", "*/UTM.app/*", "*/Parallels Desktop.app/*", "*/VMware Fusion.app/*"}},
	{"simulators", "Simulators and emulators", "Shut down unused simulators (xcrun simctl shutdown all) or emulators (adb emu kill).",
		[]string{"*/Simulator.app/*", "*/CoreSimulator/*", "*launchd_sim*", "*/Android/sdk/emulator/*", "*/emulator/qemu/*"}},
	{"agents", "Agent sessions", "", nil},
	{"browsers", "Browsers", "Close unused tabs or windows.",
		[]string{"*/Safari.app/*", "*/Google Chrome*.app/*", "*/Firefox.app/*", "*/Arc.app/*", "*/Microsoft Edge.app/*"}},
	{"ides", "IDEs", "Pause indexing or close unused projects.",
		[]string{"*/Xcode.app/*", "*/Visual Studio Code.app/*", "*/Cursor.app/*", "*/Android Studio*.app/*", "*/IntelliJ IDEA*.app/*", "*/PyCharm*.app/*", "*/WebStorm*.app/*", "*/GoLand*.app/*", "*/CLion*.app/*", "*/Rider*.app/*", "*/RubyMine*.app/*", "*/PhpStorm*.app/*", "*/DataGrip*.app/*", "*/RustRover*.app/*"}},
}

// hogProgram names one program of a category, by the whole-path patterns that match it, so a hog is named by what it is and
// not by the terminal or launcher that happened to start it (the Mac names by the app's own bundle).
type hogProgram struct {
	name     string
	patterns []string
}

// linuxInstallRoots are where an application is installed on Linux: the distribution's directories, snap, Flatpak and the
// user's own. A pattern anchored at one of them does not match a source checkout or a folder that shares a program's name.
var linuxInstallRoots = []string{"/opt/", "/usr/share/", "/usr/lib/", "/usr/lib64/", "/usr/local/", "/snap/", "/app/", "*/.local/share/", "*/.local/opt/"}

// installs are the patterns for programs installed under linuxInstallRoots by these directory names, with a version suffix
// allowed in /opt (idea-IC-241.1 style).
func installs(names ...string) []string {
	var patterns []string
	for _, name := range names {
		for _, root := range linuxInstallRoots {
			patterns = append(patterns, root+name+"/*")
		}
		patterns = append(patterns, "/opt/"+name+"-*/*")
	}
	return patterns
}

// toolbox are the JetBrains Toolbox's directories for one product: its apps folder, by the product's name in either case.
func toolbox(names ...string) []string {
	var patterns []string
	for _, name := range names {
		patterns = append(patterns, "*/JetBrains/Toolbox/apps/"+name+"*/*")
	}
	return patterns
}

func join(lists ...[]string) []string { return slices.Concat(lists...) }

var linuxBrowsers = []hogProgram{
	{"Firefox", join(installs("firefox"), []string{"/usr/lib/firefox*/*", "/usr/lib64/firefox*/*", "/opt/firefox*/*"})},
	{"LibreWolf", installs("librewolf")},
	{"Chromium", join(installs("chromium", "chromium-browser"), []string{"/usr/lib/chromium*/*", "/usr/lib64/chromium*/*"})},
	{"Google Chrome", []string{"/opt/google/chrome*/*", "/usr/lib/google-chrome*/*", "/app/extra/chrome*"}},
	{"Brave", join(installs("brave", "brave-browser", "brave-bin"), []string{"/opt/brave.com/*"})},
	{"Microsoft Edge", []string{"/opt/microsoft/msedge*/*", "/app/extra/msedge*"}},
	{"Vivaldi", join(installs("vivaldi"), []string{"/app/extra/vivaldi/*"})},
	{"Epiphany", []string{"/usr/bin/epiphany", "/app/bin/epiphany"}},
}

var linuxEditors = []hogProgram{
	{"Visual Studio Code", join(installs("code", "visual-studio-code"), []string{"*/VSCode-linux-*/*", "/app/extra/vscode/*"})},
	{"Cursor", installs("cursor", "Cursor")},
	{"IntelliJ IDEA", join([]string{"/opt/idea-IC-*/*", "/opt/idea-IU-*/*", "/opt/ideaIC-*/*", "/opt/ideaIU-*/*"}, installs("intellij-idea-ultimate", "intellij-idea-community", "intellij-idea-ce", "intellij-idea-ue"), toolbox("intellij-idea", "IDEA"))},
	{"PyCharm", join(installs("pycharm", "pycharm-community", "pycharm-professional"), toolbox("pycharm", "PyCharm"))},
	{"WebStorm", join(installs("webstorm"), toolbox("webstorm", "WebStorm"))},
	{"GoLand", join(installs("goland"), toolbox("goland", "GoLand"))},
	{"CLion", join(installs("clion"), toolbox("clion", "CLion"))},
	{"Rider", join(installs("rider", "JetBrains Rider"), toolbox("rider", "Rider"))},
	{"RubyMine", join(installs("rubymine"), toolbox("rubymine", "RubyMine"))},
	{"PhpStorm", join(installs("phpstorm"), toolbox("phpstorm", "PhpStorm"))},
	{"DataGrip", join(installs("datagrip"), toolbox("datagrip", "DataGrip"))},
	{"RustRover", join(installs("rustrover"), toolbox("rustrover", "RustRover"))},
	{"Android Studio", installs("android-studio")},
	// A JetBrains IDE the lines above do not know.
	{"JetBrains IDE", []string{"*/JetBrains/Toolbox/apps/*", "/opt/JetBrains/*", "/opt/jetbrains/*"}},
	{"GNOME Builder", []string{"/usr/bin/gnome-builder", "/app/bin/gnome-builder"}},
}

// programPatterns is every pattern of a list of programs.
func programPatterns(programs []hogProgram) []string {
	var patterns []string
	for _, program := range programs {
		patterns = append(patterns, program.patterns...)
	}
	return patterns
}

// linuxHogCategories is the Linux table. A Linux process has the kernel's executable path, which carries no app bundle, and
// a root service such as dockerd shows only argv[0], so a daemon is listed bare as well as by path. The categories are the
// macOS ones; an app a table does not know is still listed, under its systemd app unit's name.
var linuxHogCategories = []hogCategory{
	{"simulators", "Simulators and emulators", "Shut down unused emulators (adb emu kill).",
		[]string{"*/Android/Sdk/emulator/*", "*/Android/sdk/emulator/*", "*/emulator/qemu/*"}},
	{"containers", "Containers and VMs", "Stop idle containers (docker ps, then docker stop; podman ps, then podman stop) or shut down unused VMs.",
		[]string{"dockerd", "*/dockerd", "containerd", "*/containerd", "*/containerd-shim*", "*/podman", "*/conmon", "*/crun", "*/runc", "*/rootlesskit",
			"*/qemu-system-*", "libvirtd", "*/libvirtd", "virtqemud", "*/virtqemud", "*/VBoxHeadless", "*/VirtualBoxVM", "*/vmware-vmx",
			"*/incusd", "*/lxd", "*/limactl", "*/colima", "*/docker-desktop/*", "*com.docker.*"}},
	{"agents", "Agent sessions", "", nil},
	{"browsers", "Browsers", "Close unused tabs or windows.", programPatterns(linuxBrowsers)},
	{"ides", "IDEs", "Pause indexing or close unused projects.", programPatterns(linuxEditors)},
}

// hogPlatform is what one platform adds to the matching: its category table (nil is the macOS one), the programs that name
// a category's hogs, extra patterns per category, and whether paths compare without regard to case. The probe carries it, so
// a test can ask for any platform's matching on any machine.
type hogPlatform struct {
	categories []hogCategory
	programs   map[string][]hogProgram
	extra      map[string][]string
	// suggestions replace a category's wording where the macOS table names a tool this platform lacks.
	suggestions map[string]string
	foldCase    bool
}

// hogPlatformFor is the matching of a platform: Linux has its own table, Windows the Mac's table with its image paths added
// (and case folded), and everything else the Mac's.
func hogPlatformFor(goos string) hogPlatform {
	switch goos {
	case "linux":
		return hogPlatform{categories: linuxHogCategories, programs: map[string][]hogProgram{"browsers": linuxBrowsers, "ides": linuxEditors}}
	case "windows":
		// The Mac's simulator patterns still match an Android emulator's path, folded to any case, so it needs adb-only words.
		return hogPlatform{extra: windowsHogPatterns, suggestions: map[string]string{"simulators": "Shut down unused emulators (adb emu kill)."}, foldCase: true}
	}
	return hogPlatform{}
}

// windowsHogPatterns add to the categories' patterns on Windows, where readApps gives Command as the image path with
// forward slashes and without ".exe", and a match ignores case. Simulators has none: the Mac's patterns already match an emulator, and `suggestions` words it without Apple tools.
// Windows names some processes by file name alone (vmmem, an image the process cannot read), hence the bare patterns.
var windowsHogPatterns = map[string][]string{
	"containers": {"*/Docker/*", "*/com.docker.*", "*vmmem*", "*/vmwp", "*/VirtualBoxVM", "*/vmware-vmx"},
	"browsers":   {"*/chrome", "*/msedge", "*/firefox", "*/brave", "*/opera", "*/vivaldi"},
	"ides": {"*/Code", "*/Cursor", "*/devenv", "*/idea64", "*/pycharm64", "*/webstorm64", "*/goland64", "*/clion64", "*/rider64",
		"*/rubymine64", "*/phpstorm64", "*/datagrip64", "*/rustrover64", "*/studio64"},
}

// xcodeToolchain holds git, clang, ld and the rest, which are not Xcode the app.
const xcodeToolchain = "/Xcode.app/Contents/Developer/"

// processProbe reads what ps cannot say. Each lookup may come back empty.
type processProbe struct {
	footprint func(pid int) (int64, bool)
	// path is the kernel's executable path, which a process cannot rewrite.
	path func(pid int) string
	// responsible is the app a helper process, such as a web view, works for.
	responsible func(pid int) int
	// app is the desktop app a Linux process runs under, from its systemd unit.
	app func(pid int) string
	// platform is how this platform matches categories; the zero value is the macOS one.
	platform hogPlatform
}

var systemProbe = processProbe{processFootprint, processPath, responsiblePID, processApp, hogPlatformFor(runtime.GOOS)}

// listApps runs both listings at once, so a tick waits for one ps timeout, not two.
func listApps(ps func(arguments ...string) (string, error)) ([]census.AppProcess, error) {
	var names string
	var namesError error
	var wait sync.WaitGroup
	wait.Go(func() { names, namesError = ps("-axo", census.NameColumns) })
	listing, listingError := ps("-axwwo", census.AppColumns)
	wait.Wait()
	if err := errors.Join(listingError, namesError); err != nil {
		return nil, err
	}
	return census.Apps(listing, names)
}

// shortOfResources is when hogs are worth naming: the floor runs over the
// headroom (floorOverHeadroom), or waiting jobs have been held for headroom,
// pressure or the swap brake for a while.
func shortOfResources(host Object, settings ResourceSettings, running bool, blockedSince, now time.Time) bool {
	return floorOverHeadroom(host, running, settings) ||
		!blockedSince.IsZero() && now.Sub(blockedSince) >= hogBlockedAfter
}

// noteShortage tracks how long waiting work has been held for resources. Only
// adaptive scheduling holds work, so other modes never accumulate.
func (c *Controller) noteShortage(adaptive bool, candidates []schedulerCandidate, leases Object, now time.Time) {
	held := false
	for _, entry := range candidates {
		held = held || !entry.lease && resourceShortages[text(obj(entry.resources["decision"])["reason"])]
	}
	for _, lease := range leases {
		held = held || resourceShortages[text(obj(obj(lease)["decision"])["reason"])]
	}
	switch {
	case !adaptive || !held:
		c.blockedSince = time.Time{}
	case c.blockedSince.IsZero():
		c.blockedSince = now
	}
}

// sampleHogs refreshes the hog list while the Mac is short of resources and
// drops it otherwise. A failed sample only hides the list: it is advice, and
// must never hold admissions.
func (c *Controller) sampleHogs(host Object, settings ResourceSettings, running bool, now time.Time) {
	if !shortOfResources(host, settings, running, c.blockedSince, now) {
		c.hogs, c.hogsSampled, c.hogsFailing = nil, time.Time{}, false
		return
	}
	if now.Sub(c.hogsSampled) < hogInterval {
		return
	}
	c.hogsSampled, c.hogs = now, nil
	processes, err := c.readApps()
	var queued map[int]bool
	if err == nil {
		queued, err = queueProcessGroups(c.gate)
	}
	if err != nil {
		// Once per run of failures: the next sample is only seconds away.
		if !c.hogsFailing {
			fmt.Fprintln(os.Stderr, "Resource hog sample failed:", err)
		}
		c.hogsFailing = true
		return
	}
	c.hogsFailing = false
	tagQueueGroups(processes, queued)
	// A broken registry still returns the built-ins; "agents status" reports it.
	runners, _ := integrationRunners()
	var agents []string
	for _, runner := range runners {
		agents = append(agents, runner.ProcessPatterns...)
	}
	c.hogs = groupHogs(processes, agents, queued, metric(host["totalMemoryBytes"]), os.Getuid(), systemProbe)
}

// nameHogs points advice that blames other apps at the largest hog groups the
// controller is showing now, so the operator knows where to free memory.
func nameHogs(advice wire.Advice, hogs []wire.Hog) wire.Advice {
	if !advice.OtherAppsPressure || len(hogs) == 0 {
		return advice
	}
	names := []string{}
	for _, hog := range hogs[:min(len(hogs), 3)] {
		names = append(names, fmt.Sprintf("%s %.1f GiB", hog.Name, float64(hog.MemoryBytes)/float64(GiB)))
	}
	advice.Reason += " Largest now: " + strings.Join(names, ", ") + "."
	return advice
}

// queueProcessGroups are the process groups of the queue's own jobs, one per
// execution receipt.
func queueProcessGroups(g *Gate) (map[int]bool, error) {
	paths, err := filepath.Glob(filepath.Join(g.Receipts, "*.json"))
	if err != nil {
		return nil, err
	}
	groups := map[int]bool{}
	for _, path := range paths {
		receipt, ok, err := readPresent(path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if pgid, ok := integer(receipt["pgid"]); ok {
			groups[pgid] = true
		}
	}
	return groups, nil
}

func pathPatterns(patterns []string, foldCase bool) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, len(patterns))
	// Windows paths are case-insensitive.
	flags := ""
	if foldCase {
		flags = "(?i)"
	}
	for i, pattern := range patterns {
		compiled[i] = regexp.MustCompile(flags + "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$")
	}
	return compiled
}

// appBundle names the outermost .app bundle of the kernel's executable path, or "".
func appBundle(path string) string {
	before, _, found := strings.Cut(path, ".app/")
	if !found || strings.Contains(path, xcodeToolchain) {
		return ""
	}
	return before[strings.LastIndexByte(before, '/')+1:]
}

// groupHogs groups processes by app and keeps the groups large enough to name.
// Only the category, a bundle, kernel or category name, and totals leave it.
// What an agent session started counts toward it, unless it is a queue job or
// matches a category of its own. A web view counts toward the app that opened it.
func groupHogs(processes []census.AppProcess, agentPatterns []string, queueGroups map[int]bool, totalMemory float64, uid int, probe processProbe) []wire.Hog {
	categories, fold := probe.platform.categories, probe.platform.foldCase
	if categories == nil {
		categories = hogCategories
	}
	type named struct {
		name     string
		patterns []*regexp.Regexp
	}
	compiled := make([][]*regexp.Regexp, len(categories))
	programs := make([][]named, len(categories))
	for i, category := range categories {
		if category.id == "agents" {
			compiled[i] = pathPatterns(agentPatterns, fold)
			continue
		}
		compiled[i] = append(pathPatterns(category.patterns, fold), pathPatterns(probe.platform.extra[category.id], fold)...)
		for _, program := range probe.platform.programs[category.id] {
			programs[i] = append(programs[i], named{program.name, pathPatterns(program.patterns, fold)})
		}
	}
	// The largest same-user processes get their physical footprint.
	processes = slices.Clone(processes)
	slices.SortFunc(processes, func(a, b census.AppProcess) int { return cmp.Compare(b.RSSBytes, a.RSSBytes) })
	refined := 0
	for i := range processes {
		if refined == hogFootprints {
			break
		}
		if processes[i].UID != uid {
			continue
		}
		refined++
		if bytes, ok := probe.footprint(processes[i].PID); ok {
			processes[i].RSSBytes = bytes
		}
	}
	type key struct{ category, name string }
	byPID, matched, agents := map[int]census.AppProcess{}, map[int]key{}, map[int]key{}
	for _, process := range processes {
		byPID[process.PID] = process
		if queueGroups[process.PGID] {
			matched[process.PID] = key{"queue", "Queue jobs"}
			continue
		}
		for i, category := range categories {
			if category.id == "ides" && strings.Contains(process.Command, xcodeToolchain) {
				continue
			}
			if slices.ContainsFunc(compiled[i], func(pattern *regexp.Regexp) bool { return pattern.MatchString(process.Command) }) {
				// A hog is named by the program that matched, as the Mac names an app by its bundle, never by the terminal or
				// launcher whose systemd unit the process inherited.
				program := ""
				for _, candidate := range programs[i] {
					if slices.ContainsFunc(candidate.patterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(process.Command) }) {
						program = candidate.name
						break
					}
				}
				matched[process.PID] = key{category.id, cmp.Or(appBundle(probe.path(process.PID)), program, category.label)}
				if category.id == "agents" {
					agents[process.PID] = matched[process.PID]
				}
				break
			}
		}
	}
	// session is the outermost agent session that started a process.
	session := func(process census.AppProcess) (id key, found bool) {
		// The depth bound keeps a reused PID from looping.
		for parent, depth := process.PPID, 0; parent > 1 && depth < 64; parent, depth = byPID[parent].PPID, depth+1 {
			if outer, ok := agents[parent]; ok {
				id, found = outer, true
			}
		}
		return id, found
	}
	groups, sessionCounts := map[key]*wire.Hog{}, map[key]int{}
	for _, process := range processes {
		// A web view runs as a system service; it is identified as its app.
		subject := process
		if strings.Contains(process.Command, "/com.apple.WebKit.") {
			if owner, ok := byPID[probe.responsible(process.PID)]; ok {
				subject = owner
			}
		}
		id, found := matched[subject.PID]
		_, agent := agents[subject.PID]
		if !found || agent {
			if outer, ok := session(subject); ok {
				id, found = outer, true
			} else if agent && subject.PID == process.PID {
				sessionCounts[id]++
			}
		}
		if !found {
			id = key{"other", cmp.Or(appBundle(probe.path(subject.PID)), probe.app(subject.PID), subject.Name, "Unnamed process")}
		}
		group := groups[id]
		if group == nil {
			group = &wire.Hog{Category: id.category, Name: id.name}
			groups[id] = group
		}
		group.Processes++
		group.MemoryBytes += process.RSSBytes
		group.CPUCores += process.CPUPercent / 100
	}
	memoryFloor := min(float64(GiB), totalMemory*.1)
	hogs := []wire.Hog{}
	for id, group := range groups {
		if float64(group.MemoryBytes) < memoryFloor && group.CPUCores < 1 {
			continue
		}
		group.CPUCores = math.Round(group.CPUCores*100) / 100
		for _, category := range categories {
			if category.id == id.category {
				group.Suggestion = category.suggestion
				if own, ok := probe.platform.suggestions[id.category]; ok {
					group.Suggestion = own
				}
			}
		}
		if count := sessionCounts[id]; count > 0 {
			sessions := "1 session uses"
			if count != 1 {
				sessions = fmt.Sprintf("%d sessions use", count)
			}
			group.Suggestion = fmt.Sprintf("%s %.1f GiB: close idle sessions.", sessions, float64(group.MemoryBytes)/float64(GiB))
		}
		hogs = append(hogs, *group)
	}
	slices.SortFunc(hogs, func(a, b wire.Hog) int {
		return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.Category, b.Category), cmp.Compare(a.Name, b.Name))
	})
	return hogs[:min(len(hogs), hogLimit)]
}
