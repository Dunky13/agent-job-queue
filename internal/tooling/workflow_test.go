package tooling

import (
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// These tests guard the security and release properties of the workflows.
// actionlint and shellcheck cover syntax; shape that guards nothing is not pinned.
func readWorkflow(t *testing.T, name string, target any) {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}

func TestXcodeToolchainAndMacOS15Coverage(t *testing.T) {
	type job struct {
		RunsOn   string `yaml:"runs-on"`
		Env      map[string]string
		Needs    []string
		Timeout  int `yaml:"timeout-minutes"`
		Strategy struct {
			FailFast *bool `yaml:"fail-fast"`
			Matrix   struct {
				OS      []string
				Include []map[string]string
			}
		}
		Steps []struct {
			Run, Uses string
			With      map[string]string
		}
	}
	var ci, release, intel struct{ Jobs map[string]job }
	readWorkflow(t, "ci.yml", &ci)
	readWorkflow(t, "distribution.yml", &release)
	readWorkflow(t, "native-tests-intel.yml", &intel)
	// The app targets macOS 15, so the shipped app is verified there, not only on the build OS.
	macos15 := []string{"macos-15", "macos-15-intel"}
	if !slices.Equal(release.Jobs["notarized-tests"].Strategy.Matrix.OS, macos15) {
		t.Errorf("notarized-tests must run on the macOS 15 labels: %v", release.Jobs["notarized-tests"].Strategy.Matrix.OS)
	}
	// test-installer.sh exits 0 without an archive argument, so the step must pass the app's zip.
	compat := ci.Jobs["app-macos-15"]
	installer, downloads := false, false
	for _, step := range compat.Steps {
		installer = installer || strings.Contains(step.Run, `scripts/test-installer.sh "dist/Agent-Queue-$(cat VERSION)-universal.zip"`)
		downloads = downloads || (strings.HasPrefix(step.Uses, "actions/download-artifact@") &&
			step.With["name"] == "${{ needs.app.outputs.artifact_name }}" && step.With["path"] == "dist")
	}
	if !slices.Equal(compat.Strategy.Matrix.OS, macos15) || compat.RunsOn != "${{ matrix.os }}" || !slices.Equal(compat.Needs, []string{"app"}) ||
		compat.Timeout != 20 || compat.Strategy.FailFast == nil || *compat.Strategy.FailFast || !installer || !downloads {
		t.Errorf("app-macos-15 must install-test the app artifact's zip on every macOS 15 label within 20 minutes: %+v", compat)
	}
	// Every job that builds with Xcode shares one pin, and the app job also proves notarytool.
	app := ci.Jobs["app"].Env
	if app["MINIMUM_NOTARYTOOL_VERSION"] != "1.1.0" || app["DEVELOPER_DIR"] == "" || app["EXPECTED_XCODE_VERSION"] == "" || app["EXPECTED_XCODE_BUILD"] == "" {
		t.Errorf("app must pin Xcode and require notarytool 1.1.0 or newer: %v", app)
	}
	// native-tests shares the pin. The graphical job's arm64 entry equals it; its Intel entry is the
	// one explicit exception: no working Intel image ships Xcode 26.6 (macos-26-intel's IconServices
	// agent never answers, run 49112681742), so the Intel UI tests use macos-15-intel with Xcode 26.3.
	wantUI := []map[string]string{
		{"os": "macos-26", "developer_dir": app["DEVELOPER_DIR"], "xcode_version": app["EXPECTED_XCODE_VERSION"], "xcode_build": app["EXPECTED_XCODE_BUILD"]},
		{"os": "macos-15-intel", "developer_dir": "/Applications/Xcode_26.3.app/Contents/Developer", "xcode_version": "26.3", "xcode_build": "17C529"},
	}
	ui := ci.Jobs["native-ui"]
	if !slices.EqualFunc(ui.Strategy.Matrix.Include, wantUI, maps.Equal[map[string]string]) || ui.RunsOn != "${{ matrix.os }}" ||
		ui.Env["DEVELOPER_DIR"] != "${{ matrix.developer_dir }}" || ui.Env["EXPECTED_XCODE_VERSION"] != "${{ matrix.xcode_version }}" ||
		ui.Env["EXPECTED_XCODE_BUILD"] != "${{ matrix.xcode_build }}" {
		t.Errorf("native-ui must run on exactly macos-26 with app's Xcode pin and macos-15-intel with Xcode 26.3: %+v", ui.Strategy.Matrix.Include)
	}
	// native-tests has the same two entries as native-ui: macos-26 with app's pin and macos-15-intel with Xcode 26.3, because
	// macos-26-intel freezes (docs/handoffs/ci-runner-health.md). macos-26-intel keeps the app's pin in its informational job.
	tests := ci.Jobs["native-tests"]
	if !slices.EqualFunc(tests.Strategy.Matrix.Include, wantUI, maps.Equal[map[string]string]) || tests.RunsOn != "${{ matrix.os }}" ||
		tests.Env["DEVELOPER_DIR"] != "${{ matrix.developer_dir }}" || tests.Env["EXPECTED_XCODE_VERSION"] != "${{ matrix.xcode_version }}" ||
		tests.Env["EXPECTED_XCODE_BUILD"] != "${{ matrix.xcode_build }}" {
		t.Errorf("native-tests must run on exactly macos-26 with app's Xcode pin and macos-15-intel with Xcode 26.3: %+v", tests.Strategy.Matrix.Include)
	}
	informational := intel.Jobs["native-tests-macos-26-intel"]
	if informational.RunsOn != "macos-26-intel" {
		t.Errorf("the informational Intel job must stay on macos-26-intel: %q", informational.RunsOn)
	}
	for _, key := range []string{"DEVELOPER_DIR", "EXPECTED_XCODE_VERSION", "EXPECTED_XCODE_BUILD"} {
		if informational.Env[key] != app[key] {
			t.Errorf("native-tests-macos-26-intel must share app's %s: %q vs %q", key, informational.Env[key], app[key])
		}
	}
	if release.Jobs["notarize"].Env["DEVELOPER_DIR"] != app["DEVELOPER_DIR"] {
		t.Error("notarize must build with the same Xcode as the app job")
	}
	// apple-toolchain.sh records the Go version, so every job that runs it needs Go installed first.
	for workflow, jobs := range map[string]map[string]job{"ci.yml": ci.Jobs, "distribution.yml": release.Jobs} {
		for name, definition := range jobs {
			goReady := false
			for _, step := range definition.Steps {
				goReady = goReady || strings.HasPrefix(step.Uses, "actions/setup-go@")
				if strings.Contains(step.Run, "scripts/apple-toolchain.sh") && !goReady {
					t.Errorf("%s job %s runs apple-toolchain.sh before a setup-go step", workflow, name)
				}
			}
		}
	}
}

// A cold or broken IconServices agent blocks every NSAlert, so graphical steps live only in native-ui,
// after a measured warm-up. native-tests stays non-graphical.
func TestIconServicesWarmUpPrecedesGraphicalSteps(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct{ Steps []struct{ Run string } }
	}
	readWorkflow(t, "ci.yml", &workflow)
	for name, job := range workflow.Jobs {
		warm, graphical := -1, 0
		for index, step := range job.Steps {
			if strings.Contains(step.Run, "native/tests/wait-for-icon-services.sh") {
				warm = index
			}
			if strings.Contains(step.Run, "-ui-tests.sh") {
				graphical++
				if warm < 0 {
					t.Errorf("%s step %d runs graphical tests before the IconServices warm-up", name, index)
				}
			}
		}
		if want := map[string]int{"native-ui": 2}[name]; graphical != want {
			t.Errorf("%s has %d graphical steps, want %d", name, graphical, want)
		}
	}
	for _, step := range workflow.Jobs["native-tests"].Steps {
		if strings.Contains(step.Run, "wait-for-icon-services.sh") {
			t.Error("native-tests has no graphical steps and needs no IconServices warm-up")
		}
	}
}

func TestRequiredCheckCoversEveryValidation(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			Name            string
			If              string
			RunsOn          string `yaml:"runs-on"`
			Timeout         int    `yaml:"timeout-minutes"`
			ContinueOnError bool   `yaml:"continue-on-error"`
			Needs           []string
			Strategy        struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					OS    []string
					Shard []int
					Scope []string
				}
			}
			Steps []struct {
				Run, If         string
				Env             map[string]string
				ContinueOnError bool `yaml:"continue-on-error"`
			}
		}
	}
	readWorkflow(t, "ci.yml", &workflow)
	gate := workflow.Jobs["ci-required"]
	// The whole script and its input, so nothing can widen it: success only, and a skipped, cancelled or neutral job fails the aggregate.
	const gateScript = `if printf '%s' "$RESULTS" | jq -e 'all(.[]; .result == "success")' >/dev/null; then
  echo 'All required validation jobs passed.'
else
  echo 'Required validation jobs did not pass.' >&2
  exit 1
fi
`
	if gate.If != "always()" || len(gate.Steps) != 1 || gate.Steps[0].If != "" || gate.Steps[0].Run != gateScript ||
		len(gate.Steps[0].Env) != 1 || gate.Steps[0].Env["RESULTS"] != "${{ toJSON(needs) }}" { // an empty RESULTS passes jq's all()
		t.Fatal("aggregate check no longer rejects incomplete validation")
	}
	// macos-26-intel freezes the runner (docs/handoffs/ci-runner-health.md), so its run of the native tests is informational. It lives
	// in its own workflow: a failed job there cannot make the CI run's conclusion a failure, and Distribution and the Linux
	// repositories build only from a successful CI run.
	var intel struct {
		Name        string
		On          map[string]any `yaml:"on"`
		Concurrency struct{ Group string }
		Jobs        map[string]struct {
			Name   string
			RunsOn string `yaml:"runs-on"`
			Steps  []struct{ Run string }
		}
	}
	readWorkflow(t, "native-tests-intel.yml", &intel)
	info := intel.Jobs["native-tests-macos-26-intel"]
	runsNative := false
	for _, step := range info.Steps {
		runsNative = runsNative || strings.Contains(step.Run, "bash scripts/test-native.sh")
	}
	if len(intel.Jobs) != 1 || info.RunsOn != "macos-26-intel" || !strings.Contains(info.Name, "informational") || !runsNative {
		t.Error("native-tests-intel.yml must keep running the native tests on macos-26-intel as one job named informational")
	}
	// A group shared with ci.yml would let the two workflows cancel each other on a pull request.
	if !strings.HasPrefix(intel.Concurrency.Group, "native-intel-") {
		t.Errorf("native-tests-intel.yml needs its own concurrency group, got %q", intel.Concurrency.Group)
	}
	// The script leads its own process group only on Actions: elsewhere its caller (agent-heavy, Ctrl-C) owns the group, and a
	// script that left it would survive their signals.
	script, err := os.ReadFile("../../scripts/test-native.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `if [[ ${GITHUB_ACTIONS:-} == true && ${NATIVE_TESTS_OWN_GROUP:-} != 1 ]]; then`) ||
		!strings.Contains(string(script), `setpgid(0, 0) or die`) {
		t.Error("scripts/test-native.sh must move into its own process group only when GITHUB_ACTIONS is true, and fail if that fails")
	}
	for _, trigger := range []string{"push", "pull_request", "workflow_dispatch"} {
		if _, ok := intel.On[trigger]; !ok {
			t.Errorf("native-tests-intel.yml must run on %s like ci.yml", trigger)
		}
	}
	for name := range workflow.Jobs {
		if strings.Contains(name, "macos-26-intel") {
			t.Errorf("%s belongs in native-tests-intel.yml, outside the CI run's conclusion", name)
		}
	}
	for _, workflowName := range []string{"distribution.yml", "linux-repositories.yml"} {
		data, err := os.ReadFile("../../.github/workflows/" + workflowName)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), intel.Name) {
			t.Errorf("%s must not depend on the informational workflow", workflowName)
		}
	}
	if !slices.Contains(gate.Needs, "native-tests") {
		t.Error("the required native tests (macos-26 and macos-15-intel) must feed ci-required")
	}
	for name, job := range workflow.Jobs {
		if name != "ci-required" && (!slices.Contains(gate.Needs, name) || job.If != "") {
			t.Errorf("%s must always run and be required", name)
		}
		if job.ContinueOnError {
			t.Errorf("%s ignores failures", name)
		}
		for _, step := range job.Steps {
			// Only action steps (evidence upload, cache save) may be conditional.
			if step.ContinueOnError || (step.Run != "" && step.If != "") {
				t.Errorf("%s may skip or ignore a validation step", name)
			}
		}
	}
	for name, commands := range map[string][]string{
		"commit-policy":         {"go run -p 2 ./cmd/queue-tool check-commits", `--github-repository "$GITHUB_REPOSITORY"`},
		"tokens":                {"go run -p 2 ./cmd/queue-tool tokens --check"},
		"macos-tests":           {"bash scripts/test-go-runtime.sh '${{ matrix.scope }}'"},
		"linux-tests":           {"bash scripts/test-go-runtime.sh '${{ matrix.scope }}'"},
		"windows-tests":         {"bash scripts/test-go-windows.sh '${{ matrix.scope }}'", "bash scripts/test-go-windows-clock.sh '${{ matrix.scope }}'"},
		"windows-app-tests":     {"dotnet test windows/AgentQueue.Core.Tests"},
		"windows-app":           {"dotnet build windows/AgentQueue/AgentQueue.csproj --configuration Release --runtime win-x64 -p:RestoreLockedMode=true", "dotnet publish windows/AgentQueue/AgentQueue.csproj", "./scripts/test-windows-app.ps1"},
		"windows-app-supervise": {"go build -p 2 -trimpath -o windows/publish/agent-heavy.exe ./cmd/agent-heavy", "./scripts/test-windows-app-supervise.ps1"},
		"windows-installer":     {"./scripts/test-windows-installer.ps1"},
		"windows-update":        {"./scripts/test-windows-update.ps1"},
		"windows-winget":        {"./scripts/test-winget-manifest.ps1"},
		"tooling-tests":         {"bash scripts/test-go-tooling.sh '${{ matrix.shard }}'"},
		"macos-source-checks":   {"bash scripts/test-go-tooling.sh macos"},
		"native-tests":          {"bash scripts/test-native.sh"},
		"native-ui":             {"bash native/tests/run-resume-ui-tests.sh ", "bash native/tests/run-bootstrap-ui-tests.sh "},
		"cross-platform-vet":    {"bash scripts/cross-vet.sh"},
	} {
		for _, command := range commands {
			found := false
			for _, step := range workflow.Jobs[name].Steps {
				found = found || strings.Contains(step.Run, command)
			}
			if !found {
				t.Errorf("%s omits %q", name, command)
			}
		}
	}
	for _, name := range []string{"macos-tests", "linux-tests", "windows-tests", "tooling-tests", "native-tests", "native-ui"} {
		job := workflow.Jobs[name]
		if job.Timeout != 20 || job.Strategy.FailFast == nil || *job.Strategy.FailFast {
			t.Errorf("%s must keep its 20-minute budget and run every matrix entry", name)
		}
	}
	// The app ships for Apple Silicon and Intel, and no partition may drop out.
	// macos-tests keeps macOS 15 (the deployment target). native-tests has macos-26 and macos-15-intel entries, pinned in
	// TestXcodeToolchainAndMacOS15Coverage.
	for name, labels := range map[string][]string{"macos-tests": {"macos-15", "macos-15-intel"}} {
		job := workflow.Jobs[name]
		if job.RunsOn != "${{ matrix.os }}" || !slices.Equal(job.Strategy.Matrix.OS, labels) {
			t.Errorf("%s must run on both architectures: %s %v", name, job.RunsOn, job.Strategy.Matrix.OS)
		}
	}
	if job := workflow.Jobs["linux-tests"]; job.RunsOn != "${{ matrix.os }}" || !slices.Equal(job.Strategy.Matrix.OS, []string{"ubuntu-24.04"}) {
		t.Errorf("linux-tests must run on ubuntu-24.04: %s %v", job.RunsOn, job.Strategy.Matrix.OS)
	}
	// Windows runs on both hosted images the support floor names, with every partition.
	if windows := workflow.Jobs["windows-tests"]; windows.RunsOn != "${{ matrix.os }}" ||
		!slices.Equal(windows.Strategy.Matrix.OS, []string{"windows-2022", "windows-2025"}) ||
		!slices.Equal(windows.Strategy.Matrix.Scope, []string{"backend-1", "backend-2", "backend-3", "other"}) {
		t.Errorf("windows-tests must run both partitions on windows-2022 and windows-2025: %s %v", windows.RunsOn, windows.Strategy.Matrix)
	}
	// The Windows app builds and launches on the hosted image the support floor names for new work.
	for _, name := range []string{"windows-app-tests", "windows-app", "windows-app-supervise", "windows-installer", "windows-update", "windows-winget"} {
		if workflow.Jobs[name].RunsOn != "windows-2025" {
			t.Errorf("%s must run on windows-2025: %s", name, workflow.Jobs[name].RunsOn)
		}
	}
	for _, name := range []string{"macos-tests", "linux-tests"} {
		if !slices.Equal(workflow.Jobs[name].Strategy.Matrix.Scope, []string{"core-1", "core-2", "core-3", "https"}) {
			t.Errorf("%s is missing a Go test partition", name)
		}
	}
	if !slices.Equal(workflow.Jobs["tooling-tests"].Strategy.Matrix.Shard, []int{1, 2, 3}) {
		t.Error("a tooling shard is missing")
	}
}

func TestWorkflowActionsArePinnedByCommit(t *testing.T) {
	pinned := regexp.MustCompile(`@[0-9a-f]{40}$`)
	for _, name := range []string{"ci.yml", "distribution.yml", "native-tests-intel.yml"} {
		var workflow struct {
			Jobs map[string]struct{ Steps []struct{ Uses string } }
		}
		readWorkflow(t, name, &workflow)
		for job, definition := range workflow.Jobs {
			for _, step := range definition.Steps {
				if step.Uses != "" && !strings.HasPrefix(step.Uses, "./") && !pinned.MatchString(step.Uses) {
					t.Errorf("%s job %s does not pin its action by full commit SHA: %s", name, job, step.Uses)
				}
			}
		}
	}
}

// Pull requests must never write Go caches, and a cache save must not be able to
// skip or follow a validation step.
func TestGoCachesAreRestoredPerJobAndSavedOnlyFromMain(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				ID, Uses, If string
				With         map[string]string
			}
		}
	}
	readWorkflow(t, "ci.yml", &workflow)
	const save = "actions/cache/save@"
	const mainOnly = "github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-cache.outputs.cache-hit != 'true'"
	goJobs := 0
	for name, job := range workflow.Jobs {
		usesGo, restored := false, false
		for index, step := range job.Steps {
			switch {
			case strings.HasPrefix(step.Uses, "actions/setup-go@"):
				usesGo = true
				if step.With["cache"] != "false" {
					t.Errorf("%s lets setup-go write a shared cache from any branch", name)
				}
			case strings.HasPrefix(step.Uses, "actions/cache@"):
				t.Errorf("%s saves a cache implicitly", name)
			case strings.HasPrefix(step.Uses, "actions/cache/restore@"):
				restored = step.ID == "go-cache" && step.If == "" && strings.HasSuffix(step.With["key"], "-${{ github.sha }}")
			case strings.HasPrefix(step.Uses, save):
				if step.If != mainOnly || index != len(job.Steps)-1 || step.With["key"] != "${{ steps.go-cache.outputs.cache-primary-key }}" {
					t.Errorf("%s saves a Go cache outside main or before validation finishes", name)
				}
			}
		}
		if usesGo {
			goJobs++
			if !restored || !strings.HasPrefix(job.Steps[len(job.Steps)-1].Uses, save) {
				t.Errorf("%s must restore its own Go cache and save it last", name)
			}
		}
	}
	if goJobs == 0 {
		t.Fatal("no Go jobs found")
	}
}

// No setup-go cache is saved, so notarized tests reuse CI's backend cache from
// main, read-only, before running them.
func TestNotarizedTestsRestoreTheBackendCacheReadOnly(t *testing.T) {
	type workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	var release, ci workflow
	readWorkflow(t, "distribution.yml", &release)
	readWorkflow(t, "ci.yml", &ci)
	var saved map[string]string
	var action string
	for _, step := range ci.Jobs["macos-tests"].Steps {
		if strings.HasPrefix(step.Uses, "actions/cache/restore@") {
			saved, action = step.With, step.Uses
		}
	}
	backend := func(key string) string {
		return strings.ReplaceAll(strings.ReplaceAll(key, "${{ matrix.scope }}", "core-1"), "${{ github.sha }}", "${{ needs.source.outputs.automation_sha }}")
	}
	restores, tested := 0, false
	for _, step := range release.Jobs["notarized-tests"].Steps {
		switch {
		case strings.HasPrefix(step.Uses, "actions/setup-go@") && step.With["cache"] != "false":
			t.Fatal("notarized tests must not use setup-go's cache, which nothing saves")
		case strings.HasPrefix(step.Uses, "actions/cache@"), strings.HasPrefix(step.Uses, "actions/cache/save@"):
			t.Fatal("notarized tests must not write a Go cache")
		case strings.HasPrefix(step.Uses, "actions/cache/restore@"):
			// The cache version hashes the paths and the action's compression, so both must match CI's.
			if tested || saved == nil || step.Uses != action || step.With["path"] != saved["path"] ||
				step.With["key"] != backend(saved["key"]) || step.With["restore-keys"] != backend(saved["restore-keys"]) {
				t.Fatalf("notarized tests must restore CI's backend cache before testing, with CI's action, paths and keys: %v", step.With)
			}
			restores++
		case strings.Contains(step.Run, "scripts/test-"):
			tested = true
		}
	}
	if restores != 1 || !tested {
		t.Fatalf("notarized tests restore %d Go caches and test=%v, want exactly one before the tests", restores, tested)
	}
}

// A path filter would leave the required check pending, and an App token or an
// API commit would bypass job permissions.
func TestWorkflowsHaveNoPathFiltersOrAppTokens(t *testing.T) {
	for _, name := range []string{"ci.yml", "distribution.yml"} {
		var workflow struct {
			On map[string]struct {
				Paths       []string
				PathsIgnore []string `yaml:"paths-ignore"`
			}
		}
		readWorkflow(t, name, &workflow)
		for event, filter := range workflow.On {
			if len(filter.Paths)+len(filter.PathsIgnore) != 0 {
				t.Errorf("%s filters %s by path", name, event)
			}
		}
		data, err := os.ReadFile("../../.github/workflows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"create-github-app-token", "HOMEBREW_SYNC", "createCommitOnBranch"} {
			if strings.Contains(string(data), banned) {
				t.Errorf("%s uses %s", name, banned)
			}
		}
	}
}

func TestWorkflowPreservesDownloadedArtifacts(t *testing.T) {
	// Checkout cleans untracked and ignored workspace files by default. Main
	// publication previously downloaded dist first, then deleted it at checkout.
	var workflow struct {
		Jobs map[string]struct{ Steps []struct{ Uses string } }
	}
	readWorkflow(t, "distribution.yml", &workflow)
	if len(workflow.Jobs) == 0 {
		t.Fatal("workflow contains no jobs")
	}
	for job, definition := range workflow.Jobs {
		downloaded := false
		for _, step := range definition.Steps {
			if downloaded && strings.HasPrefix(step.Uses, "actions/checkout@") {
				t.Errorf("%s: checkout can delete downloaded artifacts; check out before downloading", job)
			}
			downloaded = downloaded || strings.HasPrefix(step.Uses, "actions/download-artifact@")
		}
	}
}

func TestNotarizationIsOneNotarytoolPackagingStep(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			If          string            `yaml:"if"`
			Environment environmentName   `yaml:"environment"`
			Permissions map[string]string `yaml:"permissions"`
			Env         map[string]string `yaml:"env"`
			Steps       []struct {
				Run             string            `yaml:"run"`
				Uses            string            `yaml:"uses"`
				If              string            `yaml:"if"`
				ContinueOnError bool              `yaml:"continue-on-error"`
				Env             map[string]string `yaml:"env"`
				With            map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readWorkflow(t, "distribution.yml", &workflow)
	signing := workflow.Jobs["notarize"]
	// Xcode 16.4's notarytool 1.0.0 (38) traps before returning an ID; the build Xcode's own notarytool must be 1.1.0 or newer.
	if !regexp.MustCompile(`^/Applications/Xcode_26(\.[0-9]+)*\.app/Contents/Developer$`).MatchString(signing.Env["DEVELOPER_DIR"]) ||
		signing.Env["MINIMUM_NOTARYTOOL_VERSION"] != "1.1.0" || signing.Env["NOTARY_DEVELOPER_DIR"] != "" {
		t.Fatalf("notarytool must come from the pinned Xcode 26.x build Xcode, with no separate pin: %v", signing.Env)
	}
	if signing.If != "" || signing.Environment != "apple-signing" || signing.Permissions["actions"] != "read" {
		t.Fatal("signing must keep the protected validated-source dependency and read-only artifact access")
	}
	verified, packaged := false, 0
	for _, step := range signing.Steps {
		if step.ContinueOnError {
			t.Fatal("notarization must stop after any failed signing, Apple acceptance or stapling step")
		}
		if strings.Contains(step.Run, "verify-app --app") {
			verified = true
		}
		for _, secret := range []string{"APPLE_DEVELOPER_ID_P12_BASE64", "APPLE_DEVELOPER_ID_P12_PASSWORD", "APPLE_NOTARY_KEY_P8"} {
			if value, ok := step.Env[secret]; ok {
				if value != "${{ secrets."+secret+" }}" || step.Run != `scripts/with-apple-signing.sh scripts/macos-signing.sh package 'prepared-app/Agent Queue.app' dist "$BUILD_VERSION"` {
					t.Fatalf("credentials must reach only the wrapped notarytool packaging step: %q", step.Run)
				}
			}
		}
		if strings.Contains(step.Run, "macos-signing.sh package") {
			if step.Env["NOTARY_APP_SUBMISSION_ID"] != "${{ inputs.app_submission_id }}" {
				t.Fatal("the optional app submission ID must reach packaging through the environment")
			}
			if !verified || step.If != "" {
				t.Fatal("packaging must follow app verification and run unconditionally")
			}
			packaged++
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			// Crash reports are short-lived diagnostics, not release evidence.
			retention := "90"
			if strings.HasPrefix(step.With["name"], "notarytool-crash-reports-") {
				retention = "7"
			}
			if !strings.Contains(step.With["name"], "github.run_attempt") || step.With["overwrite"] == "true" || step.With["retention-days"] != retention {
				t.Fatalf("reruns must preserve earlier uploads under attempt-scoped names: %+v", step.With)
			}
			if strings.HasPrefix(step.With["name"], "Apple-notarization-logs-") && step.If != "always()" {
				t.Fatal("Apple submission logs must survive a rejected or timed-out submission")
			}
		}
	}
	if packaged != 1 {
		t.Fatalf("expected exactly one notarytool packaging step, found %d", packaged)
	}
	for _, job := range []string{"notarized-tests", "publish", "delivery"} {
		found := false
		for _, step := range workflow.Jobs[job].Steps {
			if strings.HasPrefix(step.Uses, "actions/download-artifact@") {
				found = step.With["name"] == "${{ needs.notarize.outputs.artifact_name }}"
			}
		}
		if !found {
			t.Errorf("%s must consume the exact successful signing attempt's artifact", job)
		}
	}
}

func TestDistributionWorkflowTrustAndTopology(t *testing.T) {
	type step struct {
		Uses, Run string
		With      map[string]string
	}
	type job struct {
		Needs       []string
		If          string
		Environment environmentName
		Permissions map[string]string
		Steps       []step
		Env         map[string]string
	}
	type flow struct {
		Permissions map[string]string
		Concurrency struct {
			Group  string
			Cancel any `yaml:"cancel-in-progress"`
		}
		Jobs map[string]job
	}
	var ci, dist flow
	readWorkflow(t, "ci.yml", &ci)
	readWorkflow(t, "distribution.yml", &dist)
	for _, name := range []string{"source", "notarize", "notarized-tests", "publish", "delivery", "homebrew-sync"} {
		if _, ok := ci.Jobs[name]; ok {
			t.Errorf("CI still performs distribution: %s", name)
		}
	}
	if dist.Permissions["contents"] != "read" || dist.Permissions["actions"] != "read" || dist.Concurrency.Cancel != false || !strings.Contains(dist.Concurrency.Group, "inputs.build_run_id || github.event.workflow_run.id") {
		t.Fatal("distribution lost read-only default or source-build serialization")
	}
	if !strings.HasPrefix(ci.Concurrency.Group, "ci-") || !strings.Contains(ci.Concurrency.Group, "github.run_id") || dist.Concurrency.Group != "ci-${{ inputs.build_run_id || github.event.workflow_run.id }}" {
		t.Fatal("distribution must share the original main CI run's concurrency lock")
	}
	for name, want := range map[string][]string{"notarize": {"source"}, "notarized-tests": {"source", "notarize"}, "publish": {"source", "notarize", "notarized-tests", "windows"}, "delivery": {"source", "publish", "notarize"}} {
		if !reflect.DeepEqual(dist.Jobs[name].Needs, want) {
			t.Errorf("%s gate topology: %v", name, dist.Jobs[name].Needs)
		}
	}
	// A superseded build publishes nothing, so it must not deliver a feed for it.
	if dist.Jobs["delivery"].If != "needs.publish.outputs.published == 'true'" {
		t.Errorf("delivery must run only after a real publication: %q", dist.Jobs["delivery"].If)
	}
	for name, j := range dist.Jobs {
		if name == "notarize" {
			if j.Environment != "apple-signing" {
				t.Error("signing environment missing")
			}
		} else if name == "delivery" || name == "windows-delivery" {
			if j.Environment != "github-pages" {
				t.Errorf("%s must deploy through the github-pages environment", name)
			}
		} else if name == "windows" {
			// The certificate secret sits in this environment, so a branch cannot reach it (docs/windows-signing.md).
			if j.Environment != "windows-signing" {
				t.Error("windows must sign through the windows-signing environment")
			}
		} else if j.Environment != "" {
			t.Errorf("%s unnecessarily receives Apple environment", name)
		}
		if name != "publish" && j.Permissions["contents"] == "write" {
			t.Errorf("%s can publish before acceptance", name)
		}
		for _, s := range j.Steps {
			if strings.Contains(s.Run, "build-app") || strings.Contains(s.Run, "cat VERSION") {
				t.Errorf("%s rebuilds source or uses automation VERSION", name)
			}
			if strings.HasPrefix(s.Uses, "actions/checkout@") {
				ref := "${{ needs.source.outputs.automation_sha }}"
				if name == "source" {
					ref = "${{ github.sha }}"
				}
				if name == "windows" {
					// No Windows artifact exists to verify, so the job builds the exact commit CI verified.
					ref = "${{ needs.source.outputs.sha }}"
				}
				if s.With["ref"] != ref || s.With["persist-credentials"] != "false" {
					t.Errorf("%s has unpinned or credentialed checkout: %v", name, s.With)
				}
			}
			if strings.Contains(s.Run, "GITHUB_ENV") && strings.Contains(s.Run, "GITHUB_RUN_ID=") {
				t.Fatal("distribution overwrites built-in execution identity")
			}
		}
	}
	if dist.Jobs["publish"].Permissions["contents"] != "write" {
		t.Fatal("publication permissions missing")
	}
	body, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, guard := range []string{"types: [completed]", "branches: [main]", "github.ref == 'refs/heads/main'", "github.event.workflow_run.conclusion == 'success'", "github.event.workflow_run.event == 'push'", "github.event.workflow_run.path == '.github/workflows/ci.yml'", "github.event.workflow_run.repository.full_name == github.repository", "github.event.workflow_run.head_repository.full_name == github.repository", "required: true", "--commit \"$BUILD_SHA\"", "scripts/distribution-publish.sh dist"} {
		if !strings.Contains(string(body), guard) {
			t.Errorf("missing source/publication guard %s", guard)
		}
	}
}

// Without an explicit bash shell a step has no pipefail, so a failure piped into
// tee reports success. Delivery verification hid a tooling mismatch that way.
func TestWorkflowPipelinesFailWhenAnyCommandFails(t *testing.T) {
	type step struct {
		Name, Run, Shell string
	}
	for _, name := range []string{"ci.yml", "distribution.yml"} {
		var flow struct {
			Jobs map[string]struct{ Steps []step }
		}
		readWorkflow(t, name, &flow)
		for job, definition := range flow.Jobs {
			for _, item := range definition.Steps {
				if strings.Contains(item.Run, "| tee") && item.Shell != "bash" {
					t.Errorf("%s job %s step %q pipes into tee without shell: bash", name, job, item.Name)
				}
			}
		}
	}
}

// environmentName reads a job environment written as a name or as a mapping.
type environmentName string

func (e *environmentName) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*e = environmentName(node.Value)
		return nil
	}
	var mapping struct{ Name string }
	if err := node.Decode(&mapping); err != nil {
		return err
	}
	*e = environmentName(mapping.Name)
	return nil
}

// The delivery job deploys through GitHub Pages only: no repository write, no
// App token, and the Sparkle key reaches exactly one
// step's environment and never an argument.
func TestDeliveryJobShapeAndPagesDeployment(t *testing.T) {
	type step struct {
		Name, Uses, Run, Shell, If string
		With                       map[string]string
		Env                        map[string]string
	}
	var dist struct {
		Jobs map[string]struct {
			Permissions map[string]string
			Environment environmentName
			Env         map[string]string
			Steps       []step
		}
	}
	readWorkflow(t, "distribution.yml", &dist)
	job := dist.Jobs["delivery"]
	wantPermissions := map[string]string{"contents": "read", "pages": "write", "id-token": "write"}
	if job.Environment != "github-pages" || !reflect.DeepEqual(job.Permissions, wantPermissions) {
		t.Fatalf("delivery job trust: %+v", job)
	}
	for name, value := range job.Env {
		if strings.Contains(value, "secrets.") {
			t.Errorf("job env %s binds a secret for every step", name)
		}
	}
	var prepare, upload, deploy, verify *step
	for index, item := range job.Steps {
		switch {
		case strings.Contains(item.Run, "queue-pages\" prepare"):
			prepare = &job.Steps[index]
		case strings.Contains(item.Run, "queue-pages\" verify-live"):
			verify = &job.Steps[index]
		case strings.HasPrefix(item.Uses, "actions/upload-pages-artifact@"):
			upload = &job.Steps[index]
		case strings.HasPrefix(item.Uses, "actions/deploy-pages@"):
			deploy = &job.Steps[index]
		}
		// Only the prepare step may hold the key. Other steps may test it for presence as a boolean.
		for name, value := range item.Env {
			holdsKey := strings.Contains(value, "secrets.SPARKLE_ED_PRIVATE_KEY")
			if holdsKey && item.Name != "Verify the release, sign the feed and assemble the site" && value != "${{ secrets.SPARKLE_ED_PRIVATE_KEY != '' }}" {
				t.Errorf("Sparkle key leaked into step %q through %s", item.Name, name)
			}
		}
		for _, leak := range secretLeaks(item.Env, item.Run, item.Shell) {
			t.Errorf("step %q: %s", item.Name, leak)
		}
	}
	if prepare == nil || prepare.Shell != "bash" || prepare.Env["SPARKLE_ED_PRIVATE_KEY"] != "${{ secrets.SPARKLE_ED_PRIVATE_KEY }}" || prepare.Env["GH_TOKEN"] != "${{ github.token }}" ||
		!strings.Contains(prepare.Run, "--expected-tag \"$BUILD_TAG\"") || !strings.Contains(prepare.Run, "--artifact-dir dist") || !strings.Contains(prepare.Run, "--site-dir site") ||
		!strings.Contains(prepare.Run, "--result-file \"$GITHUB_OUTPUT\"") || !strings.Contains(prepare.Run, "sign_update") || strings.Contains(prepare.Run, "go run") {
		t.Fatalf("prepare step: %+v", prepare)
	}
	for _, flag := range []string{"-s ", "--ed-key "} {
		if strings.Contains(prepare.Run, flag) {
			t.Fatalf("the key must never be an argument: %s", flag)
		}
	}
	// A superseded or already-current run deploys nothing and still succeeds.
	for _, item := range []*step{upload, deploy, verify} {
		if item == nil || item.If != "steps.prepare.outputs.deploy == 'true'" {
			t.Fatalf("deployment steps must run only when prepare decided to deploy: %+v", item)
		}
	}
	if upload.With["path"] != "${{ runner.temp }}/site" || !strings.Contains(verify.Run, "--output-dir \"$RUNNER_TEMP/site\"") || !strings.Contains(verify.Run, "--artifact-dir dist") {
		t.Fatalf("assembled site must be uploaded and read back: %+v %+v", upload, verify)
	}
	if len(deploy.Env) != 0 {
		t.Errorf("step %q needs no environment: %v", deploy.Name, deploy.Env)
	}
	// The Mac's delivery only carries the live Windows feed, and only when the owner's repository variable is on (see TestWindowsFeedIsSwitchedOffWithoutTheOwnersVariable).
	keep := map[string]string{"KEEP_WINDOWS_FEED": "${{ vars.WINDOWS_UPDATE_FEED == 'true' }}"}
	if !reflect.DeepEqual(verify.Env, keep) || prepare.Env["KEEP_WINDOWS_FEED"] != keep["KEEP_WINDOWS_FEED"] {
		t.Errorf("step %q needs only the carry switch: %v", verify.Name, verify.Env)
	}
}

// The Windows update feed (ADR 0015) is on only by one explicit repository variable, WINDOWS_UPDATE_FEED=true: a secret or a committed key alone switches nothing on. It is its own job
// after the Mac's delivery, so a missing or failed Windows build never holds up or changes the macOS feed and homepage; its private key reaches exactly one step of that job, by env,
// never in a script; and what it signs is the installer its own run's windows job built, by the hash that job recorded.
func TestWindowsFeedIsSwitchedOffWithoutTheOwnersVariable(t *testing.T) {
	type step struct {
		Name, Uses, Run, Shell, If, ID string
		Env                            map[string]string
	}
	type job struct {
		Needs       []string
		If          string
		Environment environmentName
		Outputs     map[string]string
		Steps       []step
	}
	var dist struct{ Jobs map[string]job }
	readWorkflow(t, "distribution.yml", &dist)
	raw, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	// The key is named as a secret in exactly two places, each one env line of the Windows feed job: the presence test and the one step that signs. Inline in a script, in a
	// comment's expression, through the secrets object or in any other job it would be a leak.
	const key = "secrets.WINDOWS_UPDATE_ED_PRIVATE_KEY"
	lines := regexp.MustCompile(`(?m)^ +[A-Z_]+: \$\{\{ `+regexp.QuoteMeta(key)+`( != '')? \}\}$`).FindAllString(text, -1)
	if strings.Count(text, key) != 2 || len(lines) != 2 {
		t.Errorf("the Windows update key must be named by exactly two env lines (%d mentions, %d env lines)", strings.Count(text, key), len(lines))
	}
	for _, leak := range []string{"toJSON(secrets)", "secrets[", "secrets.*", "WINDOWS_UPDATE_ED_PRIVATE_KEY=", "${WINDOWS_UPDATE_ED_PRIVATE_KEY"} {
		if strings.Contains(text, leak) {
			t.Errorf("the workflow reaches the secrets another way: %s", leak)
		}
	}
	for name, j := range dist.Jobs {
		for _, item := range j.Steps {
			for variable, value := range item.Env {
				if !strings.Contains(value, key) {
					continue
				}
				switch {
				case name == "windows-delivery" && item.Name == "Require the signing configuration" && variable == "HAS_WINDOWS_UPDATE_KEY" && value == "${{ "+key+" != '' }}":
				case name == "windows-delivery" && item.Name == "Verify the release, sign both feeds and assemble the site" && variable == "WINDOWS_UPDATE_ED_PRIVATE_KEY" && value == "${{ "+key+" }}":
				default:
					t.Errorf("the Windows update key reached step %q of %s through %s", item.Name, name, variable)
				}
			}
			if strings.Contains(item.Run, "WINDOWS_UPDATE_ED_PRIVATE_KEY") && name != "windows-delivery" {
				t.Errorf("%s names the Windows key in a script", name)
			}
		}
	}
	// The Mac's delivery neither waits for the Windows build nor ever holds its key, and the Windows feed job comes after it and after the publication that holds the installer.
	if slices.Contains(dist.Jobs["delivery"].Needs, "windows") {
		t.Error("delivery must not wait for the Windows job")
	}
	wd := dist.Jobs["windows-delivery"]
	for _, need := range []string{"source", "notarize", "publish", "delivery", "windows"} {
		if !slices.Contains(wd.Needs, need) {
			t.Errorf("windows-delivery must come after %s", need)
		}
	}
	for _, want := range []string{"vars.WINDOWS_UPDATE_FEED == 'true'", "needs.delivery.result == 'success'", "needs.publish.outputs.windows == 'true'", "needs.windows.result == 'success'", "!cancelled()"} {
		if !strings.Contains(wd.If, want) {
			t.Errorf("windows-delivery must run only when %s: %s", want, wd.If)
		}
	}
	if wd.Environment != "github-pages" {
		t.Error("the Windows feed deploys through github-pages")
	}
	// A key or a file alone decides nothing: no condition of any job or step looks at the committed key or at a secret.
	for name, j := range dist.Jobs {
		conditions := []string{j.If}
		for _, item := range j.Steps {
			conditions = append(conditions, item.If)
		}
		for _, condition := range conditions {
			if strings.Contains(condition, "update-public-key") || strings.Contains(condition, "hashFiles") || (strings.Contains(condition, "secrets.") && !strings.Contains(condition, "!=")) {
				t.Errorf("%s switches on something other than the variable: %q", name, condition)
			}
		}
	}
	// publish waits for the Windows job and is never held by its failure.
	publish := dist.Jobs["publish"]
	if !slices.Contains(publish.Needs, "windows") || !strings.Contains(publish.If, "!cancelled()") || !strings.Contains(publish.If, "needs.notarized-tests.result == 'success'") || strings.Contains(publish.If, "needs.windows.result == 'success'") {
		t.Errorf("publish must wait for windows without requiring it: %v %q", publish.Needs, publish.If)
	}
	for _, item := range publish.Steps {
		if strings.HasPrefix(item.Name, "Download the Windows installer") || item.Name == "Stage only that installer" {
			if !strings.Contains(item.If, "vars.WINDOWS_UPDATE_FEED == 'true'") || !strings.Contains(item.If, "needs.windows.outputs.signed == 'true'") {
				t.Errorf("the installer is fetched into the release only for a signed build with the feed on: %+v", item)
			}
		}
	}
	// The Windows job looks at the switch itself, requires a signed build and a signer when it is on, and builds the app to trust the key only then.
	windows := dist.Jobs["windows"]
	for _, output := range []string{"installer_sha256", "installer_name", "signed", "feed", "update_public_key", "artifact_name"} {
		if windows.Outputs[output] == "" {
			t.Errorf("the windows job must report %s", output)
		}
	}
	for _, item := range windows.Steps {
		switch item.Name {
		case "Look at the Windows update feed switch":
			if item.ID != "feed" || !strings.Contains(item.Run, "-ne 'true'") || !strings.Contains(item.Run, "enabled=false") || !strings.Contains(item.Run, "WINDOWS_SIGNING_SIGNER") || !strings.Contains(item.Run, "WINDOWS_SIGNING_THUMBPRINT") ||
				item.Env["WINDOWS_UPDATE_FEED"] != "${{ vars.WINDOWS_UPDATE_FEED }}" {
				t.Errorf("the switch step: %+v", item)
			}
		case "Build the app and the helpers":
			if !strings.Contains(item.Run, "if ($env:FEED_ENABLED -eq 'true') { $options.UpdatePublicKey") || !strings.Contains(item.Run, "$options.UpdateSigner = $env:UPDATE_SIGNER") || strings.Contains(item.Run, "update-public-key") {
				t.Errorf("the app is built to trust the key and demand the signer only when the feed is on: %s", item.Run)
			}
		case "Record the installer's hash":
			if !strings.Contains(item.Run, "is not signed") || item.ID != "hash" {
				t.Errorf("a feed build must be signed, and its hash recorded for the later jobs: %+v", item)
			}
		}
	}
	// The Windows feed job signs the release's own asset, held to the windows job's hash, with the key the shipped app holds.
	for _, item := range wd.Steps {
		if item.Name == "Verify the release, sign both feeds and assemble the site" {
			for _, want := range []string{"--windows-sha256 \"$WINDOWS_INSTALLER_SHA256\"", "--windows-installer \"$WINDOWS_INSTALLER\"", "--windows-public-key \"$WINDOWS_PUBLIC_KEY\""} {
				if !strings.Contains(item.Run, want) {
					t.Errorf("the signing step lacks %s", want)
				}
			}
			if item.Env["WINDOWS_INSTALLER_SHA256"] != "${{ needs.windows.outputs.installer_sha256 }}" {
				t.Errorf("the signing step must take the hash from this run's windows job: %v", item.Env)
			}
		}
		if item.Name == "Fetch the installer of the release and the key its app trusts" && item.Env["UPDATE_PUBLIC_KEY"] != "${{ needs.windows.outputs.update_public_key }}" {
			t.Errorf("the key must be the one the app was built with: %v", item.Env)
		}
	}
	// Neither job that builds the tool reading the private keys restores a module cache.
	for _, name := range []string{"delivery", "windows-delivery"} {
		for _, item := range dist.Jobs[name].Steps {
			if !strings.HasPrefix(item.Uses, "actions/setup-go@") {
				continue
			}
			block := text[strings.Index(text, "\n  "+name+":\n"):]
			if next := regexp.MustCompile(`\n  [a-z-]+:\n`).FindStringIndex(block[3:]); next != nil {
				block = block[:next[0]+3]
			}
			if !strings.Contains(block, "cache: false") || strings.Contains(block, "cache: true") {
				t.Errorf("%s restores a module cache", name)
			}
		}
	}
	// Until the owner commits the key, no Windows build is told to trust one: a committed key is one base64 line of a 32-byte key.
	if body, err := os.ReadFile("../../packaging/windows/update-public-key.txt"); err == nil {
		raw, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSuffix(string(body), "\n"))
		if decodeErr != nil || len(raw) != 32 || strings.Count(string(body), "\n") > 1 {
			t.Errorf("packaging/windows/update-public-key.txt must be one base64 line of a 32-byte Ed25519 key")
		}
	}
}

var secretTracing = regexp.MustCompile(`(^|[\s;&|(])(printenv|env|compgen|export\s+-p|declare\s+-[a-zA-Z]*x|set\s+-[a-zA-Z]*[xv][a-zA-Z]*|set\s+-o\s+(xtrace|verbose))($|[\s;&|)])`)

// secretLeaks reports how a step's script could expose an environment variable
// bound to a secret or to the workflow token: any reference to its name, an
// environment dump, or shell tracing. Presence tests (`!=`) are not secrets.
func secretLeaks(env map[string]string, run, shell string) []string {
	var leaks []string
	holds := false
	for name, value := range env {
		if (!strings.Contains(value, "secrets.") || strings.Contains(value, "!=")) && !strings.Contains(value, "github.token") {
			continue
		}
		holds = true
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(run) {
			leaks = append(leaks, "script references secret variable "+name)
		}
	}
	if holds && secretTracing.MatchString(run) {
		leaks = append(leaks, "script dumps the environment or enables tracing")
	}
	if holds && (strings.Contains(shell, " -x") || strings.Contains(shell, "xtrace") || strings.Contains(shell, " -v")) {
		leaks = append(leaks, "shell traces commands")
	}
	return leaks
}

func TestSecretLeakGuardRejectsEveryForm(t *testing.T) {
	env := map[string]string{"SPARKLE_ED_PRIVATE_KEY": "${{ secrets.SPARKLE_ED_PRIVATE_KEY }}", "HAS_KEY": "${{ secrets.SPARKLE_ED_PRIVATE_KEY != '' }}"}
	for _, run := range []string{
		"echo $SPARKLE_ED_PRIVATE_KEY",
		"echo \"${SPARKLE_ED_PRIVATE_KEY}\"",
		"printf '%s' \"$SPARKLE_ED_PRIVATE_KEY\"",
		"cat <<< \"$SPARKLE_ED_PRIVATE_KEY\"",
		"printenv SPARKLE_ED_PRIVATE_KEY",
		"printenv",
		"env | sort",
		"x=1; env",
		"export -p",
		"declare -x",
		"set -x\nrun",
		"set -ex",
		"set -o xtrace",
		"set -v",
	} {
		if len(secretLeaks(env, run, "bash")) == 0 {
			t.Errorf("guard missed %q", run)
		}
	}
	if len(secretLeaks(env, "run", "bash -x {0}")) == 0 || len(secretLeaks(env, "run", "bash -o xtrace {0}")) == 0 {
		t.Error("guard missed shell tracing")
	}
	token := map[string]string{"GH_TOKEN": "${{ github.token }}"}
	if len(secretLeaks(token, "echo $GH_TOKEN", "bash")) == 0 {
		t.Error("guard missed the workflow token")
	}
	for _, run := range []string{"\"$RUNNER_TEMP/queue-pages\" prepare | tee -a \"$GITHUB_STEP_SUMMARY\"", "set -eu\ngh api users/x --jq .id", "echo \"dir=$dir\" >> \"$GITHUB_OUTPUT\""} {
		if leaks := secretLeaks(env, run, "bash"); len(leaks) != 0 {
			t.Errorf("false positive on %q: %v", run, leaks)
		}
	}
	if len(secretLeaks(map[string]string{"HAS_KEY": env["HAS_KEY"]}, "echo $HAS_KEY; env", "bash")) != 0 {
		t.Error("a presence boolean is not a secret")
	}
}

// A Windows build without a certificate must not pass for a signed one: its names say so, every unsigned program of the
// payload is signed when a certificate exists, and the finished installer is installed and checked.
func TestWindowsDistributionNamesUnsignedBuildsAndSignsEveryProgram(t *testing.T) {
	var flow struct {
		Jobs map[string]struct {
			Steps []struct{ Run, Uses string }
		}
	}
	readWorkflow(t, "distribution.yml", &flow)
	var runs []string
	for _, step := range flow.Jobs["windows"].Steps {
		runs = append(runs, step.Run)
	}
	text := strings.Join(runs, "\n")
	for _, want := range []string{"sign-windows.ps1 -Directory", "-Suffix $env:SUFFIX -Sign", "test-windows-installer-smoke.ps1", "check-windows-toolchain.ps1"} {
		if !strings.Contains(text, want) {
			t.Errorf("the Windows distribution job omits %q", want)
		}
	}
	body, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	// The marker is a GitHub expression, where an empty string is falsy: `a && '' || b` always yields b. Evaluate every
	// occurrence the way GitHub does, for a signed and an unsigned build.
	expression := regexp.MustCompile(`\$\{\{[^}]*steps\.sign\.outputs\.signed[^}]*\}\}`)
	marker := regexp.MustCompile(`^\$\{\{ steps\.sign\.outputs\.signed (==|!=) 'true' && '([^']*)' \|\| '([^']*)' \}\}$`)
	marked := 0
	for _, use := range expression.FindAllString(string(body), -1) {
		if !strings.Contains(use, "&&") && !strings.Contains(use, "||") {
			continue // a plain read of the output
		}
		m := marker.FindStringSubmatch(use)
		if m == nil {
			t.Errorf("a name built from the signed output is not in the form the test evaluates: %s", use)
			continue
		}
		marked++
		for signed, want := range map[string]string{"true": "", "false": "-unsigned"} {
			if got := evaluateAndOr(signed, m[1], m[2], m[3]); got != want {
				t.Errorf("signed=%s names the build %q, want %q (expression %s)", signed, got, want, use)
			}
		}
	}
	if marked < 2 {
		t.Errorf("both the installer and the artifact names must carry the unsigned marker, found %d", marked)
	}
}

// evaluateAndOr evaluates `output <op> 'true' && yes || no` with GitHub's rules: && gives the first falsy operand or the
// last one, || the first truthy operand or the last one, and false and the empty string are falsy.
func evaluateAndOr(output, operator, yes, no string) string {
	condition := (output == "true") == (operator == "==")
	if !condition || yes == "" {
		return no // false and "" are falsy, so || moves on to its right side
	}
	return yes
}

// Every Windows and Linux job feeds ci-required, runs the commands that test its platform exactly as written, and runs the
// platforms and distributions the support floor names. A dropped distribution, a matrix `exclude`, a runner swapped for
// another, a distribution pointing at another's image, a hard-coded scope or a command made unable to fail would otherwise
// leave ci-required green with a platform unchecked (spec WP14).
func TestWindowsAndLinuxJobsCoverTheSupportedMatrix(t *testing.T) {
	type distro struct{ Name, Image string }
	type job struct {
		RunsOn   string `yaml:"runs-on"`
		Strategy struct {
			FailFast *bool `yaml:"fail-fast"`
			Matrix   struct {
				OS      []string
				Scope   []string
				Distro  []distro
				Include []any
				Exclude []any
			}
		}
		Steps []struct{ Run, Uses, If string }
	}
	var workflow struct{ Jobs map[string]job }
	readWorkflow(t, "ci.yml", &workflow)

	names := func(list []distro) []string {
		var out []string
		for _, entry := range list {
			out = append(out, entry.Name)
		}
		return out
	}
	const image, scope = "'${{ matrix.distro.image }}'", "'${{ matrix.scope }}'"
	// The distributions, scopes and runners each job must run, and the command lines that test the platform, whole.
	for name, want := range map[string]struct {
		runsOn   string
		os       []string
		distros  []string
		scopes   []string
		matrix   bool // a matrix job: every entry must run and none may stop the others
		commands []string
	}{
		"linux-tests":           {runsOn: "${{ matrix.os }}", os: []string{"ubuntu-24.04"}, scopes: []string{"core-1", "core-2", "core-3", "https"}, matrix: true, commands: []string{"bash scripts/test-go-runtime.sh " + scope}},
		"linux-distro-tests":    {runsOn: "ubuntu-24.04", distros: []string{"debian:13", "fedora:45"}, scopes: []string{"core-1", "core-2", "core-3", "https"}, matrix: true, commands: []string{"bash scripts/test-go-linux-container.sh " + image + " " + scope}},
		"linux-app":             {runsOn: "ubuntu-24.04", distros: []string{"native", "debian:13", "fedora:45", "archlinux"}, matrix: true, commands: []string{"bash scripts/test-linux-app.sh " + image}},
		"linux-packages":        {runsOn: "ubuntu-24.04", commands: []string{"bash scripts/build-linux.sh"}},
		"linux-package-tests":   {runsOn: "ubuntu-24.04", distros: []string{"ubuntu:24.04", "ubuntu:26.04", "debian:13", "fedora:45", "archlinux", "almalinux:10"}, matrix: true, commands: []string{"bash scripts/test-linux-package.sh " + image + " dist/linux"}},
		"linux-repo-tests":      {runsOn: "ubuntu-24.04", distros: []string{"ubuntu:24.04", "ubuntu:26.04", "debian:13", "fedora:45", "almalinux:10"}, matrix: true, commands: []string{"bash scripts/test-linux-repo.sh " + image}},
		"windows-tests":         {runsOn: "${{ matrix.os }}", os: []string{"windows-2022", "windows-2025"}, scopes: []string{"backend-1", "backend-2", "backend-3", "other"}, matrix: true, commands: []string{"bash scripts/test-go-windows.sh " + scope, "bash scripts/test-go-windows-clock.sh " + scope}},
		"windows-app-tests":     {runsOn: "windows-2025", commands: []string{"dotnet test windows/AgentQueue.Core.Tests --configuration Release -p:RestoreLockedMode=true --blame-hang --blame-hang-timeout 5m --blame-hang-dump-type mini --results-directory \"$env:RUNNER_TEMP/core-test-results\""}},
		"windows-app":           {runsOn: "windows-2025", commands: []string{`./scripts/test-windows-app.ps1 -Publish windows/publish -Output "$env:RUNNER_TEMP/windows-app"`}},
		"windows-app-supervise": {runsOn: "windows-2025", commands: []string{`./scripts/test-windows-app-supervise.ps1 -Publish windows/publish -Output "$env:RUNNER_TEMP/windows-app-supervise"`}},
		"windows-installer":     {runsOn: "windows-2025", commands: []string{`./scripts/test-windows-installer.ps1 -Output "$env:RUNNER_TEMP/windows-installer"`}},
		"windows-update":        {runsOn: "windows-2025", commands: []string{`./scripts/test-windows-update.ps1 -Output "$env:RUNNER_TEMP/windows-update"`}},
		"windows-winget":        {runsOn: "windows-2025", commands: []string{`./scripts/test-winget-manifest.ps1 -Output "$env:RUNNER_TEMP/winget"`}},
	} {
		got, ok := workflow.Jobs[name]
		if !ok {
			t.Errorf("ci.yml has no job %s", name)
			continue
		}
		matrix := got.Strategy.Matrix
		if got.RunsOn != want.runsOn {
			t.Errorf("%s runs on %q, want %q", name, got.RunsOn, want.runsOn)
		}
		if !slices.Equal(matrix.OS, want.os) {
			t.Errorf("%s runs on %v, want %v", name, matrix.OS, want.os)
		}
		if !slices.Equal(names(matrix.Distro), want.distros) {
			t.Errorf("%s runs on distributions %v, want %v", name, names(matrix.Distro), want.distros)
		}
		if !slices.Equal(matrix.Scope, want.scopes) {
			t.Errorf("%s runs the scopes %v, want %v", name, matrix.Scope, want.scopes)
		}
		if want.matrix && (got.Strategy.FailFast == nil || *got.Strategy.FailFast) {
			t.Errorf("%s must run every matrix entry (fail-fast: false)", name)
		}
		for _, entry := range matrix.Distro {
			if entry.Image == "native" {
				if entry.Name != "native" {
					t.Errorf("%s names %s but runs on the native runner", name, entry.Name)
				}
				continue
			}
			if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(entry.Image) {
				t.Errorf("%s runs %s from an image that is not pinned by digest: %s", name, entry.Name, entry.Image)
			}
			// The name is what the logs and the required checks show, so it must be the image that runs.
			if repository := strings.TrimSuffix(strings.SplitN(entry.Image, "@", 2)[0], ":latest"); repository != entry.Name {
				t.Errorf("%s names %s but runs %s", name, entry.Name, entry.Image)
			}
		}
		for _, command := range want.commands {
			// The whole step, so no line before or around the command can stop it from running (an early exit, a conditional,
			// a function, `set +e`): the step's script is the command and nothing else.
			found := false
			for _, step := range got.Steps {
				found = found || strings.TrimSpace(step.Run) == command
			}
			if !found {
				t.Errorf("%s has no step that is exactly %q", name, command)
			}
		}
	}
	// The Rust app's dependency check is an action, and it must run unconditionally.
	deny := false
	for _, step := range workflow.Jobs["linux-app-deny"].Steps {
		if strings.HasPrefix(step.Uses, "EmbarkStudios/cargo-deny-action@") {
			deny = true
			if step.If != "" {
				t.Errorf("the cargo-deny step is conditional: %q", step.If)
			}
		}
	}
	if !deny {
		t.Error("linux-app-deny no longer runs cargo-deny")
	}
	// No Windows or Linux job adjusts its matrix: a job added later must not hide a skipped entry either. (The macOS
	// native-ui job lists its two runners with include, by design.)
	for name, definition := range workflow.Jobs {
		if !strings.HasPrefix(name, "linux-") && !strings.HasPrefix(name, "windows-") {
			continue
		}
		if len(definition.Strategy.Matrix.Include)+len(definition.Strategy.Matrix.Exclude) != 0 {
			t.Errorf("%s adjusts its matrix with include or exclude", name)
		}
	}
	// A command that cannot fail proves nothing: no run step of any job turns a failure into success.
	forgiving := regexp.MustCompile(`\|\|\s*(true|:|exit\s+0|echo\b)`)
	for name, definition := range workflow.Jobs {
		for _, step := range definition.Steps {
			for _, line := range strings.Split(step.Run, "\n") {
				if forgiving.MatchString(strings.TrimSpace(line)) {
					t.Errorf("%s ignores a failure: %s", name, strings.TrimSpace(line))
				}
			}
		}
	}
}

// A native test that stalls must still leave its evidence: every step before the tests ends on its own limit, the tests
// end on one below the job's so the artifact upload still runs, and the upload runs whatever came before it.
func TestNativeTestsKeepTheirEvidenceWhenTheyStall(t *testing.T) {
	for file, name := range map[string]string{"ci.yml": "native-tests", "native-tests-intel.yml": "native-tests-macos-26-intel"} {
		var workflow struct {
			Jobs map[string]struct {
				Timeout int `yaml:"timeout-minutes"`
				Steps   []nativeStep
			}
		}
		readWorkflow(t, file, &workflow)
		job := workflow.Jobs[name]
		checkNativeEvidence(t, name, job.Timeout, job.Steps)
	}
}

type nativeStep struct {
	Name    string
	Uses    string
	Run     string
	If      string
	Timeout int `yaml:"timeout-minutes"`
}

func checkNativeEvidence(t *testing.T, name string, jobTimeout int, steps []nativeStep) {
	t.Helper()
	var tests, upload bool
	for _, step := range steps {
		switch {
		case strings.Contains(step.Run, "bash scripts/test-native.sh"):
			tests = true
			if step.Timeout == 0 || step.Timeout >= jobTimeout {
				t.Errorf("%s: the native tests need a step limit below the job's %d minutes, got %d", name, jobTimeout, step.Timeout)
			}
		case strings.HasPrefix(step.Uses, "actions/upload-artifact@") && strings.HasPrefix(step.Name, "Retain the native test phases"):
			upload = true
			if step.If != "always()" {
				t.Errorf("%s: the native diagnostics must upload after a failed or timed-out step", name)
			}
		case !tests && (strings.HasPrefix(step.Uses, "actions/setup-go@") || strings.HasPrefix(step.Uses, "actions/cache/restore@") || step.Name == "Verify the selected Xcode"):
			if step.Timeout == 0 {
				t.Errorf("%s: %s can hang the job before the tests start and needs a step limit", name, step.Uses+step.Name)
			}
		}
	}
	if !tests || !upload {
		t.Fatalf("%s must run scripts/test-native.sh (%t) and upload its diagnostics (%t)", name, tests, upload)
	}
}

// Lint, the vulnerability scan and most of the tooling tests check source and scripts, not built binaries, so they run on
// Linux, where hosted runners are plentiful; what only a Mac can check stays on macOS in one job, on an Intel runner. Moving
// one back, or dropping the job from ci-required, must turn this red.
func TestSourceChecksRunOnLinuxAndTheMacOSRemainderStaysOnAMac(t *testing.T) {
	type step struct {
		Run, Uses string
		With      map[string]string
	}
	type job struct {
		RunsOn  string `yaml:"runs-on"`
		Timeout int    `yaml:"timeout-minutes"`
		Steps   []step
	}
	var workflow struct{ Jobs map[string]job }
	readWorkflow(t, "ci.yml", &workflow)
	lintScript, err := os.ReadFile("../../scripts/lint.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The darwin vet is lint.sh's vet, so if lint.sh widens its targets the darwin job follows or this goes red.
	vet := ""
	for _, line := range strings.Split(string(lintScript), "\n") {
		if strings.HasPrefix(line, "go vet ") {
			vet = line
		}
	}
	const scan = "go run -p 2 golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./cmd/agent-heavy ./cmd/agent-remote ./cmd/queue-tool"
	for name, want := range map[string]struct {
		runsOn   string
		commands []string
		cache    string // the Go build directory its cache must hold
	}{
		"lint":                {"ubuntu-24.04", []string{"bash scripts/lint.sh"}, "~/.cache/go-build"},
		"vulnerability-check": {"ubuntu-24.04", []string{scan}, "~/.cache/go-build"},
		"tooling-tests":       {"ubuntu-24.04", []string{"bash scripts/test-go-tooling.sh '${{ matrix.shard }}'"}, "~/.cache/go-build"},
		// macos-15-intel: one job for what needs a Mac, and Apple Silicon runners are the scarce ones.
		"macos-source-checks": {"macos-15-intel", []string{vet, scan, "bash scripts/test-go-tooling.sh macos"}, "~/Library/Caches/go-build"},
	} {
		got, ok := workflow.Jobs[name]
		if !ok {
			t.Errorf("ci.yml has no job %s", name)
			continue
		}
		if got.RunsOn != want.runsOn {
			t.Errorf("%s runs on %q, want %q", name, got.RunsOn, want.runsOn)
		}
		for _, command := range want.commands {
			found := false
			for _, s := range got.Steps {
				found = found || strings.TrimSpace(s.Run) == command
			}
			if !found {
				t.Errorf("%s has no step that is exactly %q", name, command)
			}
		}
		cached := false
		for _, s := range got.Steps {
			if strings.HasPrefix(s.Uses, "actions/cache") {
				cached = true
				if !strings.Contains(s.With["path"], want.cache) {
					t.Errorf("%s caches %q, want the Go build directory %s of its runner", name, s.With["path"], want.cache)
				}
			}
		}
		if !cached {
			t.Errorf("%s keeps no Go cache", name)
		}
	}
	if vet == "" || workflow.Jobs["macos-source-checks"].Timeout != 30 {
		t.Errorf("the macOS job needs lint.sh's vet line (%q) and its 30-minute budget", vet)
	}
	// Lint runs the shellcheck the Mac runner had: the image's older one misses checks in the scripts and, through
	// actionlint, in the workflow run: blocks.
	install, check := false, false
	for _, s := range workflow.Jobs["lint"].Steps {
		install = install || (strings.Contains(s.Run, "shellcheck-v0.12.0.linux.x86_64.tar.xz") &&
			strings.Contains(s.Run, "28827970d4166f58329182a0593f506ea54b40e34f18414ff43392baff9dc754") && strings.Contains(s.Run, "sha256sum -c"))
		check = check || (strings.Contains(s.Run, `[ "$shellcheck_version" = 0.12.0 ] ||`) && strings.Contains(s.Run, `= 1.7.12 ] ||`))
	}
	if !install || !check {
		t.Error("lint must install shellcheck 0.12.0 from its release, verify the hash and check the version")
	}
	// The icon is generated with floating point that arm64 fuses differently, so its digest is checked on both.
	var tokens struct {
		Jobs map[string]struct {
			RunsOn   string `yaml:"runs-on"`
			Strategy struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct{ OS []string }
			}
		}
	}
	readWorkflow(t, "ci.yml", &tokens)
	// The digest test must be named exactly, declared in the package and shown passing in the log, or `go test` could
	// pass on both architectures having run nothing.
	const digestTest = "TestAppIconBytesAreIdenticalOnEveryPlatform"
	declared := false
	files, _ := filepath.Glob("*_test.go")
	for _, name := range files {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		declared = declared || strings.Contains(string(source), "func "+digestTest+"(t *testing.T)")
	}
	if !declared {
		t.Errorf("%s is no longer declared in internal/tooling", digestTest)
	}
	var tokenSteps struct {
		Jobs map[string]struct{ Steps []struct{ Run, Shell string } }
	}
	readWorkflow(t, "ci.yml", &tokenSteps)
	proven := false
	for _, s := range tokenSteps.Jobs["tokens"].Steps {
		proven = proven || (s.Shell == "bash" &&
			strings.Contains(s.Run, "go test -p 2 -v ./internal/tooling -run '^"+digestTest+"$' | tee ") &&
			strings.Contains(s.Run, "grep -q -- '^--- PASS: "+digestTest+" '"))
	}
	if !proven {
		t.Errorf("the tokens job must run %s by its exact name and require its PASS line", digestTest)
	}
	if job := tokens.Jobs["tokens"]; job.RunsOn != "${{ matrix.os }}" || !slices.Equal(job.Strategy.Matrix.OS, []string{"ubuntu-24.04", "ubuntu-24.04-arm"}) || job.Strategy.FailFast == nil || *job.Strategy.FailFast {
		t.Errorf("tokens must run on x64 and arm64 Linux, every entry: %+v", job)
	}
}

// queue-build-info numbers a build from GITHUB_RUN_NUMBER only on a push to main. The distribution workflow runs on
// workflow_run or workflow_dispatch, so its Windows build must be handed the original CI run's number and commit, never this
// workflow's own run number (runs 52918377685 and 52911036216 failed with "tracked build number, got 0").
func TestWindowsDistributionBuildsWithTheOriginalRunsNumber(t *testing.T) {
	var flow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string
				Env  map[string]string
				Run  string
			}
		}
	}
	readWorkflow(t, "distribution.yml", &flow)
	found := false
	for _, step := range flow.Jobs["windows"].Steps {
		if !strings.Contains(step.Run, "queue-build-info") {
			continue
		}
		found = true
		if step.Env["BUILD_NUMBER"] != "${{ needs.source.outputs.run_number }}" || step.Env["SOURCE_COMMIT"] != "${{ needs.source.outputs.sha }}" {
			t.Errorf("%q must number the build from the original run, got %v", step.Name, step.Env)
		}
	}
	if !found {
		t.Error("the Windows distribution job no longer numbers its build with queue-build-info")
	}
}

// The windows-installer job's installer is the only way to install a CI build on Windows, so it is kept (with its hash) as an
// artifact named unsigned, from a passing acceptance step only.
func TestWindowsInstallerJobRetainsTheUnsignedRealAppInstaller(t *testing.T) {
	var flow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name, Run, Uses, If string
				With                map[string]any
			}
		}
	}
	readWorkflow(t, "ci.yml", &flow)
	script, err := os.ReadFile("../../scripts/test-windows-installer.ps1")
	if err != nil {
		t.Fatal(err)
	}
	// The one installer the script builds with the real app, and the file name the workflow stages.
	real := regexp.MustCompile(`Version = '([0-9.]+)'; Build = \d+; Stub = \$false`).FindAllStringSubmatch(string(script), -1)
	if len(real) != 1 {
		t.Fatalf("test-windows-installer.ps1 must build exactly one installer with the real app, found %d", len(real))
	}
	accepted, staged, uploaded := false, false, false
	for _, step := range flow.Jobs["windows-installer"].Steps {
		accepted = accepted || strings.TrimSpace(step.Run) == `./scripts/test-windows-installer.ps1 -Output "$env:RUNNER_TEMP/windows-installer"`
		if strings.Contains(step.Run, "Agent-Queue-Setup-"+real[0][1]+"-x64.exe") && strings.Contains(step.Run, "Get-FileHash -Algorithm SHA256") && strings.Contains(step.Run, ".sha256") {
			staged = accepted && step.If == ""
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") && strings.Contains(fmt.Sprint(step.With["name"]), "unsigned") {
			uploaded = staged && step.If == "" && step.With["if-no-files-found"] == "error" && step.With["retention-days"] == 14
		}
	}
	if !staged || !uploaded {
		t.Errorf("windows-installer must stage the real-app installer %s and its SHA-256 after the acceptance step, then upload them in an artifact named unsigned (14 days, error if empty), both unconditional so only success() reaches them", real[0][1])
	}
}
