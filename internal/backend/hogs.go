package backend

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

const (
	hogInterval     = 15 * time.Second
	hogBlockedAfter = 2 * time.Minute
	hogFootprints   = 20
)

// hogCategory is one row of the matching table; the first category with a
// matching path pattern wins. Patterns match ps's whole comm, not its basename.
type hogCategory struct {
	id, label, suggestion string
	patterns              []string
}

// hogCategories is the built-in table. The agents row's patterns come from the
// runner registry, and its suggestion is worded with the session count.
var hogCategories = []hogCategory{
	{"containers", "Containers and VMs", "Lower the VM memory limit in its settings or stop idle containers (docker ps, docker stop).",
		[]string{"*/Docker.app/*", "*com.docker.*", "*/OrbStack.app/*", "*/limactl", "*/colima", "*com.apple.Virtualization.VirtualMachine*", "*/UTM.app/*", "*/Parallels Desktop.app/*", "*/VMware Fusion.app/*"}},
	{"simulators", "Simulators and emulators", "Shut down unused simulators (xcrun simctl shutdown all) or emulators.",
		[]string{"*/Simulator.app/*", "*/CoreSimulator/*", "*launchd_sim*", "*/Android/sdk/emulator/*", "*/emulator/qemu/*"}},
	{"agents", "Agent sessions", "", nil},
	{"browsers", "Browsers", "Close unused tabs or windows.",
		[]string{"*/Safari.app/*", "*com.apple.WebKit.*", "*/Google Chrome*.app/*", "*/Firefox.app/*", "*/Arc.app/*", "*/Microsoft Edge.app/*"}},
	{"ides", "IDEs", "Pause indexing or close unused projects.",
		[]string{"*/Xcode.app/*", "*/Visual Studio Code.app/*", "*/Cursor.app/*", "*/Android Studio*.app/*", "*/IntelliJ IDEA*.app/*", "*/PyCharm*.app/*", "*/WebStorm*.app/*", "*/GoLand*.app/*", "*/CLion*.app/*", "*/Rider*.app/*", "*/RubyMine*.app/*", "*/PhpStorm*.app/*", "*/DataGrip*.app/*", "*/RustRover*.app/*"}},
}

func readApps() ([]census.AppProcess, error) {
	listing, listingError := psOutput("-axwwo", census.AppColumns)
	names, namesError := psOutput("-axo", census.NameColumns)
	if err := errors.Join(listingError, namesError); err != nil {
		return nil, err
	}
	return census.Apps(listing, names)
}

// shortOfResources is when hogs are worth naming: available memory is below the
// headroom reserve, or waiting jobs have been held for resources for a while.
func shortOfResources(host Object, settings ResourceSettings, blockedSince, now time.Time) bool {
	return metric(host["availableMemoryBytes"]) < headroomReserve(host, settings) ||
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
func (c *Controller) sampleHogs(host Object, settings ResourceSettings, now time.Time) {
	if !shortOfResources(host, settings, c.blockedSince, now) {
		c.hogs, c.hogsSampled = nil, time.Time{}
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
		fmt.Fprintln(os.Stderr, "Resource hog sample failed:", err)
		return
	}
	// A broken registry still returns the built-ins; "agents status" reports it.
	runners, _ := integrationRunners()
	var agents []string
	for _, runner := range runners {
		agents = append(agents, runner.ProcessPatterns...)
	}
	c.hogs = groupHogs(processes, agents, queued, metric(host["totalMemoryBytes"]), os.Getuid(), processFootprint)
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
		receipt, err := ReadPrivate(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if pgid, ok := integer(receipt["pgid"]); ok {
			groups[pgid] = true
		}
	}
	return groups, nil
}

func pathPatterns(patterns []string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, len(patterns))
	for i, pattern := range patterns {
		compiled[i] = regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$")
	}
	return compiled
}

// appBundle names the outermost .app bundle of an executable path, or "". A
// rewritten process title can carry argument paths, which never name a bundle.
func appBundle(command string) string {
	if !strings.HasPrefix(command, "/") {
		return ""
	}
	before, _, found := strings.Cut(command, ".app/")
	if !found || strings.Contains(before, " /") {
		return ""
	}
	return before[strings.LastIndexByte(before, '/')+1:]
}

// groupHogs groups processes by app and keeps the groups large enough to name.
// Only the category, a bundle, kernel or category name, and totals leave it.
// What an agent session started counts toward it, unless it is a queue job or
// matches a category of its own.
func groupHogs(processes []census.AppProcess, agentPatterns []string, queueGroups map[int]bool, totalMemory float64, uid int, footprint func(int) (int64, bool)) []wire.Hog {
	compiled := make([][]*regexp.Regexp, len(hogCategories))
	for i, category := range hogCategories {
		if category.id == "agents" {
			compiled[i] = pathPatterns(agentPatterns)
			continue
		}
		compiled[i] = pathPatterns(category.patterns)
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
		if bytes, ok := footprint(processes[i].PID); ok {
			processes[i].RSSBytes = bytes
		}
	}
	type key struct{ category, name string }
	matched, parents, sessions := map[int]key{}, map[int]int{}, map[int]key{}
	for _, process := range processes {
		parents[process.PID] = process.PPID
		if queueGroups[process.PGID] {
			matched[process.PID] = key{"queue", "Queue jobs"}
			continue
		}
		for i, category := range hogCategories {
			if slices.ContainsFunc(compiled[i], func(pattern *regexp.Regexp) bool { return pattern.MatchString(process.Command) }) {
				matched[process.PID] = key{category.id, cmp.Or(appBundle(process.Command), category.label)}
				if category.id == "agents" {
					sessions[process.PID] = matched[process.PID]
				}
				break
			}
		}
	}
	groups, sessionCounts := map[key]*wire.Hog{}, map[key]int{}
	for _, process := range processes {
		id, found := matched[process.PID]
		// The depth bound keeps a reused PID from looping.
		for parent, depth := process.PPID, 0; !found && parent > 1 && depth < 64; parent, depth = parents[parent], depth+1 {
			id, found = sessions[parent]
		}
		if !found {
			id = key{"other", cmp.Or(appBundle(process.Command), process.Name, "Unnamed process")}
		}
		group := groups[id]
		if group == nil {
			group = &wire.Hog{Category: id.category, Name: id.name}
			groups[id] = group
		}
		if _, session := sessions[process.PID]; session {
			sessionCounts[id]++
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
		for _, category := range hogCategories {
			if category.id == id.category {
				group.Suggestion = category.suggestion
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
	return hogs
}
