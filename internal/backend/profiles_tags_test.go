package backend

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func featureWorkspace(t *testing.T, directories ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range append([]string{"internal/backend", "src", "test", "bin"}, directories...) {
		if e := os.MkdirAll(filepath.Join(root, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"src/foo.test.ts", "bin/app", "vite.config.ts"} {
		if e := os.WriteFile(filepath.Join(root, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	return root
}

func TestProfileFeaturesFromCommandShapes(t *testing.T) {
	bare, installed := featureWorkspace(t), featureWorkspace(t, "node_modules")
	for _, entry := range []struct {
		directory, command, want string
	}{
		{bare, "go test ./...", "scope:all"},
		{bare, "go test -run TestOne ./...", "flag:-run scope:all"},
		{bare, "go test -run=TestOne .", "flag:-run scope:all"},
		{bare, "go test -p 2 ./internal/backend", "scope:subset"},
		{bare, "go test ./internal/...", "scope:subset"},
		{bare, "go test -race -count=1 ./...", "cache:cold flag:-count flag:-race scope:all"},
		{bare, "go build -o bin/app ./...", "flag:-o scope:all"},
		{bare, "env CGO_ENABLED=0 go vet ./...", "scope:all"},
		{installed, "npm test", "cache:warm scope:all script:test"},
		{installed, "npx vitest run src/foo.test.ts", "cache:warm scope:subset"},
		{installed, "pnpm exec vitest --config vite.config.ts", "cache:warm flag:--config scope:all"},
		{installed, "npm run test:unit -- src/foo.test.ts", "cache:warm scope:subset script:test:unit"},
		{bare, "npm run build", "cache:cold scope:all script:build"},
		{bare, "pytest src/foo.test.ts::test_one -n 4", "cache:cold scope:subset"},
		{bare, "docker build .", "scope:all"},
		{bare, "docker build --no-cache .", "cache:cold flag:--no-cache scope:all"},
		{bare, "make -j8 test lint", "scope:all script:lint script:test"},
		{bare, "bash test", "scope:all"},
		// A value glued to a flag is never stored.
		{bare, "mysql -pSecret123 --token=abc", "flag:--token scope:all"},
	} {
		argv := strings.Fields(entry.command)
		tool, _ := profileClassify(argv, "", argv[0])
		got := strings.Join(profileFeatures(argv, entry.directory, tool), " ")
		if got != entry.want {
			t.Errorf("%q: got %q, want %q", entry.command, got, entry.want)
		}
	}
	if got := profileFeatures([]string{"sh", "-c", "curl -H 'Authorization: x' ."}, bare, "shell"); !slices.Equal(got, []string{"scope:all"}) {
		t.Fatalf("an inline program leaked features: %q", got)
	}
	g, _ := schedulerFixtureGate(t)
	g.ProjectCache = map[string]Object{}
	description, e := MakeDescription(g, []string{"go", "test", "-race", "./..."}, bare, "")
	if e != nil {
		t.Fatal(e)
	}
	if got := profileFeatureList(description["learningFeatures"]); !slices.Equal(got, []string{"flag:-race", "scope:all"}) {
		t.Fatalf("description features: %q", got)
	}
}

// featureRuns builds successful runs that all carry the given features.
func featureRuns(count int, memory float64, features ...string) []Object {
	rows := []Object{}
	for range count {
		rows = append(rows, Object{"success": 1, "sampled": resourceNow(), "memory": memory, "cpu": 1.0, "duration": 10.0, "features": features})
	}
	return rows
}

func TestProfileSignificanceBoundaries(t *testing.T) {
	const mib = 1024 * 1024
	spread := func(features string, values ...float64) []Object {
		rows := []Object{}
		for _, value := range values {
			rows = append(rows, featureRuns(1, value*mib, features)...)
		}
		return rows
	}
	for name, entry := range map[string]struct {
		full, partial []Object
		want          bool
	}{
		"eight a side":          {featureRuns(8, 3000*mib, "scope:all"), featureRuns(8, 1000*mib, "scope:subset"), true},
		"seven on one side":     {featureRuns(7, 3000*mib, "scope:all"), featureRuns(8, 1000*mib, "scope:subset"), false},
		"ratio 1.5":             {featureRuns(8, 1500*mib, "scope:all"), featureRuns(8, 1000*mib, "scope:subset"), true},
		"ratio 1.49":            {featureRuns(8, 1490*mib, "scope:all"), featureRuns(8, 1000*mib, "scope:subset"), false},
		"under the floor":       {featureRuns(8, 300*mib, "scope:all"), featureRuns(8, 100*mib, "scope:subset"), false},
		"quartiles overlap":     {spread("scope:all", 1000, 1000, 1000, 3000, 3000, 3000, 3000, 3000), spread("scope:subset", 900, 900, 900, 900, 900, 3200, 3200, 3200), false},
		"quartiles are apart":   {spread("scope:all", 2900, 2900, 2900, 3000, 3000, 3000, 3100, 3100), spread("scope:subset", 800, 900, 900, 900, 900, 900, 900, 5000), true},
		"unrecorded runs count": {featureRuns(8, 3000*mib, "scope:all"), []Object{{"success": 1, "sampled": resourceNow(), "memory": float64(mib), "features": nil}}, false},
	} {
		found := profileSignificance(append(append([]Object{}, entry.full...), entry.partial...), nil)
		if (len(found) > 0) != entry.want {
			t.Errorf("%s: %+v", name, found)
		}
	}
	runs := append(featureRuns(8, 3000*mib, "scope:all"), featureRuns(8, 1000*mib, "scope:subset")...)
	full := profileSignificance(runs, nil)
	if len(full) != 2 || full[0].Feature != "scope:all" || full[0].Differences[0].Metric != "memory" || full[0].Differences[0].Ratio != 3 || full[0].Differences[0].Runs != 8 {
		t.Fatalf("findings: %+v", full)
	}
	pinned := profileSignificantFeatures(runs, map[string]string{"scope:all": pinIgnored, "scope:subset": pinIgnored, "flag:-race": pinSignificant})
	if !slices.Equal(pinned, []string{"flag:-race"}) {
		t.Fatalf("pins did not override detection: %q", pinned)
	}
	// Cache findings compare only runs whose cache state is known.
	cached := append(featureRuns(8, 3000*mib, "cache:cold"), featureRuns(8, 1000*mib, "scope:all")...)
	for _, entry := range profileSignificance(cached, nil) {
		if entry.Feature == "cache:cold" {
			t.Fatalf("unknown cache state counted as warm: %+v", entry)
		}
	}
}

// featureStore holds one Go test group: a full suite family and a package
// family, each with runs that separate clearly by scope.
func featureStore(t *testing.T, g *Gate) (*ProfileStore, Object, Object) {
	t.Helper()
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	full := observeClassified(t, store, "full suite", "project", "Go tests", "go", "repository")
	partial := observeClassified(t, store, "one package", "project", "Go tests", "go", "repository")
	for i := range 8 {
		for _, entry := range []struct {
			identity Object
			memory   int
			feature  string
		}{{full, 8 * GiB, "scope:all"}, {partial, GiB, "scope:subset"}} {
			metrics := Object{"memoryBytes": entry.memory, "cpuCores": 1.0, "cpuSeconds": 10.0, "durationSeconds": 10, "features": []any{entry.feature}}
			if e = store.Record(fmt.Sprint(entry.feature, i), entry.identity, "fixture-machine", metrics, true, profileZero()); e != nil {
				t.Fatal(e)
			}
		}
	}
	return store, full, partial
}

func predictWithFeatures(t *testing.T, store *ProfileStore, features []string) Object {
	t.Helper()
	// An unseen workload of the same class joins the group and borrows from it.
	identity := similarityIdentity("new target " + fmt.Sprint(features == nil, features))
	description := Object{"title": "Go tests", "project": "project", "executable": "go", "learningTool": "go", "learningOperation": "tests", "learningRepository": profileDigest("repository")}
	if features != nil {
		description["learningFeatures"] = features
	}
	collection := mustProfileCollection(t, store, []profileRequest{{identity, description}})
	defer collection.Close()
	return collection.predictions[0]
}

func TestSignificantParameterStopsEstimateBorrowing(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	for name, entry := range map[string]struct {
		features  []string
		gib       float64
		samples   int
		confident bool
	}{
		"package run":        {[]string{"scope:subset"}, 1.5, 8, true},
		"full suite":         {[]string{"scope:all"}, 12, 8, true},
		"unknown parameters": {nil, 12, 0, false},
	} {
		got := predictWithFeatures(t, store, entry.features)
		if metric(got["memoryBytes"]) != entry.gib*GiB || metric(got["familySamples"]) != float64(entry.samples) || boolean(got["confident"]) != entry.confident {
			t.Errorf("%s: %v", name, got)
		}
	}
	current := func() int {
		revision, e := store.Revision()
		if e != nil {
			t.Fatal(e)
		}
		return revision
	}
	mustWrite(t, filepath.Join(g.State, "scheduling.json"), Object{"mode": "fixed", "generation": token()})
	for _, feature := range []string{"scope:all", "scope:subset"} {
		var out, errs bytes.Buffer
		input := fmt.Sprintf(`{"revision":%d,"feature":%q,"pin":"ignored"}`, current(), feature)
		if code := LearningCLI(g, []string{"significance", group, "--json"}, strings.NewReader(input), &out, &errs); code != 0 {
			t.Fatal(out.String(), errs.String())
		}
	}
	if got := predictWithFeatures(t, store, []string{"scope:subset"}); metric(got["memoryBytes"]) != 12*GiB {
		t.Fatalf("an ignored feature still split the estimate: %v", got)
	}
	detail, e := store.Detail(group, "fixture-machine")
	if e != nil {
		t.Fatal(e)
	}
	if len(detail.Significance) != 2 || detail.Significance[0].Significant || valueOf(detail.Significance[0].Pinned) != pinIgnored || len(detail.Significance[0].Differences) != 1 {
		t.Fatalf("detail significance: %+v", detail.Significance)
	}
	if detail.Profile.Tool != "go" || detail.Members[0].Tool != "go" || detail.Members[0].Operation != "tests" || len(detail.Members[0].Features) != 1 || len(detail.Runs[0].Features) != 1 {
		t.Fatalf("detail tags: %+v %+v", detail.Profile, detail.Members)
	}
	if e = store.Pin(group, current(), "scope:all", ""); e != nil {
		t.Fatal(e)
	}
	if detail, e = store.Detail(group, "fixture-machine"); e != nil || !detail.Significance[0].Significant || detail.Significance[0].Pinned != nil {
		t.Fatalf("cleared pin: %+v %v", detail.Significance, e)
	}
	if _, e = ValidateLearningRequest("significance", Object{"revision": 1, "feature": "scope:all", "pin": "maybe"}); e == nil {
		t.Fatal("accepted an unknown pin")
	}
}

func TestProjectsKeepSeparateGroups(t *testing.T) {
	store := fixtureProfileStore(t)
	a := observeClassified(t, store, "a tests", "alpha", "Go tests", "go", "alpha")
	b := observeClassified(t, store, "b tests", "beta", "Go tests", "go", "beta")
	recordProfile(t, store, "a", a, GiB, 1, true, profileZero(), 0)
	recordProfile(t, store, "b", b, 4*GiB, 1, true, profileZero(), 0)
	if matchID(t, store, a) == matchID(t, store, b) {
		t.Fatal("two projects share one group")
	}
	catalog, e := store.CatalogFiltered(0, 10, "", ProfileFilter{Project: "alpha"})
	if e != nil || catalog.Total != 1 || catalog.Profiles[0].Project != "alpha" {
		t.Fatalf("project filter: %+v %v", catalog, e)
	}
}

func TestStoreFromEarlierBuildGainsTagTables(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	if e := store.connection(true, func(c profileSQL) error {
		return profileExec(c, "DROP TABLE run_details;DROP TABLE learning_pins;DROP TABLE host_minutes")
	}); e != nil {
		t.Fatal(e)
	}
	readonly, e := NewProfileStore(g.State, true)
	if e != nil {
		t.Fatal(e)
	}
	detail, e := readonly.Detail(group, "fixture-machine")
	if e != nil || len(detail.Runs) != 16 || len(detail.Runs[0].Features) != 0 || len(detail.Significance) != 0 {
		t.Fatalf("earlier store: %+v %v", detail.Significance, e)
	}
	upgraded, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = upgraded.connection(true, func(c profileSQL) error {
		var version, runs int
		if e := c.QueryRowContext(profileContext, "PRAGMA user_version").Scan(&version); e != nil {
			return e
		}
		if e := c.QueryRowContext(profileContext, "SELECT COUNT(*) FROM runs").Scan(&runs); e != nil {
			return e
		}
		if version != 1 || runs != 16 {
			return fmt.Errorf("upgrade changed the store: version %d, %d runs", version, runs)
		}
		// An older build writes the tables it knows by position.
		return profileExec(c, "INSERT INTO runs VALUES ('old','f','v','c','m',1,1,1,1,1,1)")
	}); e != nil {
		t.Fatal(e)
	}
}

func TestHostMinutesFoldAndExpire(t *testing.T) {
	store := fixtureProfileStore(t)
	base := float64(60 * 1_000_000)
	record := func(at float64, available int64, pressure string, waiting int) {
		if e := store.RecordHostMinute(hostMinute{sampled: at, available: available, queueMemory: 10, busy: 1, pressure: pressure, mode: "fixed", waiting: waiting, limit: 2}); e != nil {
			t.Fatal(e)
		}
	}
	rows := func() []Object {
		var result []Object
		if e := store.connection(false, func(c profileSQL) error {
			var e error
			result, e = profileRows(c, "SELECT * FROM host_minutes ORDER BY minute")
			return e
		}); e != nil {
			t.Fatal(e)
		}
		return result
	}
	record(base, 500, "normal", 0)
	record(base+2, 300, "warning", 3)
	record(base+4, 400, "normal", 1)
	got := rows()
	if len(got) != 1 || metric(got[0]["available_min"]) != 300 || text(got[0]["pressure"]) != "warning" || metric(got[0]["waiting_max"]) != 3 {
		t.Fatalf("folded minute: %v", got)
	}
	record(base+maxHostMinutes*60, 100, "normal", 0)
	if got = rows(); len(got) != 1 || metric(got[0]["available_min"]) != 100 {
		t.Fatalf("a week-old minute stayed: %v", got)
	}
}

// The controller stores what the job was tagged with when it finalizes a run,
// and notes the minute it observed.
func TestControllerRecordsRunDetailsAndHostMinutes(t *testing.T) {
	g, snapshot, controller := laneControllerFixture(t, Object{}, true)
	value := strings.Repeat("3", 32)
	mustWrite(t, filepath.Join(g.State, "workloads", value+".json"), fixtureIdentity())
	mustWrite(t, filepath.Join(g.Metadata, value+".json"), Object{"title": "Go tests", "project": "p", "executable": "go", "directory": t.TempDir(), "learningFeatures": []any{"cache:cold", "scope:all"}})
	started := resourceNow() - 10
	mustWrite(t, filepath.Join(g.State, "resource-runs", value+".json"), Object{"started": started, "sampledAt": resourceNow(), "boot": controller.boot, "samples": 3, "complete": true, "machine": "opaque-capacity", "peakMemoryBytes": GiB, "peakCpuCores": 1.0, "cpuSeconds": 5.0, "durationSeconds": 10.0})
	now := time.Now().UTC().Format(time.RFC3339Nano)
	obj(snapshot["tasks"])["1"] = Object{"command": "agent-heavy execute " + value, "status": Object{"Done": Object{"end": now, "result": "Killed"}}, "created_at": now, "priority": 0}
	writeSchedulerSnapshot(t, g, snapshot)
	if _, e := controller.Tick(); e != nil {
		t.Fatal(e)
	}
	if e := controller.store.connection(false, func(c profileSQL) error {
		row, e := profileRow(c, "SELECT * FROM run_details")
		if e != nil {
			return e
		}
		if row == nil || text(row["features"]) != `["cache:cold","scope:all"]` || metric(row["code"]) != 137 || metric(row["started"]) != started || metric(row["created"]) <= started {
			return fmt.Errorf("run details: %v", row)
		}
		minute, e := profileRow(c, "SELECT * FROM host_minutes")
		if e == nil && (minute == nil || text(minute["mode"]) == "" || metric(minute["parallel_limit"]) < 1) {
			e = fmt.Errorf("host minute: %v", minute)
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}

// Two commands that differ only in a path or a flag are two workloads of one
// group, told apart by their features. A whole-module run stays its own
// operation, as before.
func TestSlightlyDifferentCommandsShareAGroup(t *testing.T) {
	repository := gitRepository(t)
	store := fixtureProfileStore(t)
	g, _ := schedulerFixtureGate(t)
	g.ProjectCache = map[string]Object{}
	observe := func(argv ...string) (Object, string) {
		identity, e := IdentifyWorkload(argv, repository, map[string]string{"PATH": os.Getenv("PATH")})
		if e != nil {
			t.Fatal(e)
		}
		description, e := MakeDescription(g, argv, repository, "")
		if e != nil {
			t.Fatal(e)
		}
		mustProfileCollection(t, store, []profileRequest{{identity, profileSimilarityDescription(description, map[string]profileIdentity{})}}).Close()
		return identity, strings.Join(profileFeatureList(description["learningFeatures"]), " ")
	}
	identities, families, groups, features := []Object{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, argv := range [][]string{{"go", "test", "./sub"}, {"go", "test", "./sub/..."}, {"go", "test", "-v", "./sub"}} {
		identity, shape := observe(argv...)
		identities = append(identities, identity)
		families[text(identity["family"])], features[shape] = true, true
	}
	// A later observation may merge groups under either id, so read them last.
	for _, identity := range identities {
		groups[matchID(t, store, identity)] = true
	}
	if len(families) != 3 || len(groups) != 1 || !features["scope:subset"] || !features["flag:-v scope:subset"] {
		t.Fatalf("families %d, groups %d, features %v", len(families), len(groups), features)
	}
	if whole, _ := observe("go", "test", "./..."); groups[matchID(t, store, whole)] {
		t.Fatal("a whole-module run joined the focused runs")
	}
}
