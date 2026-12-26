package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

// learningScenario builds one private store with two real projects, a folded
// small project, a shared group, floors, failed runs and a fresh controller,
// then returns each learning command's JSON as the CLI prints it.
func learningScenario(t *testing.T) map[string][]byte {
	t.Helper()
	g, _ := schedulerFixtureGate(t)
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	add := func(name, project, title, executable string) Object {
		return observeClassified(t, store, name, project, title, executable, project)
	}
	current := func() int {
		revision, e := store.Revision()
		if e != nil {
			t.Fatal(e)
		}
		return revision
	}
	big := []Object{add("big tests one", "big", "Go tests", "go"), add("big tests two", "big", "Go tests", "go"), add("big build", "big", "Go build", "go"), add("big lint", "big", "Lint", "pnpm")}
	small := add("small tests", "small", "Go tests", "go")
	sampled := 1_790_000_000.0
	for i, identity := range append(append([]Object{}, big...), small) {
		for run := 0; run < 3; run++ {
			recordProfile(t, store, "run-"+text(identity["family"])+string(rune('a'+run)), identity, (i+1)*GiB/2, float64(i+1)/2, run != 2, profileZero(), sampled+float64(i*100+run))
		}
	}
	add("big idle", "big", "Go bench", "go")
	// Retained runs whose command metadata names only a directory regroup when reviewed.
	repository := gitRepository(t)
	for i := 0; i < 3; i++ {
		identity := similarityIdentity(fmt.Sprint(i))
		token := fmt.Sprintf("%032x", i+1)
		title := fmt.Sprintf("Issue %d Go regression tests", i)
		if e = observeProfile(store, identity, Object{"title": title, "project": "legacy", "executable": "go"}); e != nil {
			t.Fatal(e)
		}
		recordProfile(t, store, token, identity, (i+1)*GiB, 1, i != 2, profileZero(), sampled)
		mustWrite(t, filepath.Join(g.Metadata, token+".json"), Object{"title": title, "project": "legacy", "executable": "go", "directory": repository})
	}
	detail := matchID(t, store, big[0])
	if e = store.Edit(detail, current(), "Edited tests", 4*GiB, 3.5); e != nil {
		t.Fatal(e)
	}
	if e = store.Merge(matchID(t, store, big[3]), matchID(t, store, big[2]), current()); e != nil {
		t.Fatal(e)
	}
	revision := current()
	settings, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	boot, e := BootIdentity()
	if e != nil {
		t.Fatal(e)
	}
	host := fixtureResourceHost()
	status := Object{"generation": settings["generation"], "boot": boot, "sampledAt": resourceNow(), "updatedAt": "fixture", "host": host, "jobs": Object{}, "available": true, "admissionReady": true, "learningRevision": revision}
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), status); e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) []byte {
		var out, errs bytes.Buffer
		if code := LearningCLI(g, append(args, "--json"), nil, &out, &errs); code != 0 {
			t.Fatalf("%v failed: %s%s", args, out.String(), errs.String())
		}
		return out.Bytes()
	}
	catalog := run("list")
	var page struct{ Profiles []struct{ ID, Label string } }
	if e = json.Unmarshal(catalog, &page); e != nil {
		t.Fatal(e)
	}
	shared := ""
	for _, profile := range page.Profiles {
		if profile.Label == "Edited tests" {
			shared = profile.ID
		}
	}
	outputs := map[string][]byte{
		"catalog": catalog,
		"detail":  run("show", shared),
		"members": run("show", shared, "--members-offset", "1", "--members-limit", "1"),
		"regroup": run("regroup"),
		"family":  run("show", shared, "--family", text(big[0]["family"])),
	}
	// Runs on the controller's own machine make the prediction confident, so
	// its duration is not null.
	for i := 0; i < 3; i++ {
		recordProfileOn(t, store, "confident-"+fmt.Sprint(i), big[0], "opaque-capacity", sampled+1000+float64(i))
	}
	outputs["confident"] = run("show", shared)
	// A controller status without a learning revision has applied nothing yet.
	delete(status, "learningRevision")
	if e = WritePrivate(filepath.Join(g.State, "resource-status.json"), status); e != nil {
		t.Fatal(e)
	}
	outputs["pending"] = run("show", shared)
	empty, _ := schedulerFixtureGate(t)
	for name, args := range map[string][]string{"empty-catalog": {"list"}} {
		var out, errs bytes.Buffer
		if code := LearningCLI(empty, append(args, "--json"), nil, &out, &errs); code != 0 {
			t.Fatalf("%v failed: %s%s", args, out.String(), errs.String())
		}
		outputs[name] = out.Bytes()
	}
	return outputs
}

// recordProfileOn records one successful run of an identity on a named machine.
func recordProfileOn(t *testing.T, store *ProfileStore, token string, identity Object, machine string, sampled float64) {
	t.Helper()
	metrics := Object{"memoryBytes": GiB, "cpuCores": 1.0, "cpuSeconds": 10.0, "durationSeconds": 10, "sampledAt": sampled}
	if e := store.Record(token, identity, machine, metrics, true, profileZero()); e != nil {
		t.Fatal(e)
	}
}

// canonicalJSON parses JSON and re-encodes it with sorted keys, so two
// documents compare as values, not as bytes.
func canonicalJSON(t *testing.T, data []byte) string {
	t.Helper()
	var value any
	if e := json.Unmarshal(data, &value); e != nil {
		t.Fatal(e)
	}
	canonical, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return string(canonical)
}

// withoutAddedTags drops the fields tags and parameter significance added after
// the captures were taken: the captured code had no such data to print. Each
// must hold the value this scenario's tagless history gives before it goes, so
// stripping cannot hide a wrong one. Keys are removed only where they were
// added, so one that already existed, such as a profile's operation, is still
// compared.
func withoutAddedTags(t *testing.T, data []byte) []byte {
	t.Helper()
	var value map[string]any
	if e := json.Unmarshal(data, &value); e != nil {
		t.Fatal(e)
	}
	// drop removes key from entry when it holds one of the allowed JSON values.
	drop := func(entry any, key string, allowed ...string) {
		object, _ := entry.(map[string]any)
		found, present := object[key]
		if !present {
			return
		}
		encoded, e := json.Marshal(found)
		if e != nil {
			t.Fatal(e)
		}
		if !slices.Contains(allowed, string(encoded)) {
			t.Errorf("added key %s holds %s, want one of %v", key, encoded, allowed)
		}
		delete(object, key)
	}
	profile := func(entry any) {
		// The merged build and lint group mixes two tools.
		drop(entry, "tool", `"go"`, `"other"`)
		// Only the confident and pending captures have runs on the controller's Mac.
		drop(entry, "confidence", `"unknown"`, `"low"`)
		drop(entry, "significantFeatures", `[]`)
		// The policy words added after the capture; policy's tests hold them.
		if object, ok := entry.(map[string]any); ok {
			delete(object, "confidenceText")
			delete(object, "confidenceTone")
		}
	}
	rows := func(key string) []any { list, _ := value[key].([]any); return list }
	drop(value, "significance", `[]`)
	// The policy copy added after the capture: its sentences are held by the contract fixtures.
	delete(value, "controllerText")
	delete(value, "rules")
	drop(value, "projects", `["big","legacy","small"]`, `[]`)
	profile(value["profile"])
	for _, row := range rows("profiles") {
		profile(row)
	}
	for _, row := range rows("members") {
		member, _ := row.(map[string]any)
		drop(row, "features", `[]`)
		drop(row, "tool", fmt.Sprintf("%q", profileDefault(profileToolOf(text(member["executable"])))))
		drop(row, "operation", fmt.Sprintf("%q", profileDefault(profileOperation(text(member["label"])))))
	}
	for _, row := range rows("runs") {
		drop(row, "features", `[]`)
	}
	result, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return result
}

// significanceScenario prints a group whose full and package test runs differ,
// with one feature pinned. The findings need recent runs, so its timestamps are
// replaced by a fixed one to keep the fixture stable.
func significanceScenario(t *testing.T) []byte {
	t.Helper()
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	// The pinned flag needs a run that carries it. Tagging the first run in place
	// keeps the counts that the Swift and browser tests read.
	if e := store.connection(true, func(c profileSQL) error {
		return profileExec(c, `UPDATE run_details SET features='["flag:-race","scope:all"]' WHERE rowid=(SELECT MIN(rowid) FROM run_details)`)
	}); e != nil {
		t.Fatal(e)
	}
	revision, e := store.Revision()
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Pin(group, revision, "flag:-race", pinSignificant); e != nil {
		t.Fatal(e)
	}
	settings, e := SchedulingSettings(g)
	if e != nil {
		t.Fatal(e)
	}
	boot, e := BootIdentity()
	if e != nil {
		t.Fatal(e)
	}
	host := fixtureResourceHost()
	host["machine"] = "fixture-machine"
	mustWrite(t, filepath.Join(g.State, "resource-status.json"), Object{"generation": settings["generation"], "boot": boot, "sampledAt": resourceNow(), "updatedAt": "fixture", "host": host, "jobs": Object{}, "available": true, "admissionReady": true, "learningRevision": revision + 1})
	var out, errs bytes.Buffer
	if code := LearningCLI(g, []string{"show", group, "--members-limit", "1", "--json"}, nil, &out, &errs); code != 0 {
		t.Fatal(out.String(), errs.String())
	}
	return regexp.MustCompile(`"(sampledAt|lastRunAt)":[0-9.e+]+`).ReplaceAll(out.Bytes(), []byte(`"$1":1790000000`))
}

// TestLearningCharacterization holds the learning CLI's JSON to the output the
// untyped producers printed before the typed wire schema replaced them. The
// files were captured from that code; they are not regenerated.
func TestLearningCharacterization(t *testing.T) {
	for name, got := range learningScenario(t) {
		want, e := os.ReadFile(filepath.Join("testdata", "learning-characterization", name+".json"))
		if e != nil {
			t.Fatal(e)
		}
		if canonicalJSON(t, withoutAddedTags(t, got)) != canonicalJSON(t, want) {
			t.Errorf("%s drifted from the characterization capture:\n got %s\nwant %s", name, got, want)
		}
	}
}

// A second correction arrives before the controller's next pass: the first one
// rotated the generation, so its status is one generation behind.
func TestAdaptiveCorrectionsDoNotWaitForAControllerPass(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	correct := func() error {
		revision, e := store.Revision()
		if e != nil {
			t.Fatal(e)
		}
		_, e = LearningCorrect(g, "significance", group, Object{"revision": revision, "feature": "scope:all", "pin": "ignored"})
		return e
	}
	if e := correct(); e == nil || !strings.Contains(e.Error(), "Wait for the updated resource controller") {
		t.Fatal("corrected without a controller", e)
	}
	publishSchedulerFixture(t, g, fixtureResourceHost(), nil)
	if e := correct(); e == nil {
		t.Fatal("corrected under a controller that predates learning revisions")
	}
	publishSchedulerFixture(t, g, fixtureResourceHost(), 0)
	for range 2 {
		if e := correct(); e != nil {
			t.Fatal(e)
		}
	}
}

// valueOf reads an optional wire value, zero when it is null.
func valueOf[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return
}

const learningFixtureDirectory = "../../native/tests/fixtures"

// TestLearningContractGolden fails when the learning fixtures that the Swift,
// dashboard and browser tests read no longer match what the Go producers
// print. After an intended change to internal/wire/learning.go, regenerate
// them with `go test -p 2 ./internal/backend -run '^TestLearningContractGolden$' -update`.
func TestLearningContractGolden(t *testing.T) {
	outputs := learningScenario(t)
	outputs["significance"] = significanceScenario(t)
	for name, store := range map[string]*ProfileStore{"advice": adviceHistory(t, "fixed", 32, 4*GiB, 10), "advice-empty": fixtureProfileStore(t)} {
		output, e := json.Marshal(mustAdvice(t, store))
		if e != nil {
			t.Fatal(e)
		}
		outputs[name] = output
	}
	settings, e := json.Marshal(ResourceSettings{CPUHeadroom: 10, MemoryHeadroom: 10}.wire())
	if e != nil {
		t.Fatal(e)
	}
	outputs["settings"] = settings
	// What `settings set ... --json` answers with, for the apps' recorded runs: Go's own sentence, not a copy of it.
	for name, key := range map[string]string{"settings-saved-memory": headroomMemoryKey, "settings-saved-cpu": headroomCPUKey} {
		saved, e := json.Marshal(wire.Result{Message: policy.HeadroomSaved(key)})
		if e != nil {
			t.Fatal(e)
		}
		outputs[name] = saved
	}
	for name, output := range outputs {
		var indented bytes.Buffer
		if e := json.Indent(&indented, bytes.TrimSpace(output), "", "  "); e != nil {
			t.Fatal(e)
		}
		indented.WriteByte('\n')
		path := filepath.Join(learningFixtureDirectory, "learning-"+name+".json")
		if *updateStatusContract {
			if e := os.WriteFile(path, indented.Bytes(), 0644); e != nil {
				t.Fatal(e)
			}
			continue
		}
		want, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(want, indented.Bytes()) {
			t.Errorf("%s is stale; regenerate it with -update:\n got %s\nwant %s", path, indented.Bytes(), want)
		}
	}
}
