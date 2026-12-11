package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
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
		if e = store.Observe(identity, Object{"title": title, "project": "legacy", "executable": "go"}); e != nil {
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
	return map[string][]byte{
		"catalog":   catalog,
		"hierarchy": run("list", "--hierarchy"),
		"detail":    run("show", shared),
		"members":   run("show", shared, "--members-offset", "1", "--members-limit", "1"),
		"regroup":   run("regroup"),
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

// TestLearningCharacterization holds the learning CLI's JSON to the output the
// untyped producers printed before the typed wire schema replaced them. The
// files were captured from that code; they are not regenerated.
func TestLearningCharacterization(t *testing.T) {
	for name, got := range learningScenario(t) {
		want, e := os.ReadFile(filepath.Join("testdata", "learning-characterization", name+".json"))
		if e != nil {
			t.Fatal(e)
		}
		if canonicalJSON(t, got) != canonicalJSON(t, want) {
			t.Errorf("%s drifted from the characterization capture:\n got %s\nwant %s", name, got, want)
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
	for name, output := range learningScenario(t) {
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
