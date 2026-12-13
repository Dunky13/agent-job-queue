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
	bare, installed := featureWorkspace(t, "build", "integration", "App"), featureWorkspace(t, ".turbo")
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
		{bare, "npm run build", "scope:all script:build"},
		{bare, "pytest src/foo.test.ts::test_one -n 4", "cache:cold scope:subset"},
		{bare, "docker build .", ""},
		{bare, "docker build --no-cache .", "cache:cold flag:--no-cache"},
		{bare, "make -j8 test lint", "script:lint script:test"},
		{bare, "bash test", ""},
		// A value glued to a flag is never stored.
		{bare, "mysql -pSecret123 --token=abc", "flag:--token"},
		{bare, "mysql -uroot -phunter", ""},
		// A program's own arguments are never read.
		{bare, "go run ./cmd/x -uroot -phunter", "scope:all"},
		{bare, "go run -race . --tokenabc src", "flag:-race scope:all"},
		{bare, "go test ./... -args -tokenabc", "flag:-args scope:all"},
		{bare, "go test ./... -- -tokenabc", "scope:all"},
		{bare, "rsync -av src", ""},
		// A recipe's parameters and a make variable's value are not stored.
		{bare, "just login s3cr3tToken", "script:login"},
		{bare, "just --set token s3cr3t build prod", "flag:--set script:build"},
		{bare, "make deploy TOKEN=s3cr3t", "script:deploy"},
		{bare, "bash --norc bin/app src", "flag:--norc"},
		{installed, "vitest src/foo.test.ts", "cache:warm scope:subset"},
		{installed, "jest src/foo.test.ts", "cache:warm scope:subset"},
		// A flag's value or a task name is not a path, even when one has its name.
		{bare, "go test -tags integration ./...", "flag:-tags scope:all"},
		{bare, "go build -tags src ./...", "flag:-tags scope:all"},
		{bare, "go test -count 1 -run src ./...", "cache:cold flag:-count flag:-run scope:all"},
		{bare, "go test -c ./internal/backend", "flag:-c scope:subset"},
		{bare, "pytest -m integration", "cache:cold flag:-m scope:all"},
		{bare, "pytest -k test src", "cache:cold flag:-k scope:subset"},
		{bare, "python -m pytest test", "cache:cold flag:-m scope:subset"},
		{bare, "pnpm --filter src test", "flag:--filter scope:all script:test"},
		{bare, "turbo run build", ""},
		{bare, "./gradlew test", ""},
		{bare, "mvn test", ""},
		{bare, "docker compose build", ""},
		{bare, "xcodebuild -scheme App", ""},
		{bare, "cargo test src", "cache:cold"},
		{bare, "swift test --filter src", "cache:cold flag:--filter"},
		{bare, "make -k test", "flag:-k script:test"},
		// Cold builds that leave their cache directory in place.
		{installed, "npx next build --no-build-cache", "cache:cold flag:--no-build-cache scope:all"},
		{installed, "npx nx test --skip-nx-cache", "cache:cold flag:--skip-nx-cache scope:subset"},
		{bare, "gradle build --rerun-tasks", "cache:cold flag:--rerun-tasks"},
		{bare, "make -B build", "cache:cold flag:-B script:build"},
		{bare, "go build -a ./...", "cache:cold flag:-a scope:all"},
	} {
		argv := strings.Fields(entry.command)
		tool, _ := profileClassify(argv, "", argv[0])
		got := strings.Join(profileFeatures(argv, entry.directory, tool), " ")
		if got != entry.want {
			t.Errorf("%q: got %q, want %q", entry.command, got, entry.want)
		}
	}
	if got := profileFeatures([]string{"sh", "-c", "curl -H 'Authorization: x' ."}, bare, "shell"); len(got) != 0 {
		t.Fatalf("an inline program leaked features: %q", got)
	}
	// A bare test runner shares a group with the package script that runs it.
	for _, command := range []string{"npm test", "vitest src/foo.test.ts", "jest src/foo.test.ts"} {
		argv := strings.Fields(command)
		title, executable := SafeSummary(argv)
		if tool, operation := profileClassify(argv, title, executable); tool != "javascript" || operation != "tests" {
			t.Errorf("%q classified as %s %s", command, tool, operation)
		}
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

func TestProfileClassifiesToolSubcommands(t *testing.T) {
	for command, want := range map[string]string{
		"swift build": "swift build", "swift test": "swift tests", "swift build -c release": "swift build",
		"pnpm --filter web run build": "javascript build", "turbo run build": "javascript build", "npm ci": "javascript dependencies",
		"pnpm install": "javascript dependencies", "npm run test:e2e": "javascript browser-tests",
		"cargo clippy": "cargo lint", "cargo nextest run": "cargo tests", "cargo --workspace test": "cargo tests",
		"make test-unit": "make tests", "make -C test build": "make build", "make install": "make other",
		"docker build .": "docker build", "docker compose build": "docker build", "docker compose -f ci.yml build": "docker build",
		"docker buildx bake": "docker build", "docker run image build": "docker other",
		"./gradlew test": "gradle tests", "gradle :app:assembleDebug": "gradle build", "mvn test": "maven tests", "./mvnw clean package": "maven build",
		"xcodebuild -scheme App": "xcode build", "xcodebuild -scheme App test": "xcode tests",
		"just test": "just tests", "just build-web": "just build",
	} {
		argv := strings.Fields(command)
		title, executable := SafeSummary(argv)
		if tool, operation := profileClassify(argv, title, executable); tool+" "+operation != want {
			t.Errorf("%q classified as %s %s, want %s", command, tool, operation, want)
		}
		if kind := profileCommandKind(argv, title, executable); kind != "" && !validProfileSimilarityKind(kind) {
			t.Errorf("%q wrote a kind older clients reject: %s", command, kind)
		}
	}
}

func TestProfileCacheStateSearchesUpToTheRepositoryRoot(t *testing.T) {
	root := featureWorkspace(t, ".git", "target", "packages/member", "outside/.build", "outside/plain")
	member := filepath.Join(root, "packages", "member")
	if got := profileCacheState("cargo", member, false); got != "cache:warm" {
		t.Fatal("a workspace member missed the root cache:", got)
	}
	if got := profileCacheState("javascript", member, false); got != "" {
		t.Fatal("a project without a build cache was called", got)
	}
	// Outside a repository only the directory itself counts.
	loose := featureWorkspace(t, ".build", "plain")
	if got := profileCacheState("swift", filepath.Join(loose, "plain"), false); got != "cache:cold" {
		t.Fatal("a cache above a loose directory counted:", got)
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
	if len(pinned) != 1 || pinned[0].Feature != "flag:-race" {
		t.Fatalf("pins did not override detection: %+v", pinned)
	}
	// Cache findings compare only runs whose cache state is known.
	cached := append(featureRuns(8, 3000*mib, "cache:cold"), featureRuns(8, 1000*mib, "scope:all")...)
	for _, entry := range profileSignificance(cached, nil) {
		if entry.Feature == "cache:cold" {
			t.Fatalf("unknown cache state counted as warm: %+v", entry)
		}
	}
}

// featureWorkload is one workload of the shared Go test group and its runs.
type featureWorkload struct {
	name     string
	runs     int
	memory   int
	features []any
}

// recordWorkloads stores each workload's runs in one Go test group and returns
// their identities.
func recordWorkloads(t *testing.T, store *ProfileStore, workloads ...featureWorkload) []Object {
	t.Helper()
	identities := []Object{}
	for _, workload := range workloads {
		identity := observeClassified(t, store, workload.name, "project", "Go tests", "go", "repository")
		for i := range workload.runs {
			metrics := Object{"memoryBytes": workload.memory, "cpuCores": 1.0, "cpuSeconds": 10.0, "durationSeconds": 10, "features": workload.features}
			if e := store.Record(fmt.Sprint(workload.name, i), identity, "fixture-machine", metrics, true, profileZero()); e != nil {
				t.Fatal(e)
			}
		}
		identities = append(identities, identity)
	}
	return identities
}

// featureStore holds one Go test group: two full suite workloads and two
// package workloads that separate clearly by scope.
func featureStore(t *testing.T, g *Gate) (*ProfileStore, Object, Object) {
	t.Helper()
	store, e := NewProfileStore(g.State, false)
	if e != nil {
		t.Fatal(e)
	}
	all, subset := []any{"scope:all"}, []any{"scope:subset"}
	ids := recordWorkloads(t, store,
		featureWorkload{"full suite", 4, 8 * GiB, all}, featureWorkload{"full again", 4, 8 * GiB, all},
		featureWorkload{"one package", 4, GiB, subset}, featureWorkload{"other package", 4, GiB, subset})
	return store, ids[0], ids[2]
}

// A difference seen in one workload may be that workload's alone, so it must
// not let a new job borrow from the light ones only.
func TestOneWorkloadFeatureDoesNotNarrowBorrowing(t *testing.T) {
	light := featureWorkload{"go test ./a", 8, GiB, []any{"scope:subset"}}
	heavy := featureWorkload{"go test -v ./b", 8, 8 * GiB, []any{"flag:-v", "scope:subset"}}
	// Both -v and -x have two workloads on each side, but only one lacks both.
	crossed := []featureWorkload{
		{"go test ./a", 16, GiB, light.features},
		{"go test -v ./v", 4, 8 * GiB, heavy.features},
		{"go test -x ./x", 4, 8 * GiB, []any{"flag:-x", "scope:subset"}},
		{"go test -v -x ./b", 8, 8 * GiB, []any{"flag:-v", "flag:-x", "scope:subset"}},
	}
	for name, entry := range map[string]struct {
		workloads []featureWorkload
		gib       float64
		confident bool
	}{
		"one heavy workload with the flag": {[]featureWorkload{light, heavy}, 12, true},
		"one light workload without it":    {[]featureWorkload{light, heavy, {"go test -v ./d", 8, 8 * GiB, heavy.features}}, 12, true},
		"two workloads on each side":       {[]featureWorkload{light, heavy, {"go test ./e", 8, GiB, light.features}, {"go test -v ./d", 8, 8 * GiB, heavy.features}}, 1.5, true},
		"only one workload matches both":   {crossed, 12, false},
		"a cache state needs only one":     {[]featureWorkload{{"warm", 8, GiB, []any{"cache:warm", "scope:subset"}}, {"cold", 8, 8 * GiB, []any{"cache:cold", "scope:subset"}}}, 1.5, true},
	} {
		store := fixtureProfileStore(t)
		ids := recordWorkloads(t, store, entry.workloads...)
		candidate := []string{"scope:subset"}
		if name == "a cache state needs only one" {
			candidate = []string{"cache:warm", "scope:subset"}
		}
		got := predictWithFeatures(t, store, candidate)
		if metric(got["memoryBytes"]) != entry.gib*GiB || boolean(got["confident"]) != entry.confident {
			t.Errorf("%s: %v", name, got)
		}
		if name != "one heavy workload with the flag" {
			continue
		}
		group := matchID(t, store, ids[0])
		detail, e := store.Detail(group, "fixture-machine")
		if e != nil || len(detail.Significance) != 1 || !detail.Significance[0].OneWorkload || detail.Significance[0].Significant || len(detail.Profile.SignificantFeatures) != 0 {
			t.Fatalf("one workload finding: %+v %v", detail.Significance, e)
		}
		// The operator's pin is exempt from the guard.
		revision, e := store.Revision()
		if e != nil {
			t.Fatal(e)
		}
		if e = store.Pin(group, revision, "flag:-v", pinSignificant); e != nil {
			t.Fatal(e)
		}
		if got = predictWithFeatures(t, store, candidate); metric(got["memoryBytes"]) != 1.5*GiB {
			t.Fatalf("a pinned feature did not narrow: %v", got)
		}
	}
}

func TestCatalogFiltersByToolConfidenceAndFindings(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	store, full, _ := featureStore(t, g)
	group := matchID(t, store, full)
	other := observeClassified(t, store, "lint", "project", "Lint", "pnpm", "repository")
	recordProfile(t, store, "lint", other, GiB, 1, true, profileZero(), 0)
	for name, entry := range map[string]struct {
		filter ProfileFilter
		want   int
	}{
		"all":               {ProfileFilter{}, 2},
		"tool":              {ProfileFilter{Tool: "go"}, 1},
		"low confidence":    {ProfileFilter{Confidence: "low"}, 2},
		"medium confidence": {ProfileFilter{Confidence: "medium"}, 0},
		"findings":          {ProfileFilter{Significant: true}, 1},
	} {
		entry.filter.Machine = "fixture-machine"
		catalog, e := store.CatalogFiltered(0, 10, "", entry.filter)
		if e != nil || catalog.Total != entry.want {
			t.Errorf("%s: %+v %v", name, catalog, e)
		}
	}
	catalog, e := store.CatalogFiltered(0, 10, "", ProfileFilter{Significant: true, Machine: "fixture-machine"})
	if e != nil || catalog.Profiles[0].ID != group || !slices.Equal(catalog.Profiles[0].SignificantFeatures, []string{"scope:all", "scope:subset"}) {
		t.Fatalf("summary: %+v %v", catalog, e)
	}
	// A member's own title, such as a --label, finds its group.
	labelled := observeClassified(t, store, "labelled", "project", "Nightly smoke", "pnpm", "repository")
	if found, e := store.CatalogFiltered(0, 10, "smoke", ProfileFilter{}); e != nil || found.Total != 1 || found.Profiles[0].ID != matchID(t, store, labelled) {
		t.Fatalf("title search: %+v %v", found, e)
	}
	var out, errs bytes.Buffer
	if code := LearningCLI(g, []string{"list", "--tool", "go", "--confidence=unknown", "--significant", "--json"}, nil, &out, &errs); code != 0 {
		t.Fatal(out.String(), errs.String())
	}
	if code := LearningCLI(g, []string{"list", "--confidence", "certain", "--json"}, nil, &out, &errs); code == 0 {
		t.Fatal("accepted an unknown confidence")
	}
}

func TestRunDetailsAndPinsFollowTheirOwners(t *testing.T) {
	store := fixtureProfileStore(t)
	exec := func(fn func(profileSQL) error) {
		if e := store.connection(true, fn); e != nil {
			t.Fatal(e)
		}
	}
	count := func(query string) (n int) {
		exec(func(c profileSQL) error {
			return c.QueryRowContext(profileContext, "SELECT COUNT(*) FROM "+query).Scan(&n)
		})
		return
	}
	// A full run table: the next record drops the oldest run and its details.
	exec(func(c profileSQL) error {
		for _, statement := range []string{
			"INSERT INTO runs WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) SELECT 'old'||i,'f','v','c','m',1,1,1,1,i,1 FROM n",
			"INSERT INTO run_details(token) SELECT token FROM runs WHERE ?>0",
		} {
			if e := profileExec(c, statement, maxProfileRuns); e != nil {
				return e
			}
		}
		return nil
	})
	a := observeClassified(t, store, "a", "alpha", "Go tests", "go", "alpha")
	b := observeClassified(t, store, "b", "beta", "Go tests", "go", "beta")
	recordProfile(t, store, "new a", a, GiB, 1, true, profileZero(), 0)
	recordProfile(t, store, "new b", b, GiB, 1, true, profileZero(), 0)
	if runs, details, oldest := count("runs"), count("run_details"), count("run_details WHERE token IN ('old1','old2')"); runs != maxProfileRuns || details != maxProfileRuns || oldest != 0 {
		t.Fatalf("runs %d, details %d, dropped rows left %d", runs, details, oldest)
	}
	revision := func() int {
		n, e := store.Revision()
		if e != nil {
			t.Fatal(e)
		}
		return n
	}
	source := matchID(t, store, a)
	// A pin needs a run that carries its feature; one run holds at most 32.
	carried := []any{"flag:--one-more"}
	for i := range maxProfilePins {
		carried = append(carried, fmt.Sprintf("flag:--f%d", i))
	}
	for i, start := 0, 0; start < len(carried); i, start = i+1, start+maxProfileFeatures {
		metrics := Object{"memoryBytes": GiB, "cpuCores": 1.0, "cpuSeconds": 1.0, "durationSeconds": 1, "features": carried[start:min(start+maxProfileFeatures, len(carried))]}
		if e := store.Record(fmt.Sprint("carrier", i), a, "fixture-machine", metrics, true, profileZero()); e != nil {
			t.Fatal(e)
		}
	}
	for i := range maxProfilePins {
		if e := store.Pin(source, revision(), fmt.Sprintf("flag:--f%d", i), pinIgnored); e != nil {
			t.Fatal(e)
		}
	}
	if e := store.Pin(source, revision(), "flag:--one-more", pinIgnored); e == nil {
		t.Fatal("pinned past the limit")
	}
	if e := store.Pin(source, revision(), "flag:--f0", pinSignificant); e != nil {
		t.Fatal("could not change a pin at the limit: ", e)
	}
	if e := store.Pin(source, revision(), "flag:--f0", "maybe"); e == nil {
		t.Fatal("stored an unknown pin")
	}
	if e := store.Merge(source, matchID(t, store, b), revision()); e != nil {
		t.Fatal(e)
	}
	if left := count("learning_pins"); left != 0 {
		t.Fatalf("a merged group left %d pins", left)
	}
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

func TestPinsNeedACarrierAndLeaveWithIt(t *testing.T) {
	for _, move := range []string{"split", "combine"} {
		store := fixtureProfileStore(t)
		ids := recordWorkloads(t, store,
			featureWorkload{"go test ./a", 1, GiB, []any{"scope:subset"}},
			featureWorkload{"go test ./b", 1, GiB, []any{"scope:subset"}},
			featureWorkload{"go test -race ./c", 1, GiB, []any{"flag:-race", "scope:subset"}})
		group := matchID(t, store, ids[0])
		revision := func() int {
			current, e := store.Revision()
			if e != nil {
				t.Fatal(e)
			}
			return current
		}
		if e := store.Pin(group, revision(), "flag:-v", pinSignificant); e == nil {
			t.Fatal("pinned a feature no workload has")
		}
		for _, feature := range []string{"flag:-race", "scope:subset"} {
			if e := store.Pin(group, revision(), feature, pinIgnored); e != nil {
				t.Fatal(e)
			}
		}
		family := text(ids[2]["family"])
		if move == "split" {
			if _, e := store.Split(group, family, revision()); e != nil {
				t.Fatal(e)
			}
		} else {
			other := observeClassified(t, store, "lint", "project", "Lint", "pnpm", "repository")
			if e := store.Combine(matchID(t, store, other), revision(), []string{}, []string{family}); e != nil {
				t.Fatal(e)
			}
		}
		detail, e := store.Detail(group, "fixture-machine")
		if e != nil || len(detail.Significance) != 1 || detail.Significance[0].Feature != "scope:subset" {
			t.Fatalf("%s left pins: %+v %v", move, detail.Significance, e)
		}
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
	if e := store.RecordHostMinute(hostMinute{sampled: base + 6, available: 600, pressure: "normal", mode: "fixed", limit: 1}); e != nil {
		t.Fatal(e)
	}
	got := rows()
	if len(got) != 1 || metric(got[0]["available_min"]) != 300 || text(got[0]["pressure"]) != "warning" || metric(got[0]["waiting_max"]) != 3 || metric(got[0]["parallel_limit"]) != 2 {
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
