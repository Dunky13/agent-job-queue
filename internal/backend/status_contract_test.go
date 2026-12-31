package backend

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

var updateStatusContract = flag.Bool("update", false, "rewrite the contract golden fixtures")

const (
	statusGoldenPath   = "../../native/tests/fixtures/queue.json"
	statusVariantsPath = "../../native/tests/fixtures/status-variants.json"
	statusLinuxPath    = "../../native/tests/fixtures/status-linux.json"
	statusWindowsPath  = "../../native/tests/fixtures/status-windows.json"
	statusRunningToken = "11111111111111111111111111111111"
	statusQueuedToken  = "22222222222222222222222222222222"
	statusSubmittedAt  = "2026-10-18T21:06:21.570177+02:00"
)

var (
	statusSampledAt = regexp.MustCompile(`"sampledAt":[0-9.]+`)
	statusUpdatedAt = regexp.MustCompile(`"updatedAt":"[^"]*"}$`)
)

// statusScenario is one private daemon state. Consumer scenarios are valid for
// every consumer and are checked in; the others are Go-only edge states.
type statusScenario struct {
	name     string
	consumer bool
	// golden is a file of its own, for a state only one consumer reads.
	golden    string
	snapshot  Object
	mode      string
	resources Object
	receipts  map[int]Object
	drain     Object // the contents of drain.json, when the scenario has one
}

func statusGroup(status string) Object {
	return Object{"default": Object{"status": status, "parallel_tasks": 1}}
}

func statusCommand(token string, status Object, priority int) Object {
	task := Object{"command": "echo SECRET", "path": "/example/project", "priority": priority, "created_at": statusSubmittedAt, "status": status}
	if token != "" {
		task["token"] = token
		task["command_line"] = "python3 validate.py --suite 'all checks'"
	}
	return task
}

func statusLease(state, lane string, status, fields Object) Object {
	lease := Object{"state": state, "meta": Object{"ticket": "WM-123"}, "owner": Object{"pid": 4242}, "ownerAlive": true, "queuedAt": "2026-10-29T09:59:00Z", "grantedAt": nil, "renewedAt": nil, "expiresAt": nil, "reason": nil}
	for key, value := range fields {
		lease[key] = value
	}
	return Object{"kind": "lease", "lane": lane, "label": "QA session", "priority": 0, "created_at": "2026-10-29T09:59:00Z", "status": status, "lease": lease}
}

func statusLaneRow(name, label string, plugin any, priority int, shares bool, running, held, waiting int) Object {
	return Object{"name": name, "label": label, "plugin": plugin, "concurrency": 1, "priority": priority, "sharesLimit": shares, "reservation": Object{"memoryMiB": 4096, "cpuPercent": 100}, "ttlSeconds": 900, "removed": false, "running": running, "held": held, "waiting": waiting}
}

func statusPrediction() Object {
	return Object{"memoryBytes": 2147483648, "cpuCores": 2, "durationSeconds": 60, "samples": 3, "familySamples": 3, "confidence": "low", "source": "family"}
}

func statusResources(mode string, jobs, leases Object) Object {
	return Object{"mode": mode, "available": true, "admissionReady": true, "learningRevision": 0, "brake": Object{"engaged": true, "reason": "Paused extra jobs: the Mac is swapping"}, "floorOverHeadroom": true, "overHeadroom": "memory", "reason": "Fixture resource controller", "updatedAt": "2026-10-19T10:00:00Z", "host": Object{"totalMemoryBytes": 17179869184, "availableMemoryBytes": 1288490188, "cpuCores": 8, "cpuBusyCores": 2.5, "memoryPressure": "warning", "swapUsedBytes": 1073741824, "swapInBytesPerSecond": 0, "swapOutBytesPerSecond": 0, "diskFreeBytes": 21474836480, "machine": "arm64", "complete": false}, "jobs": jobs, "leases": leases}
}

// hogsFixture is what the controller publishes on a host short of memory: a process table run through that platform's table, so
// the golden proves the names, categories and suggestions the table gives. spread adds count processes of one program that
// together use rss bytes and cpu percent; a queue job's processes are in the group the controller tags.
func hogsFixture(probeFor func([]census.AppProcess, map[int]string) processProbe, build func(spread func(command, unit string, count int, rss int64, cpu float64, group int))) []any {
	var processes []census.AppProcess
	apps := map[int]string{}
	pid := 100
	build(func(command, unit string, count int, rss int64, cpu float64, group int) {
		for i := 0; i < count; i++ {
			share := rss / int64(count)
			if i == count-1 {
				share = rss - share*int64(count-1)
			}
			processes = append(processes, census.AppProcess{PID: pid, PPID: 1, PGID: group, UID: 501, RSSBytes: share, CPUPercent: cpu / float64(count), Command: command, Name: command[strings.LastIndexByte(command, '/')+1:]})
			apps[pid] = unit
			pid++
		}
	})
	queueGroups := map[int]bool{}
	for _, process := range processes {
		if process.PGID != 0 {
			queueGroups[process.PGID] = true
		}
	}
	hogs := groupHogs(processes, builtinAgentPatterns(), queueGroups, float64(16*GiB), 501, probeFor(processes, apps))
	encoded, err := json.Marshal(hogs)
	if err != nil {
		panic(err)
	}
	var out []any
	if err := json.Unmarshal(encoded, &out); err != nil {
		panic(err)
	}
	return out
}

func linuxHogsFixture() []any {
	return hogsFixture(linuxProbe, func(spread func(string, string, int, int64, float64, int)) {
		spread("/usr/bin/dockerd", "", 5, 4*GiB, 125, 0)
		spread("/usr/lib/firefox/firefox", "firefox", 12, 5*GiB/2, 40, 0)
		spread("/usr/bin/rhythmbox", "rhythmbox", 1, 2*GiB, 0, 0)
	})
}

// windowsHogsFixture is the same through the Windows table: image paths with forward slashes and no ".exe", the way readApps
// reports them, a WSL virtual machine named by its bare process name, and a queue job counted as Queue jobs.
func windowsHogsFixture() []any {
	windows := func(processes []census.AppProcess, _ map[int]string) processProbe {
		probe := fakeProbe(processes, nil)
		probe.platform = hogPlatformFor("windows")
		return probe
	}
	return hogsFixture(windows, func(spread func(string, string, int, int64, float64, int)) {
		spread("vmmem", "", 1, 4*GiB, 125, 0)
		spread("C:/Program Files/Google/Chrome/Application/chrome", "", 12, 5*GiB/2, 40, 0)
		spread("C:/Program Files/Spotify/Spotify", "", 3, 3*GiB/2, 0, 0)
		spread("C:/Program Files/Agent Queue/build-tool", "", 2, 1*GiB, 100, 4242)
	})
}

func statusScenarios() []statusScenario {
	running := Object{"Running": Object{"start": "2026-10-18T21:07:00.000001+02:00"}}
	queued := Object{"Queued": Object{}}
	held := statusLease("held", "qa", Object{"Running": Object{"start": "2026-10-29T09:59:01Z"}}, Object{"grantedAt": "2026-10-29T09:59:01Z"})
	failed := Object{"Done": Object{"result": Object{"Failed": 7}, "start": "2026-10-18T21:08:00Z", "end": "2026-10-18T21:09:00Z"}}
	lanes := Object{"qa": statusLaneRow("qa", "QA", "qa-plugin", 50, false, 0, 1, 0), defaultLaneName: statusLaneRow(defaultLaneName, "Default", nil, 0, true, 1, 0, 1)}
	plugins := []any{Object{"name": "qa-plugin", "loaded": true, "error": nil, "warning": nil, "lanes": []any{"qa"}}, Object{"name": "broken", "loaded": false, "error": "Invalid plugin.json: unknown field \"concurency\"", "warning": nil, "lanes": []any{}}}
	current := statusResources("adaptive", Object{
		statusRunningToken: Object{"prediction": statusPrediction(), "observed": Object{"memoryBytes": 1073741824, "peakMemoryBytes": 1610612736, "cpuSeconds": 20, "cpuCores": 1.5, "durationSeconds": 15, "samples": 5, "complete": false}, "decision": nil, "learning": Object{"id": strings.Repeat("a", 64), "label": "Browser tests", "reason": "Operator shared these job families", "operation": "browser-tests", "features": []any{"flag:--headed", "scope:subset"}}},
		statusQueuedToken:  Object{"prediction": statusPrediction(), "observed": nil, "decision": Object{"allowed": false, "reason": "Waiting for memory headroom"}},
	}, Object{})
	// Over the memory headroom: 1.2 GiB of 16 GiB free is under 10%.
	obj(current["host"])["availableMemoryBytes"] = 1288490188
	current["hogs"] = []any{
		Object{"category": "containers", "cpuCores": 1.25, "memoryBytes": 4294967296, "name": "Docker", "processes": 5, "suggestion": hogCategories[0].suggestion},
		Object{"category": "other", "cpuCores": 0, "memoryBytes": 2147483648, "name": "Music", "processes": 1},
	}
	// The same machine as a Linux host sees it: the platform's words, its hog table and a kernel's name for the machine.
	linux := statusResources("adaptive", current["jobs"].(Object), Object{})
	linux["brake"] = Object{"engaged": true, "reason": platformWords("linux", "Paused extra jobs: the Mac is swapping")}
	obj(linux["host"])["availableMemoryBytes"] = 1288490188
	obj(linux["host"])["machine"] = "x86_64"
	linux["hogs"] = linuxHogsFixture()
	// And as a Windows host sees it: the platform's words, its hog table and the machine's hashed name.
	windows := statusResources("adaptive", current["jobs"].(Object), Object{})
	windows["brake"] = Object{"engaged": true, "reason": platformWords("windows", "Paused extra jobs: the Mac is swapping")}
	obj(windows["host"])["availableMemoryBytes"] = 1288490188
	obj(windows["host"])["machine"] = "5f1c2a9b7d3e4a60b8c1d2e3"
	windows["hogs"] = windowsHogsFixture()
	return []statusScenario{
		{name: "windows", golden: statusWindowsPath, mode: "adaptive", resources: windows, snapshot: Object{"groups": statusGroup("Running"), "lanes": lanes, "plugins": plugins, "tasks": Object{
			"1": statusCommand(statusRunningToken, running, 0),
			"2": statusCommand(statusQueuedToken, queued, 0),
			"3": statusCommand("", failed, 0),
			"4": held,
		}}},
		{name: "linux", golden: statusLinuxPath, mode: "adaptive", resources: linux, snapshot: Object{"groups": statusGroup("Running"), "lanes": lanes, "plugins": plugins, "tasks": Object{
			"1": statusCommand(statusRunningToken, running, 0),
			"2": statusCommand(statusQueuedToken, queued, 0),
			"3": statusCommand("", failed, 0),
			"4": held,
		}}},
		{name: "current", consumer: true, mode: "adaptive", resources: current, snapshot: Object{"groups": statusGroup("Running"), "lanes": lanes, "plugins": plugins, "tasks": Object{
			"1": statusCommand(statusRunningToken, running, 0),
			"2": statusCommand(statusQueuedToken, queued, 0),
			"3": statusCommand("", failed, 0),
			"4": held,
		}}},
		{name: "empty", consumer: true, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{}}},
		{name: "pausedWithPublishedLanes", consumer: true, snapshot: Object{"groups": statusGroup("Paused"), "lanes": Object{defaultLaneName: statusLaneRow(defaultLaneName, "Default", nil, 0, true, 0, 0, 0)}, "plugins": []any{}, "tasks": Object{}}},
		{name: "pausedByRestart", consumer: true, snapshot: Object{"groups": Object{"default": Object{"status": "Paused", "parallel_tasks": 1, "pausedByRestart": true}}, "tasks": Object{}}},
		{name: "daemonWithoutLanes", consumer: true, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{
			"1": statusCommand(statusRunningToken, running, 0),
			"2": statusCommand(statusQueuedToken, queued, 5),
			"3": statusCommand("", queued, 2),
		}}},
		{name: "fixedLearning", consumer: true, mode: "fixed", resources: func() Object {
			value := statusResources("fixed", Object{statusQueuedToken: Object{"prediction": Object{"memoryBytes": 1073741824, "cpuCores": 2.0, "durationSeconds": nil, "samples": 12, "familySamples": 12, "confidence": "high", "source": "variant"}, "observed": nil, "decision": Object{"allowed": true, "reason": "Within the parallel job limit"}}}, Object{})
			value["brake"] = Object{"engaged": false, "reason": "Swap is calm"}
			value["floorOverHeadroom"] = false
			delete(value, "overHeadroom")
			return value
		}(), snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{"2": statusCommand(statusQueuedToken, queued, 0)}}},
		{name: "olderController", consumer: true, mode: "adaptive", resources: func() Object {
			value := statusResources("adaptive", Object{statusQueuedToken: Object{"prediction": Object{"memoryBytes": 1073741824, "cpuCores": 1.25, "durationSeconds": 10.5, "samples": 12, "confidence": "high", "source": "variant"}, "observed": nil, "decision": nil}}, Object{})
			obj(value["host"])["cpuBusyCores"] = 0
			delete(value, "brake")
			delete(value, "floorOverHeadroom")
			delete(value, "overHeadroom")
			return value
		}(), snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{"2": statusCommand(statusQueuedToken, Object{"Stashed": Object{}}, 0)}}},
		{name: "receiptPhases", consumer: true, receipts: map[int]Object{1: {"token": statusRunningToken}, 3: {"token": statusQueuedToken}}, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{
			"1": statusCommand(statusRunningToken, running, 0),
			"3": statusCommand(statusQueuedToken, Object{"Done": Object{"result": "Success", "end": "2026-10-18T21:09:00Z"}}, 0),
		}}},
		{name: "leaseStates", consumer: true, mode: "adaptive", resources: statusResources("adaptive", Object{}, Object{"6": Object{"decision": Object{"allowed": false, "reason": "Lane reservation exceeds this machine's budget"}}}), snapshot: Object{"groups": statusGroup("Running"),
			"lanes": Object{"qa": statusLaneRow("qa", "QA", "qa-plugin", 50, false, 0, 1, 2), "gone": func() Object {
				lane := statusLaneRow("gone", "gone", nil, 0, false, 0, 0, 0)
				lane["removed"] = true
				return lane
			}(), defaultLaneName: statusLaneRow(defaultLaneName, "Default", nil, 0, true, 0, 0, 0)},
			"plugins": []any{Object{"name": "qa-plugin", "loaded": true, "error": nil, "warning": "2 hook events were dropped because 4 hooks were already running", "lanes": []any{"qa"}}},
			"tasks": Object{
				"5":  statusLease("held", "qa", Object{"Running": Object{"start": "2026-10-29T09:59:01Z"}}, Object{"grantedAt": "2026-10-29T09:59:01Z", "renewedAt": "2026-10-29T10:00:00Z", "expiresAt": "2026-10-29T10:15:00Z", "meta": nil}),
				"6":  statusLease("queued", "qa", Object{"Queued": Object{}}, Object{"ownerAlive": nil}),
				"7":  statusLease("queued", "qa", Object{"Queued": Object{}}, Object{"owner": nil}),
				"8":  statusLease("released", "qa", Object{"Done": Object{"result": "Success", "end": "2026-10-29T10:03:00Z"}}, Object{"reason": "released"}),
				"9":  statusLease("expired", "qa", Object{"Done": Object{"result": "Success", "end": "2026-10-29T10:02:00Z"}}, Object{"reason": "ttl-expired"}),
				"10": statusLease("dropped", "qa", Object{"Done": Object{"result": "Success", "end": "2026-10-29T10:02:00Z"}}, Object{"reason": "owner-exited"}),
			}}},
		{name: "doneResults", consumer: true, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{
			"1": statusCommand("", Object{"Done": Object{"result": "Killed", "end": "2026-10-18T21:09:00Z"}}, 0),
			"2": statusCommand("", Object{"Done": Object{"result": "Errored", "end": "2026-10-18T21:09:00Z"}}, 0),
			"3": func() Object {
				task := statusCommand("", Object{"Done": Object{"result": "Success"}}, 0)
				delete(task, "created_at")
				task["label"] = "Line\nbreak <b>&</b>"
				return task
			}(),
			"4": statusCommand("", Object{"Paused": Object{}}, -3),
			"5": statusCommand("", Object{"Stashed": Object{}}, 0),
		}}},
		// Intake closed by a drain, and by a drain file that cannot be trusted. Both
		// add an optional key to queue; older consumers ignore it.
		{name: "draining", consumer: true, drain: Object{"until": "2099-01-01T00:00:00Z"}, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{"1": statusCommand(statusRunningToken, running, 0)}}},
		{name: "invalidDrainFile", consumer: true, drain: Object{"until": "tomorrow"}, snapshot: Object{"groups": statusGroup("Running"), "tasks": Object{}}},
		{name: "missingDefaultGroup", snapshot: Object{"groups": Object{}, "tasks": Object{"2": statusCommand(statusQueuedToken, queued, 0)}}},
	}
}

func prepareStatusScenario(t *testing.T, scenario statusScenario) *Gate {
	t.Helper()
	g := testGate(t)
	for _, value := range []string{statusRunningToken, statusQueuedToken} {
		if err := CacheDescription(g, value, Object{"project": "Example", "branch": "main", "directory": "/example/project", "title": "Fixture validation", "executable": "python3"}); err != nil {
			t.Fatal(err)
		}
	}
	for id, receipt := range scenario.receipts {
		mustWrite(t, g.ReceiptPath(id), receipt)
	}
	fakeQueue(t, g, scenario.snapshot)
	if scenario.drain != nil {
		mustWrite(t, drainPath(g), scenario.drain)
	}
	if scenario.mode != "" {
		mustWrite(t, filepath.Join(g.State, "scheduling.json"), Object{"mode": scenario.mode, "generation": "fixture-generation"})
	}
	if scenario.resources != nil {
		boot, err := BootIdentity()
		if err != nil {
			t.Fatal(err)
		}
		value := Object{"generation": "fixture-generation", "boot": boot, "sampledAt": resourceNow()}
		for key, field := range scenario.resources {
			value[key] = field
		}
		obj(value["host"])["sampledAt"] = resourceNow()
		mustWrite(t, filepath.Join(g.State, "resource-status.json"), value)
	}
	return g
}

func normalizeStatusBytes(g *Gate, body []byte) []byte {
	// json.Marshal escapes characters such as & in a temporary directory's path.
	escaped, err := json.Marshal(g.State)
	if err != nil {
		panic(err)
	}
	body = bytes.ReplaceAll(body, escaped[1:len(escaped)-1], []byte("/example/state"))
	body = bytes.ReplaceAll(body, []byte(g.State), []byte("/example/state"))
	if os.PathSeparator == '\\' {
		// The paths under the state directory keep their separators in the fixture, which is the Unix form.
		body = bytes.ReplaceAll(body, []byte(`/example/state\\logs\\`), []byte("/example/state/logs/"))
	}
	body = statusSampledAt.ReplaceAll(body, []byte(`"sampledAt":1792404000`))
	return statusUpdatedAt.ReplaceAll(body, []byte(`"updatedAt":"2026-10-18T19:44:39.127731+00:00"}`))
}

// renderStatusScenario returns the producer's exact bytes with only the clock
// and the private temporary root replaced.
func renderStatusScenario(t *testing.T, scenario statusScenario) []byte {
	t.Helper()
	g := prepareStatusScenario(t, scenario)
	data, err := StatusData(g)
	if err != nil {
		t.Fatalf("%s: %v", scenario.name, err)
	}
	body, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return normalizeStatusBytes(g, body)
}

func statusGoldenBytes(t *testing.T, value []byte) []byte {
	t.Helper()
	var output bytes.Buffer
	if err := json.Indent(&output, value, "", "  "); err != nil {
		t.Fatal(err)
	}
	output.WriteByte('\n')
	return output.Bytes()
}

// A Go-only edge state: every consumer rejects it, so it is not a shared fixture.
func TestStatusWithoutDefaultGroupReportsNullLimit(t *testing.T) {
	for _, scenario := range statusScenarios() {
		if scenario.name != "missingDefaultGroup" {
			continue
		}
		var status struct {
			Lanes []Object `json:"lanes"`
			Queue Object   `json:"queue"`
		}
		if err := json.Unmarshal(renderStatusScenario(t, scenario), &status); err != nil {
			t.Fatal(err)
		}
		if limit, present := status.Queue["limit"]; !present || limit != nil || status.Queue["status"] != "unknown" {
			t.Fatalf("queue without a default group: %v", status.Queue)
		}
		if concurrency, present := status.Lanes[0]["concurrency"]; !present || concurrency != nil {
			t.Fatalf("lane without a default group: %v", status.Lanes[0])
		}
		return
	}
	t.Fatal("missing scenario")
}

// The wire types must round-trip the golden exactly, or a consumer of the types
// would see less than `status --json` publishes.
func TestStatusContractRoundTripsThroughWireTypes(t *testing.T) {
	for _, scenario := range statusScenarios() {
		body := renderStatusScenario(t, scenario)
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		var snapshot wire.Snapshot
		if err := decoder.Decode(&snapshot); err != nil {
			t.Fatalf("%s: %v", scenario.name, err)
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil || !bytes.Equal(encoded, body) {
			t.Fatalf("%s did not round-trip (%v):\nbefore %s\nafter  %s", scenario.name, err, body, encoded)
		}
	}
}

func TestStatusContractGolden(t *testing.T) {
	files := map[string][]byte{}
	variants := map[string]json.RawMessage{}
	for _, scenario := range statusScenarios() {
		body := renderStatusScenario(t, scenario)
		switch {
		case scenario.golden != "":
			files[scenario.golden] = statusGoldenBytes(t, body)
		case scenario.name == "current":
			files[statusGoldenPath] = statusGoldenBytes(t, body)
		case scenario.consumer:
			variants[scenario.name] = body
		}
	}
	encoded, err := json.Marshal(variants)
	if err != nil {
		t.Fatal(err)
	}
	files[statusVariantsPath] = statusGoldenBytes(t, encoded)
	for path, want := range files {
		if *updateStatusContract {
			if err := os.WriteFile(path, want, 0644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale (%v). Regenerate it with: go test -p 2 ./internal/backend -run '^TestStatusContractGolden$' -update%s", path, err, firstDifference(got, want))
		}
	}
}

// firstDifference says where two fixtures part, so a stale fixture shows what changed.
func firstDifference(got, want []byte) string {
	at := 0
	for at < len(got) && at < len(want) && got[at] == want[at] {
		at++
	}
	window := func(b []byte) string { return string(b[max(0, at-60):min(len(b), at+60)]) }
	return fmt.Sprintf("\nfirst difference at byte %d (lengths %d and %d):\n got: %q\nwant: %q", at, len(got), len(want), window(got), window(want))
}
