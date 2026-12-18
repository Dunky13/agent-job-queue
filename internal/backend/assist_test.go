//go:build unix

package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// assistSecretStore seeds learning whose titles, projects, executables and
// labels carry secrets, the way an argv, a path, a username and an environment
// value can reach a job's description.
func assistSecretStore(t *testing.T) *ProfileStore {
	t.Helper()
	store := fixtureProfileStore(t)
	identities := []Object{
		observeClassified(t, store, "deploy", "acme-secret-project", "deploy --token=sk-ARGVSECRET /Volumes/alice/private/repo", "alice-secret-tool", "/Volumes/alice/private/repo"),
		observeClassified(t, store, "tests", "acme-secret-project", "go test ./... AWS_SECRET_ACCESS_KEY=ENVSECRET", "go", "/Volumes/alice/private/repo"),
		observeClassified(t, store, "build", "other-private-repo", "pnpm build --password hunter2", "pnpm", "/srv/bob/work"),
	}
	// A make target and a package run script become script features.
	features := [][]string{{"script:acme-secret-project", "flag:-race", "flag:--customer-acme", "flag:-v"}, {"script:deploy-alice-prod", "script:test"}, {"script:build"}}
	for i, identity := range identities {
		for run := 0; run < i+2; run++ {
			metrics := Object{"memoryBytes": (i + 1) * GiB, "cpuCores": 1.0, "cpuSeconds": 10.0, "durationSeconds": 10, "sampledAt": 1_790_000_000 + float64(run), "features": features[i]}
			if e := store.Record("assist-"+text(identity["family"])+string(rune('a'+run)), identity, "fixture-machine", metrics, true, profileZero()); e != nil {
				t.Fatal(e)
			}
		}
	}
	revision, e := store.Revision()
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Edit(matchID(t, store, identities[2]), revision, "label-LABELSECRET", nil, nil); e != nil {
		t.Fatal(e)
	}
	return store
}

func assistSnapshot() wire.Snapshot {
	limit := 3
	return wire.Snapshot{Queue: wire.Queue{Limit: &limit}, Scheduler: &wire.Scheduler{Mode: "adaptive",
		Host: &wire.Host{CPUCores: "10", TotalMemoryBytes: json.Number("34359738368"), Machine: "alice-macbook"},
		Hogs: []wire.Hog{{Category: "ides", Name: "alice-secret-app", MemoryBytes: 3 * GiB, CPUCores: 1, Processes: 4},
			{Category: "ides", Name: "/Volumes/alice/Applications/Editor.app", MemoryBytes: GiB, Processes: 1}}}}
}

func TestAssistReportRedactsSecrets(t *testing.T) {
	store := assistSecretStore(t)
	advice := wire.Advice{Action: "keep", Reason: "The limit fits."}
	secrets := []string{"ARGVSECRET", "ENVSECRET", "AWS_SECRET", "hunter2", "/Volumes", "alice", "bob", "/srv", "secret-tool", "private", "acme-secret-project", "other-private-repo", "LABELSECRET", "deploy-alice-prod", "customer-acme", "alice-secret-app", "Editor.app", "alice-macbook"}
	// Names reveal projects and labels, which the operator sees before sending, and nothing else.
	revealed := []string{"deploy-alice-prod", "customer-acme", "acme-secret-project", "other-private-repo", "LABELSECRET", "ARGVSECRET", "ENVSECRET", "AWS_SECRET", "hunter2", "/Volumes", "alice", "private", "bob", "/srv"}
	longHash := regexp.MustCompile(`[0-9a-f]{9,}`)
	for _, names := range []bool{false, true} {
		report, groups, workloads, _, e := assistReportOf(store, "fixture-machine", assistSnapshot(), wire.Settings{HeadroomCPU: 10, HeadroomMemory: 20}, advice, names)
		if e != nil {
			t.Fatal(e)
		}
		prompt, e := assistPrompt(report)
		if e != nil {
			t.Fatal(e)
		}
		var text bytes.Buffer
		if e = assistReportText(&text, report); e != nil {
			t.Fatal(e)
		}
		for name, output := range map[string]string{"prompt": prompt, "text": text.String()} {
			for _, secret := range secrets {
				if strings.Contains(output, secret) && !(names && slices.Contains(revealed, secret)) {
					t.Errorf("names=%v: %s leaks %q:\n%s", names, name, secret, output)
				}
			}
			for _, hash := range longHash.FindAllString(output, -1) {
				if strings.ContainsAny(hash, "abcdef") {
					t.Errorf("names=%v: %s holds a long hash %s", names, name, hash)
				}
			}
		}
		if len(report.Groups) != 3 || len(groups) != 3 || len(workloads) != 3 || report.Machine.MemoryBytes != 32*GiB || report.Machine.Mode != "adaptive" || *report.Machine.Limit != 3 {
			t.Fatalf("report lost data: %+v", report)
		}
		var scripts []string
		for _, group := range report.Groups {
			for _, workload := range group.Workloads {
				scripts = append(scripts, workload.Features...)
			}
		}
		if want := []string{"script:build", "script:script-1", "script:test", "script:script-2", "flag:-race", "flag:flag-1", "flag:-v"}; !names && !slices.Equal(scripts, want) {
			t.Fatalf("script features: got %v, want %v", scripts, want)
		}
		if report.Groups[0].SuccessCount != 4 || report.Groups[2].SuccessCount != 2 {
			t.Fatalf("groups are not ranked by runs: %+v", report.Groups)
		}
		if len(report.Hogs) != 1 || report.Hogs[0] != (wire.AssistHog{Category: "ides", MemoryBytes: 4 * GiB, CPUCores: 1, Processes: 5}) {
			t.Fatalf("hogs are not summed by category: %+v", report.Hogs)
		}
		for short, target := range groups {
			if !assistGroupID.MatchString(short) || profileID(target.ID) != nil {
				t.Fatalf("group map %s -> %+v", short, target)
			}
		}
		for short, item := range workloads {
			if !assistWorkloadID.MatchString(short) || groups[item.Group].ID == "" || profileID(item.Family) != nil {
				t.Fatalf("workload map %s -> %+v", short, item)
			}
		}
		if !names && (report.Groups[0].Label != "group-1" || report.Groups[0].Workloads[0].Label != "workload-1" || !strings.HasPrefix(report.Groups[0].Project, "project-")) {
			t.Fatalf("pseudonyms missing: %+v", report.Groups[0])
		}
		if names && !strings.Contains(prompt, "label-LABELSECRET") {
			t.Fatal("names did not reveal the label")
		}
		if !strings.Contains(prompt, `{"version": 1, "summary"`) {
			t.Fatal("the prompt lacks the output contract")
		}
	}
}

func TestAssistReportTextState(t *testing.T) {
	limit, floor := 2, int64(3*GiB)
	report := wire.AssistReport{Machine: wire.AssistMachine{Mode: "adaptive", Limit: &limit, Running: 2, Waiting: 5, FloorOverHeadroom: true, Brake: &wire.Brake{Engaged: true, Reason: "Swapping hard"}},
		Groups: []wire.AssistGroup{{ID: "g1", Label: "group-1", IncompleteCount: 3, MemoryFloorBytes: &floor, SignificantFeatures: []string{"flag:-race"}}}}
	var out bytes.Buffer
	if e := assistReportText(&out, report); e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"unknown size", "2 running, 5 waiting", "swap brake on: Swapping hard", "more than the headroom", "3 incomplete", "minimum 3.0 GiB", "significant flag:-race"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text report lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Mac: 0 cores") {
		t.Errorf("an unavailable controller reads as a zero-core Mac:\n%s", out.String())
	}
}

func TestAssistToolKeepsTheLearningVocabulary(t *testing.T) {
	for _, tool := range []string{"javascript", "swift", "shell", "go", "docker", "xcode"} {
		if got := assistTool(tool); got != tool {
			t.Errorf("%s reported as %s", tool, got)
		}
	}
	if got := assistTool("curl"); got != "other" {
		t.Error("an unknown tool reached the report:", got)
	}
}

func TestAssistParse(t *testing.T) {
	valid := `{"version":1,"summary":"Two groups look alike.","suggestions":[
		{"kind":"merge","title":"Share","rationale":"Same peak.","groups":["g1","g2"]},
		{"kind":"split","title":"Separate","rationale":"Uses more.","groups":["g1"],"workload":"w3"},
		{"kind":"label","title":"Rename","rationale":"Clearer.","groups":["g2"],"label":"Go tests"},
		{"kind":"limit","title":"Lower","rationale":"Pressure.","limit":2},
		{"kind":"headroom","title":"Keep more","rationale":"Swap.","memoryPercent":25},
		{"kind":"note","title":"<b>Browser</b>","rationale":"Line one\nline two."}]}`
	result, e := ParseAssistOutput([]byte(valid))
	if e != nil || len(result.Suggestions) != 6 || result.Suggestions[1].Workload != "w3" || result.Suggestions[5].Title != "<b>Browser</b>" {
		t.Fatalf("valid answer: %v %+v", e, result)
	}
	fenced := "Here you go:\n```json\n{\"version\":1,\"summary\":\"old\",\"suggestions\":[]}\n```\nBetter:\n```json\n" + valid + "\n```\nDone."
	if result, e = ParseAssistOutput([]byte(fenced)); e != nil || result.Summary != "Two groups look alike." {
		t.Fatalf("the last fenced block must win: %v %+v", e, result)
	}
	answer := `{"version":1,"summary":"ok","suggestions":[{"kind":"note","title":"T","rationale":"Use {braces}.","groups":[]}]}`
	for name, raw := range map[string]string{
		"prose before":      "Here is my answer {as asked}:\n" + answer,
		"text after":        answer + "\nHope this helps.",
		"bare fence":        "```\n" + answer + "\n```",
		"uppercase fence":   "```JSON\n" + answer + "\n```\nDone.",
		"fence after shell": "```sh\necho {}\n```\n```json\n" + answer + "\n```",
		"unclosed fence":    "```json\n" + answer,
	} {
		if result, e = ParseAssistOutput([]byte(raw)); e != nil || result.Summary != "ok" {
			t.Errorf("%s: %v %+v", name, e, result)
		}
	}
	pin := `{"version":1,"summary":"","suggestions":[{"kind":"pin","title":"T","rationale":"R","groups":["g1"],"feature":"flag:flag-2","pin":"ignored"},{"kind":"pin","title":"T","rationale":"R","groups":["g1"],"feature":"flag:-race","pin":"significant","workload":""}]}`
	if result, e = ParseAssistOutput([]byte(pin)); e != nil || result.Suggestions[0].Feature != "flag:flag-2" || result.Suggestions[1].Pin != pinSignificant {
		t.Fatalf("pin answer: %v %+v", e, result)
	}
	suggestion := func(fields string) string {
		return `{"version":1,"summary":"","suggestions":[{"title":"T","rationale":"R",` + fields + `}]}`
	}
	for _, fields := range []string{`"kind":"note"`, `"kind":"limit","limit":2`, `"kind":"headroom","memoryPercent":20`} {
		if _, e := ParseAssistOutput([]byte(suggestion(fields + `,"groups":[]`))); e != nil {
			t.Errorf("an empty list refused %s: %v", fields, e)
		}
	}
	for name, raw := range map[string]string{
		"empty":            ``,
		"prose":            `I suggest merging g1 and g2.`,
		"invalid json":     `{"version":1,`,
		"unclosed fence":   "```json\n{}",
		"trailing":         valid + ` {}`,
		"unknown field":    `{"version":1,"summary":"","suggestions":[],"apply":true}`,
		"unknown nested":   suggestion(`"kind":"note","command":"rm -rf ~"`),
		"version":          `{"version":2,"summary":"","suggestions":[]}`,
		"null suggestions": `{"version":1,"summary":"","suggestions":null}`,
		"too many":         `{"version":1,"summary":"","suggestions":[` + strings.Repeat(`{"kind":"note","title":"T","rationale":"R"},`, 20) + `{"kind":"note","title":"T","rationale":"R"}]}`,
		"long summary":     `{"version":1,"summary":"` + strings.Repeat("s", 2001) + `","suggestions":[]}`,
		"control summary":  `{"version":1,"summary":"\u001b[2J","suggestions":[]}`,
		"unknown kind":     suggestion(`"kind":"shell"`),
		"no title":         `{"version":1,"summary":"","suggestions":[{"kind":"note","title":"","rationale":"R"}]}`,
		"multiline title":  `{"version":1,"summary":"","suggestions":[{"kind":"note","title":"a\nb","rationale":"R"}]}`,
		"long rationale":   `{"version":1,"summary":"","suggestions":[{"kind":"note","title":"T","rationale":"` + strings.Repeat("r", 1001) + `"}]}`,
		"note with limit":  suggestion(`"kind":"note","limit":2`),
		"merge one":        suggestion(`"kind":"merge","groups":["g1"]`),
		"merge same":       suggestion(`"kind":"merge","groups":["g1","g1"]`),
		"merge real id":    suggestion(`"kind":"merge","groups":["g1","` + strings.Repeat("a", 64) + `"]`),
		"merge label":      suggestion(`"kind":"merge","groups":["g1","g2"],"label":"x"`),
		"split no work":    suggestion(`"kind":"split","groups":["g1"]`),
		"split bad work":   suggestion(`"kind":"split","groups":["g1"],"workload":"../w1"`),
		"label empty":      suggestion(`"kind":"label","groups":["g1"],"label":" "`),
		"label padded":     suggestion(`"kind":"label","groups":["g1"],"label":" x"`),
		"label long":       suggestion(`"kind":"label","groups":["g1"],"label":"` + strings.Repeat("l", 121) + `"`),
		"limit zero":       suggestion(`"kind":"limit"`),
		"limit high":       suggestion(`"kind":"limit","limit":99`),
		"limit negative":   suggestion(`"kind":"limit","limit":-1`),
		"headroom none":    suggestion(`"kind":"headroom"`),
		"headroom high":    suggestion(`"kind":"headroom","cpuPercent":90`),
		"headroom groups":  suggestion(`"kind":"headroom","memoryPercent":20,"groups":["g1"]`),
		"two objects":      "{}\n" + valid,
		"two in a fence":   "```json\n" + valid + " {}\n```",
		"merge none":       suggestion(`"kind":"merge","groups":[]`),
		"note groups":      suggestion(`"kind":"note","groups":["g1"]`),
		"limit groups":     suggestion(`"kind":"limit","limit":2,"groups":["g1"]`),
		"pin no feature":   suggestion(`"kind":"pin","groups":["g1"],"pin":"ignored"`),
		"pin bad feature":  suggestion(`"kind":"pin","groups":["g1"],"feature":"--token=abc","pin":"ignored"`),
		"pin bad value":    suggestion(`"kind":"pin","groups":["g1"],"feature":"flag:-race","pin":"maybe"`),
		"pin two groups":   suggestion(`"kind":"pin","groups":["g1","g2"],"feature":"flag:-race","pin":"ignored"`),
		"note with pin":    suggestion(`"kind":"note","pin":"ignored"`),
	} {
		if _, e := ParseAssistOutput([]byte(raw)); e == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
	if _, e := ParseAssistOutput(bytes.Repeat([]byte(" "), AssistOutputLimit+1)); e == nil || !strings.Contains(e.Error(), "limit") {
		t.Fatalf("oversized answer: %v", e)
	}
}

func TestAssistParseCommandReadsAFile(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	path := filepath.Join(t.TempDir(), "answer.txt")
	if e := os.WriteFile(path, []byte("```json\n{\"version\":1,\"summary\":\"ok\",\"suggestions\":[]}\n```"), 0o600); e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	if e := AssistMain(g, []string{"parse", path, "--json"}, &out); e != nil || strings.TrimSpace(out.String()) != `{"suggestions":[],"summary":"ok","version":1}` {
		t.Fatalf("parse: %v %s", e, out.String())
	}
	for _, args := range [][]string{{"parse", path}, {"parse", "--json"}, {"parse", path, "--names", "--json"}, {"prepare"}, {"run"}, {"report", "--yes"}, {}} {
		if e := AssistMain(g, args, &out); e == nil || !strings.HasPrefix(e.Error(), "Usage:") {
			t.Errorf("%v: %v", args, e)
		}
	}
}

func TestAssistCommands(t *testing.T) {
	f := integrationTestFixture(t)
	bin := filepath.Join(f.home, ".local/bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	fake := filepath.Join(bin, "claude")
	if e := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	claude, _ := integrationLookup("claude")
	command, preset, e := assistCommandOf(claude)
	if e != nil || !preset || command[0] != fake || !slices.Equal(command[1:], claude.assistPreset) || !slices.Contains(command, "--tools") || command[slices.Index(command, "--tools")+1] != "" {
		t.Fatalf("claude preset: %v %v %v", e, preset, command)
	}
	if !slices.Contains(command, "--safe-mode") {
		t.Fatalf("claude preset loads customizations: %v", command)
	}
	codex, _ := integrationLookup("codex")
	for _, feature := range []string{"shell_tool", "unified_exec", "code_mode_host", "view_image", "image_generation", "apps", "plugins", "multi_agent", "memories", "hooks", "skill_search", "tool_suggest", "remote_plugin", "in_app_local_automation", "workspace_dependencies", "browser_use_external"} {
		if i := slices.Index(codex.assistPreset, feature); i < 1 || codex.assistPreset[i-1] != "--disable" {
			t.Fatalf("codex preset leaves %s on: %v", feature, codex.assistPreset)
		}
	}
	if !slices.Contains(codex.assistPreset, "read-only") || codex.assistPreset[len(codex.assistPreset)-1] != "-" {
		t.Fatalf("codex preset: %v", codex.assistPreset)
	}
	// A user command is argv: shell syntax in an argument stays a literal argument.
	harness := filepath.Join(f.home, "harness")
	if e := os.WriteFile(harness, []byte("#!/bin/sh\nexit 0\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	entry := `[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","assistCommand":["` + harness + `","--prompt","$(rm -rf ~); echo pwned"]}]`
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(entry))
	gemini, e := integrationLookup("gemini")
	if e != nil {
		t.Fatal(e)
	}
	if command, preset, e = assistCommandOf(gemini); e != nil || preset || !slices.Equal(command, []string{harness, "--prompt", "$(rm -rf ~); echo pwned"}) {
		t.Fatalf("user command: %v %v %v", e, preset, command)
	}
	if e = os.Chmod(harness, 0o600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = assistCommandOf(gemini); e == nil {
		t.Fatal("a non-executable assist command was accepted")
	}
	// A symlink to a shell is still a shell.
	disguised := filepath.Join(f.home, "my-harness")
	if e = os.Symlink("/bin/bash", disguised); e != nil {
		t.Fatal(e)
	}
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","assistCommand":["`+disguised+`","-c","x"]}]`))
	if gemini, e = integrationLookup("gemini"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = assistCommandOf(gemini); e == nil || !strings.Contains(e.Error(), "shell") {
		t.Fatalf("a symlinked shell was accepted: %v", e)
	}
}

// TestAssistContractGolden writes the prepare and parse output the Swift tests decode.
func TestAssistContractGolden(t *testing.T) {
	report, groups, workloads, features, e := assistReportOf(assistSecretStore(t), "fixture-machine", assistSnapshot(), wire.Settings{HeadroomCPU: 10, HeadroomMemory: 20}, wire.Advice{Action: "keep", Reason: "The limit fits."}, false)
	if e != nil {
		t.Fatal(e)
	}
	prompt, e := assistPrompt(report)
	if e != nil {
		t.Fatal(e)
	}
	claude, _ := integrationLookup("claude")
	prepared := wire.AssistPrepared{Command: append([]string{"/usr/local/bin/claude"}, claude.assistPreset...), Features: features, Groups: groups, Machine: report.Machine, Preset: true, Prompt: prompt, Revision: report.Revision,
		Runner: "claude", Runners: []wire.AssistRunner{{ID: "codex", Name: "Codex"}, {ID: "claude", Name: "Claude Code"}}, Workloads: workloads}
	result, e := ParseAssistOutput([]byte(`{"version":1,"summary":"Two groups look alike.","suggestions":[
		{"kind":"merge","title":"Share learning","rationale":"Same peak memory.","groups":["g1","g2"]},
		{"kind":"split","title":"Separate","rationale":"Uses more memory.","groups":["g1"],"workload":"w1"},
		{"kind":"label","title":"Rename","rationale":"Clearer.","groups":["g3"],"label":"Go tests"},
		{"kind":"limit","title":"Lower the limit","rationale":"Memory pressure.","limit":2},
		{"kind":"headroom","title":"Keep more free","rationale":"Swap.","memoryPercent":25,"cpuPercent":15},
		{"kind":"note","title":"<b>Browser</b>","rationale":"Close tabs."},
		{"kind":"pin","title":"Size apart","rationale":"Uses more memory.","groups":["g1"],"feature":"script:script-1","pin":"significant"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	for name, value := range map[string]any{"assist-prepared": prepared, "assist-result": result} {
		data, e := json.MarshalIndent(value, "", "  ")
		if e != nil {
			t.Fatal(e)
		}
		data = append(data, '\n')
		path := filepath.Join(learningFixtureDirectory, name+".json")
		if *updateStatusContract {
			if e := os.WriteFile(path, data, 0o644); e != nil {
				t.Fatal(e)
			}
			continue
		}
		if want, e := os.ReadFile(path); e != nil || !bytes.Equal(want, data) {
			t.Errorf("%s is stale; regenerate it with -update: %v", path, e)
		}
	}
}

func TestAssistAndSystemReadTheQueue(t *testing.T) {
	f := integrationTestFixture(t)
	g := testGate(t)
	fakeQueue(t, g, testSnapshot(Object{"3": Object{"status": Object{"Queued": Object{}}, "priority": 0, "path": g.State}}))
	var out bytes.Buffer
	if e := SystemMain(g, []string{"--json"}, &out); e != nil {
		t.Fatal(e)
	}
	decoder := json.NewDecoder(&out)
	decoder.DisallowUnknownFields()
	var system wire.System
	if e := decoder.Decode(&system); e != nil || system.Queue.Waiting != 1 || system.Settings.HeadroomMemory == 0 || system.Advice.Action == "" {
		t.Fatalf("system: %v %+v", e, system)
	}
	if e := SystemMain(g, nil, &out); e == nil {
		t.Fatal("system without --json was accepted")
	}
	out.Reset()
	if e := AssistMain(g, []string{"report", "--json"}, &out); e != nil || !strings.Contains(out.String(), `"version":1`) {
		t.Fatalf("report: %v %s", e, out.String())
	}
	out.Reset()
	if e := AssistMain(g, []string{"report"}, &out); e != nil || !strings.HasPrefix(out.String(), "Mac: ") {
		t.Fatalf("text report: %v %s", e, out.String())
	}
	// Prepare offers only runners whose harness exists, and refuses a runner without one.
	bin := filepath.Join(f.home, ".local/bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	prepared, e := assistPrepare(g, "claude", true)
	if e != nil || prepared.Runner != "claude" || !prepared.Preset || !strings.Contains(prepared.Prompt, `"names": true`) || prepared.Command[0] != filepath.Join(bin, "claude") {
		t.Fatalf("prepare: %v %+v", e, prepared)
	}
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(`[{"id":"plain","name":"Plain","instructionFile":".plain/PLAIN.md"}]`))
	if _, e = assistPrepare(g, "plain", false); e == nil || !strings.Contains(e.Error(), "no assistCommand") {
		t.Fatalf("a runner without a command: %v", e)
	}
}
