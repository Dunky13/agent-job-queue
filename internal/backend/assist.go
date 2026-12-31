package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// Agent assist (spec section 8). The report leaves the Mac only after the app
// shows it and the operator clicks Send; the app, not this CLI, starts the
// harness. Everything here is a read: report, prepare and parse never change
// learning or settings.

const (
	assistReportGroups    = 40
	assistReportWorkloads = 10
	// AssistOutputLimit caps the harness output the app keeps and parse reads.
	AssistOutputLimit   = 1 << 20
	assistSuggestions   = 20
	assistSummaryLength = 2000
	assistTitleLength   = 120
	assistReasonLength  = 1000
)

// Script names common enough to say nothing about a project; others are pseudonymised.
var assistScripts = []string{"test", "build", "lint", "start", "check", "dev", "format", "fmt", "typecheck", "type-check", "clean", "install", "all", "ci", "verify", "coverage", "bench", "e2e", "test:unit", "test:e2e", "serve", "watch", "compile", "release", "dist", "preview"}

// Flag names common enough to say nothing about a project; others are pseudonymised.
var assistFlags = []string{"-race", "-count", "-run", "-short", "-cover", "-coverprofile", "-tags", "-bench", "-benchmem", "-timeout", "-parallel", "-failfast", "-trimpath", "-ldflags", "-gcflags", "-mod", "-json", "-shuffle",
	"--race", "--release", "--verbose", "--quiet", "--watch", "--coverage", "--no-cache", "--ci", "--debug", "--production", "--prod", "--dev", "--all", "--all-features", "--all-targets", "--workspace", "--locked", "--frozen", "--offline",
	"--fix", "--check", "--update", "--updateSnapshot", "--bail", "--runInBand", "--silent", "--parallel", "--headed", "--frozen-lockfile", "--recursive", "--filter", "--project", "--config", "--force", "--no-verify", "--help", "--version"}

var assistOperation = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)

// assistReportOf redacts learning and status into the report, plus the map from
// its short ids and feature pseudonyms to real ones. Only fields named here are copied, so arguments,
// paths, environment, executables and hog names cannot reach it.
func assistReportOf(store *ProfileStore, machine string, snapshot wire.Snapshot, settings wire.Settings, advice wire.Advice, names bool) (wire.AssistReport, map[string]wire.AssistTarget, map[string]wire.AssistWorkItem, map[string]string, error) {
	report := wire.AssistReport{Version: 1, Names: names, Advice: wire.AssistAdvice{Action: advice.Action, Limit: advice.Limit, OtherAppsPressure: advice.OtherAppsPressure, Reason: advice.Reason, Signals: advice.Signals}, Groups: []wire.AssistGroup{}, Hogs: []wire.AssistHog{}}
	report.Machine = wire.AssistMachine{HeadroomCPU: settings.HeadroomCPU, HeadroomMemory: settings.HeadroomMemory, Limit: snapshot.Queue.Limit, Mode: "fixed",
		Running: snapshot.Queue.Running, Waiting: snapshot.Queue.Waiting}
	if scheduler := snapshot.Scheduler; scheduler != nil {
		report.Machine.Mode, report.Machine.Brake, report.Machine.FloorOverHeadroom = scheduler.Mode, scheduler.Brake, scheduler.FloorOverHeadroom
		if host := scheduler.Host; host != nil {
			report.Machine.CPUCores, _ = host.CPUCores.Float64()
			report.Machine.MemoryBytes, _ = host.TotalMemoryBytes.Int64()
		}
		categories := map[string]*wire.AssistHog{}
		for _, hog := range scheduler.Hogs {
			sum := categories[hog.Category]
			if sum == nil {
				sum = &wire.AssistHog{Category: hog.Category}
				categories[hog.Category] = sum
			}
			sum.CPUCores += hog.CPUCores
			sum.MemoryBytes += hog.MemoryBytes
			sum.Processes += hog.Processes
		}
		for _, sum := range categories {
			report.Hogs = append(report.Hogs, *sum)
		}
		sort.Slice(report.Hogs, func(i, j int) bool { return report.Hogs[i].MemoryBytes > report.Hogs[j].MemoryBytes })
	}
	// The busiest groups: the catalog pages in label order, so read it whole and rank by runs.
	catalog, e := store.CatalogFiltered(0, 100, "", ProfileFilter{Machine: machine})
	for e == nil && len(catalog.Profiles) < catalog.Total {
		var page wire.Catalog
		page, e = store.CatalogFiltered(len(catalog.Profiles), 100, "", ProfileFilter{Machine: machine})
		if e == nil && (page.Revision != catalog.Revision || len(page.Profiles) == 0) {
			e = errors.New("Learning changed while the report was built; try again")
		}
		catalog.Profiles = append(catalog.Profiles, page.Profiles...)
	}
	if e != nil {
		return wire.AssistReport{}, nil, nil, nil, e
	}
	sort.SliceStable(catalog.Profiles, func(i, j int) bool {
		a, b := catalog.Profiles[i], catalog.Profiles[j]
		return a.SuccessCount+a.IncompleteCount > b.SuccessCount+b.IncompleteCount
	})
	catalog.Profiles = catalog.Profiles[:min(len(catalog.Profiles), assistReportGroups)]
	report.Revision = catalog.Revision
	groups, workloads := map[string]wire.AssistTarget{}, map[string]wire.AssistWorkItem{}
	projects, pseudonyms, counts := map[string]string{}, map[string]string{}, map[string]int{}
	pseudonym := func(project string) string {
		if names || project == "" {
			return project
		}
		if projects[project] == "" {
			projects[project] = fmt.Sprintf("project-%d", len(projects)+1)
		}
		return projects[project]
	}
	// Script features name make targets and package scripts, which can name anything.
	// Long flag names can name a customer or project too; single letters cannot.
	features := func(list []string) []string {
		result := []string{}
		for _, feature := range assistFeatures(list) {
			kind, name, _ := strings.Cut(feature, ":")
			common := map[string][]string{"script": assistScripts, "flag": assistFlags}[kind]
			if !names && common != nil && !slices.Contains(common, name) && !(kind == "flag" && len(name) == 2) {
				if pseudonyms[feature] == "" {
					counts[kind]++
					pseudonyms[feature] = fmt.Sprintf("%s:%s-%d", kind, kind, counts[kind])
				}
				feature = pseudonyms[feature]
			}
			result = append(result, feature)
		}
		return result
	}
	for i, profile := range catalog.Profiles {
		detail, e := store.Inspect(profile.ID, machine, ProfileDetailOptions{MemberLimit: assistReportWorkloads})
		if e != nil {
			return wire.AssistReport{}, nil, nil, nil, e
		}
		if detail.Revision != catalog.Revision {
			return wire.AssistReport{}, nil, nil, nil, errors.New("Learning changed while the report was built; try again")
		}
		short := fmt.Sprintf("g%d", i+1)
		group := wire.AssistGroup{ID: short, Label: profile.Label, Project: pseudonym(profile.Project), Tool: assistTool(profile.Tool), Operation: assistWord(profile.Operation),
			Confidence: profile.Confidence, SuccessCount: profile.SuccessCount, IncompleteCount: profile.IncompleteCount, PeakMemoryBytes: profile.PeakMemoryBytes, PeakCPUCores: profile.PeakCPUCores,
			MemoryFloorBytes: profile.MemoryFloorBytes, CPUFloorCores: profile.CPUFloorCores, SignificantFeatures: features(profile.SignificantFeatures),
			WorkloadCount: profile.MemberCount, Workloads: []wire.AssistWorkload{}}
		if !names {
			group.Label = fmt.Sprintf("group-%d", i+1)
		}
		groups[short] = wire.AssistTarget{ID: profile.ID, Label: profile.Label, Project: profile.Project, MemoryFloorBytes: profile.MemoryFloorBytes, CPUFloorCores: profile.CPUFloorCores}
		for _, member := range detail.Members {
			id := fmt.Sprintf("w%d", len(workloads)+1)
			workload := wire.AssistWorkload{ID: id, Label: member.Label, Features: features(member.Features), SuccessCount: member.Measurements.SuccessCount,
				IncompleteCount: member.Measurements.IncompleteCount, PeakMemoryBytes: member.Measurements.PeakMemoryBytes, PeakCPUCores: member.Measurements.PeakCPUCores}
			if !names {
				workload.Label = fmt.Sprintf("workload-%d", len(workloads)+1)
			}
			workloads[id] = wire.AssistWorkItem{Family: member.Family, Group: short, Label: member.Label}
			group.Workloads = append(group.Workloads, workload)
		}
		report.Groups = append(report.Groups, group)
	}
	real := map[string]string{}
	for feature, pseudonym := range pseudonyms {
		real[pseudonym] = feature
	}
	return report, groups, workloads, real, nil
}

func assistTool(tool string) string {
	if slices.Contains(wire.ProfileTools(), tool) {
		return tool
	}
	return "other"
}

func assistWord(word string) string {
	if assistOperation.MatchString(word) {
		return word
	}
	return "other"
}

// assistFeatures keeps only well-formed feature names, which hold no values.
func assistFeatures(features []string) []string {
	result := []string{}
	for _, feature := range features {
		if profileFeatureName.MatchString(feature) {
			result = append(result, feature)
		}
	}
	return result
}

// assistReport builds the report from the queue status, settings, stored advice
// without hog names, and learning on the controller's machine.
func assistReport(g *Gate, names bool) (wire.AssistReport, map[string]wire.AssistTarget, map[string]wire.AssistWorkItem, map[string]string, error) {
	snapshot, e := StatusData(g)
	if e != nil {
		return wire.AssistReport{}, nil, nil, nil, e
	}
	settings, e := LoadResourceSettings(g)
	if e != nil {
		return wire.AssistReport{}, nil, nil, nil, e
	}
	advice, _, e := storedAdvice(g)
	if e != nil {
		return wire.AssistReport{}, nil, nil, nil, e
	}
	store, e := NewProfileStore(g.State, true)
	if e != nil {
		return wire.AssistReport{}, nil, nil, nil, e
	}
	defer store.Close()
	machine, _, _ := learningController(g)
	return assistReportOf(store, machine, snapshot, settings.wire(), advice, names)
}

// assistPrompt is the exact stdin of a harness: fixed instructions, the output
// contract and the report.
func assistPrompt(report wire.AssistReport) (string, error) {
	data, e := json.MarshalIndent(report, "", "  ")
	if e != nil {
		return "", e
	}
	return fmt.Sprintf(`You are helping tune Agent Queue, a desktop queue that runs heavy developer jobs, such as builds and tests, for many parallel AI agents. It learns each workload's memory and CPU use and groups similar workloads so they share estimates. A parallel limit and a headroom (the share of memory and CPU kept free for other apps) bound how many jobs run at once.

Read the report below and suggest at most %d changes that would cut waiting, memory pressure or wrong estimates. Use only the short ids in the report. Do not use tools or read files; answer from the report alone. The operator reviews each suggestion and applies it by hand.

Answer with exactly one JSON object and nothing else:
{"version": 1, "summary": "...", "suggestions": [{"kind": "...", "title": "...", "rationale": "..."}]}

Each kind adds exactly these fields:
- merge: "groups": [from, into]. Two groups whose workloads behave alike share learning.
- split: "groups": [group], "workload": a workload id of that group. Separates a workload that behaves differently.
- label: "groups": [group], "label": a clearer name of 1 to %d characters.
- limit: "limit": the parallel limit, 1 to %d.
- headroom: "memoryPercent", "cpuPercent" or both, each %d to %d.
- pin: "groups": [group], "feature": a feature the report lists for that group or its workloads, "pin": "significant" to estimate runs with it apart, or "ignored" to let them share an estimate.
- note: no extra field. An observation for the operator.
A title has at most %d characters, a rationale %d and the summary %d.

Report:
%s
`, assistSuggestions, policy.MaxLabelLength, MaxParallel, headroomMin, headroomMax, assistTitleLength, assistReasonLength, assistSummaryLength, data), nil
}

// assistCommandOf resolves a runner's assist argv. A built-in preset finds its
// harness by name in the usual install directories, then PATH; a user command
// must name an existing executable file.
func assistCommandOf(runner integrationRunner) ([]string, bool, error) {
	if runner.assistPreset != nil {
		fixed := []string{"/usr/local/bin"}
		if runtime.GOOS == "darwin" {
			fixed = []string{"/opt/homebrew/bin", "/usr/local/bin"}
		}
		if runtime.GOOS == "windows" {
			fixed = nil // a Unix path is no place on Windows, and the message below must not name one
		}
		directories := append([]string{filepath.Join(integrationHome(), ".local/bin")}, fixed...)
		directories = append(directories, filepath.SplitList(os.Getenv("PATH"))...)
		// On Windows a program's file carries its extension; a script shim (claude.cmd) is not the harness, which the app starts without a shell.
		name := runner.ID
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		for _, directory := range directories {
			candidate := filepath.Join(directory, name)
			if filepath.IsAbs(directory) && assistExecutable(candidate) {
				return append([]string{candidate}, runner.assistPreset...), true, nil
			}
		}
		if runtime.GOOS == "windows" {
			return nil, true, fmt.Errorf("%s is not installed as %s in ~/.local/bin or PATH", runner.Name, name)
		}
		return nil, true, fmt.Errorf("%s is not installed in %s or PATH", runner.Name, strings.Join(append([]string{"~/.local/bin"}, fixed...), ", "))
	}
	if runner.AssistCommand == nil {
		return nil, false, fmt.Errorf("%s has no assistCommand", runner.Name)
	}
	if !assistExecutable(runner.AssistCommand[0]) {
		return nil, false, fmt.Errorf("%s's assistCommand executable %s is not an executable file", runner.Name, runner.AssistCommand[0])
	}
	// The name check again, through symlinks such as /usr/local/bin/x -> /bin/zsh.
	if target, e := filepath.EvalSymlinks(runner.AssistCommand[0]); e != nil || validAssistCommand([]string{target}) != nil {
		return nil, false, fmt.Errorf("%s's assistCommand must run the harness directly, not through a shell or launcher", runner.Name)
	}
	return slices.Clone(runner.AssistCommand), false, nil
}

func assistExecutable(path string) bool {
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() {
		return false
	}
	// Windows has no execute bit (its files report 0666): a program is a file named .exe, and the app starts only a program.
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return info.Mode().Perm()&0o111 != 0
}

// assistPrepare is what the app shows in the consent sheet before Send.
func assistPrepare(g *Gate, runnerID string, names bool) (wire.AssistPrepared, error) {
	runners, registryErr := integrationRunners()
	prepared := wire.AssistPrepared{Runners: []wire.AssistRunner{}}
	for _, runner := range runners {
		command, preset, e := assistCommandOf(runner)
		if e != nil {
			continue
		}
		prepared.Runners = append(prepared.Runners, wire.AssistRunner{ID: runner.ID, Name: runner.Name})
		if prepared.Runner == "" && (runnerID == "" || runner.ID == runnerID) {
			prepared.Command, prepared.Preset, prepared.Runner = command, preset, runner.ID
		}
	}
	if prepared.Runner == "" {
		if runnerID != "" {
			runner, e := integrationLookup(runnerID)
			if e != nil {
				return wire.AssistPrepared{}, e
			}
			_, _, e = assistCommandOf(runner)
			return wire.AssistPrepared{}, e
		}
		if registryErr != nil {
			return wire.AssistPrepared{}, registryErr
		}
		return wire.AssistPrepared{}, errors.New("No harness can answer Ask agent: install Claude Code or Codex, or add an assistCommand to a runners.json entry")
	}
	report, groups, workloads, features, e := assistReport(g, names)
	if e != nil {
		return wire.AssistPrepared{}, e
	}
	prompt, e := assistPrompt(report)
	if e != nil {
		return wire.AssistPrepared{}, e
	}
	prepared.Prompt, prepared.Revision, prepared.Groups, prepared.Workloads, prepared.Machine, prepared.Features = prompt, report.Revision, groups, workloads, report.Machine, features
	return prepared, nil
}

var (
	assistGroupID    = regexp.MustCompile(`^g[1-9][0-9]{0,3}$`)
	assistWorkloadID = regexp.MustCompile(`^w[1-9][0-9]{0,4}$`)
	// A flag pseudonym has no dash, so it is not a feature name.
	assistFlagPseudonym = regexp.MustCompile(`^flag:flag-[1-9][0-9]{0,4}$`)
	// A code fence opens and closes at the start of a line.
	assistFence = regexp.MustCompile("(?ms)^[ \t]*```[A-Za-z0-9]*[ \t]*\r?\n(.*?)^[ \t]*```")
)

// assistPayload finds the answer's JSON object: the last fenced block holding
// one, else the only object in the text.
func assistPayload(raw []byte) ([]byte, error) {
	blocks := assistFence.FindAllSubmatch(raw, -1)
	for i := len(blocks) - 1; i >= 0; i-- {
		if block := bytes.TrimSpace(blocks[i][1]); bytes.HasPrefix(block, []byte("{")) {
			return block, nil
		}
	}
	var objects []json.RawMessage
	// Failures are capped so a pathological answer cannot take quadratic time.
	for at, failures := 0, 0; len(objects) < 2 && failures < 100; {
		start := bytes.IndexByte(raw[at:], '{')
		if start < 0 {
			break
		}
		at += start
		var object json.RawMessage
		decoder := json.NewDecoder(bytes.NewReader(raw[at:]))
		if decoder.Decode(&object) != nil {
			at, failures = at+1, failures+1
			continue
		}
		objects = append(objects, object)
		at += int(decoder.InputOffset())
	}
	if len(objects) != 1 {
		return nil, errors.New("The answer must hold exactly one suggestion JSON object")
	}
	return objects[0], nil
}

// ParseAssistOutput reads a harness's answer. Text around the one JSON object
// is ignored; the object is decoded strictly, with no unknown fields, and each
// suggestion holds exactly its kind's fields within the limits.
func ParseAssistOutput(raw []byte) (wire.AssistResult, error) {
	if len(raw) > AssistOutputLimit {
		return wire.AssistResult{}, fmt.Errorf("The answer exceeds the %d KiB limit", AssistOutputLimit/1024)
	}
	payload, e := assistPayload(raw)
	if e != nil {
		return wire.AssistResult{}, e
	}
	var result wire.AssistResult
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if e := decoder.Decode(&result); e != nil {
		return wire.AssistResult{}, fmt.Errorf("The answer is not the suggestion JSON: %v", e)
	}
	if _, e := decoder.Token(); e != io.EOF {
		return wire.AssistResult{}, errors.New("The answer has data after its JSON object")
	}
	if result.Version != 1 || result.Suggestions == nil {
		return wire.AssistResult{}, errors.New(`The answer needs "version": 1 and a "suggestions" list`)
	}
	if !assistText(result.Summary, 0, assistSummaryLength, true) {
		return wire.AssistResult{}, fmt.Errorf("The summary must be plain text of at most %d characters", assistSummaryLength)
	}
	if len(result.Suggestions) > assistSuggestions {
		return wire.AssistResult{}, fmt.Errorf("The answer has more than %d suggestions", assistSuggestions)
	}
	for i, suggestion := range result.Suggestions {
		if e := assistValid(suggestion); e != nil {
			return wire.AssistResult{}, fmt.Errorf("Suggestion %d: %v", i+1, e)
		}
	}
	return result, nil
}

// assistText accepts printable text of a bounded length; multiline allows newlines.
func assistText(value string, least, most int, multiline bool) bool {
	n := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && n >= least && n <= most && strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) && !(multiline && r == '\n') }) < 0
}

func assistValid(s wire.AssistSuggestion) error {
	if !assistText(s.Title, 1, assistTitleLength, false) {
		return fmt.Errorf("the title must be 1 to %d printable characters", assistTitleLength)
	}
	if !assistText(s.Rationale, 1, assistReasonLength, true) {
		return fmt.Errorf("the rationale must be 1 to %d characters of plain text", assistReasonLength)
	}
	for _, group := range s.Groups {
		if !assistGroupID.MatchString(group) {
			return fmt.Errorf("%q is not a group id from the report", group)
		}
	}
	if s.Workload != "" && !assistWorkloadID.MatchString(s.Workload) {
		return fmt.Errorf("%q is not a workload id from the report", s.Workload)
	}
	// Which of the optional fields each kind requires; the rest must be absent.
	has := map[string]bool{"groups": len(s.Groups) > 0, "workload": s.Workload != "", "label": s.Label != "", "limit": s.Limit != 0, "memoryPercent": s.MemoryPercent != 0, "cpuPercent": s.CPUPercent != 0, "feature": s.Feature != "", "pin": s.Pin != ""}
	allowed := map[string][]string{"merge": {"groups"}, "split": {"groups", "workload"}, "label": {"groups", "label"}, "limit": {"limit"}, "headroom": {"memoryPercent", "cpuPercent"}, "pin": {"groups", "feature", "pin"}, "note": {}}
	fields, ok := allowed[s.Kind]
	if !ok {
		return fmt.Errorf("unknown kind %q", s.Kind)
	}
	for field, present := range has {
		if present && !slices.Contains(fields, field) {
			return fmt.Errorf("a %s suggestion cannot have %s", s.Kind, field)
		}
	}
	switch s.Kind {
	case "merge":
		if len(s.Groups) != 2 || s.Groups[0] == s.Groups[1] {
			return errors.New("a merge names two different groups")
		}
	case "split":
		if len(s.Groups) != 1 || s.Workload == "" {
			return errors.New("a split names one group and one of its workloads")
		}
	case "label":
		if label := strings.TrimSpace(s.Label); len(s.Groups) != 1 || label != s.Label || !assistText(label, 1, assistTitleLength, false) {
			return fmt.Errorf("a label names one group and a name of 1 to %d printable characters", assistTitleLength)
		}
	case "pin":
		if len(s.Groups) != 1 || !profileFeatureName.MatchString(s.Feature) && !assistFlagPseudonym.MatchString(s.Feature) || s.Pin != pinSignificant && s.Pin != pinIgnored {
			return errors.New(`a pin names one group, one of its features and "significant" or "ignored"`)
		}
	case "limit":
		if ValidateLimit(s.Limit) != nil {
			return fmt.Errorf("a limit is from 1 to %d", MaxParallel)
		}
	case "headroom":
		if (s.MemoryPercent == 0 && s.CPUPercent == 0) || (s.MemoryPercent != 0 && !validHeadroom(s.MemoryPercent)) || (s.CPUPercent != 0 && !validHeadroom(s.CPUPercent)) {
			return fmt.Errorf("a headroom sets memoryPercent, cpuPercent or both, each %d to %d", headroomMin, headroomMax)
		}
	}
	return nil
}

// AssistMain runs `agent-heavy assist report|prepare|parse`.
func AssistMain(g *Gate, args []string, stdout io.Writer) error {
	usage := usageError("Usage: agent-heavy assist report [--json] [--names] | prepare [--runner ID] [--names] --json | parse FILE --json")
	if len(args) == 0 {
		return usage
	}
	jsonOutput, names, runner, file := false, false, "", ""
	for i := 1; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--json" && !jsonOutput:
			jsonOutput = true
		case arg == "--names" && !names && args[0] != "parse":
			names = true
		case arg == "--runner" && runner == "" && args[0] == "prepare" && i+1 < len(args):
			i++
			runner = args[i]
		case args[0] == "parse" && file == "" && !strings.HasPrefix(arg, "-"):
			file = arg
		default:
			return usage
		}
	}
	encode := func(value any) error { return json.NewEncoder(stdout).Encode(value) }
	switch args[0] {
	case "report":
		report, _, _, _, e := assistReport(g, names)
		if e != nil {
			return e
		}
		if jsonOutput {
			return encode(report)
		}
		return assistReportText(stdout, report)
	case "prepare":
		if !jsonOutput {
			return usage
		}
		prepared, e := assistPrepare(g, runner, names)
		if e != nil {
			return e
		}
		return encode(prepared)
	case "parse":
		if !jsonOutput || file == "" {
			return usage
		}
		handle, e := os.Open(file)
		if e != nil {
			return e
		}
		defer handle.Close()
		raw, e := io.ReadAll(io.LimitReader(handle, AssistOutputLimit+1))
		if e != nil {
			return e
		}
		result, e := ParseAssistOutput(raw)
		if e != nil {
			return e
		}
		return encode(result)
	}
	return usage
}

// assistReportText is the report for a person or an agent reading a terminal.
func assistReportText(w io.Writer, r wire.AssistReport) error {
	var b strings.Builder
	limit := "none"
	if r.Machine.Limit != nil {
		limit = fmt.Sprint(*r.Machine.Limit)
	}
	size := "unknown size (resource controller unavailable)"
	if r.Machine.CPUCores > 0 {
		size = fmt.Sprintf("%.0f cores, %.1f GiB", r.Machine.CPUCores, float64(r.Machine.MemoryBytes)/float64(GiB))
	}
	fmt.Fprintf(&b, "Machine: %s; %s scheduling, limit %s, headroom %d%% memory and %d%% CPU\n", size, r.Machine.Mode, limit, r.Machine.HeadroomMemory, r.Machine.HeadroomCPU)
	fmt.Fprintf(&b, "Queue: %d running, %d waiting", r.Machine.Running, r.Machine.Waiting)
	if r.Machine.Brake != nil && r.Machine.Brake.Engaged {
		fmt.Fprintf(&b, "; swap brake on: %s", r.Machine.Brake.Reason)
	}
	if r.Machine.FloorOverHeadroom {
		b.WriteString("; the jobs the limit guarantees use more than the headroom allows")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "Advice: %s\n", r.Advice.Reason)
	for _, hog := range r.Hogs {
		fmt.Fprintf(&b, "Using the most: %s %.1f GiB, %.1f cores, %d processes\n", hog.Category, float64(hog.MemoryBytes)/float64(GiB), hog.CPUCores, hog.Processes)
	}
	fmt.Fprintf(&b, "Learning revision %d, %d groups\n", r.Revision, len(r.Groups))
	for _, group := range r.Groups {
		fmt.Fprintf(&b, "%s %s (%s, %s %s): %d runs, %d incomplete, peak %.1f GiB and %.1f cores, %s confidence", group.ID, group.Label, group.Project, group.Tool, group.Operation, group.SuccessCount, group.IncompleteCount, float64(group.PeakMemoryBytes)/float64(GiB), group.PeakCPUCores, group.Confidence)
		if group.MemoryFloorBytes != nil {
			fmt.Fprintf(&b, ", minimum %.1f GiB", float64(*group.MemoryFloorBytes)/float64(GiB))
		}
		if group.CPUFloorCores != nil {
			fmt.Fprintf(&b, ", minimum %.1f cores", *group.CPUFloorCores)
		}
		if len(group.SignificantFeatures) > 0 {
			fmt.Fprintf(&b, ", significant %s", strings.Join(group.SignificantFeatures, " "))
		}
		b.WriteString("\n")
		for _, workload := range group.Workloads {
			fmt.Fprintf(&b, "  %s %s: %d runs, %d incomplete, peak %.1f GiB %s\n", workload.ID, workload.Label, workload.SuccessCount, workload.IncompleteCount, float64(workload.PeakMemoryBytes)/float64(GiB), strings.Join(workload.Features, " "))
		}
	}
	_, e := io.WriteString(w, b.String())
	return e
}

// SystemMain prints `agent-heavy system --json`: what an agent session needs to
// see how the Mac and the queue are doing.
func SystemMain(g *Gate, args []string, stdout io.Writer) error {
	if len(args) != 1 || args[0] != "--json" {
		return usageError("Usage: agent-heavy system --json")
	}
	snapshot, e := StatusData(g)
	if e != nil {
		return e
	}
	settings, e := LoadResourceSettings(g)
	if e != nil {
		return e
	}
	advice, hogs, e := storedAdvice(g)
	if e != nil {
		return e
	}
	return json.NewEncoder(stdout).Encode(wire.System{Advice: nameHogs(advice, hogs), Queue: withoutActions(snapshot.Queue), Scheduler: snapshot.Scheduler, Settings: settings.wire()})
}

// withoutActions leaves the dashboard's controls out of what an agent reads.
func withoutActions(queue wire.Queue) wire.Queue {
	queue.Actions = wire.QueueActions{}
	return queue
}
