package tooling

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestMacOSGoAndNativeValidationHaveIndependentBudgets(t *testing.T) {
	type validationStep struct {
		Run             string `yaml:"run"`
		Uses            string `yaml:"uses"`
		If              string `yaml:"if"`
		ContinueOnError bool   `yaml:"continue-on-error"`
	}
	body, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			If              string   `yaml:"if"`
			RunsOn          string   `yaml:"runs-on"`
			Timeout         int      `yaml:"timeout-minutes"`
			ContinueOnError bool     `yaml:"continue-on-error"`
			Needs           []string `yaml:"needs"`
			Strategy        struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					OS    []string `yaml:"os"`
					Shard []int    `yaml:"shard"`
					Scope []string `yaml:"scope"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []validationStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
	suites := map[string]string{
		"macos-tests":   "bash scripts/test-go-runtime.sh '${{ matrix.scope }}'",
		"tooling-tests": "bash scripts/test-go-tooling.sh '${{ matrix.shard }}'",
		"native-tests":  "bash scripts/test-native.sh",
	}
	for name, command := range suites {
		job, exists := workflow.Jobs[name]
		if !exists {
			t.Fatalf("missing independent validation stage %s", name)
		}
		if job.Timeout != 20 || job.ContinueOnError || job.If != "" || job.RunsOn != "${{ matrix.os }}" || job.Strategy.FailFast == nil || *job.Strategy.FailFast || !reflect.DeepEqual(job.Strategy.Matrix.OS, []string{"macos-15", "macos-15-intel"}) {
			t.Fatalf("%s changed the existing budget or architecture requirements", name)
		}
		if name == "tooling-tests" && !reflect.DeepEqual(job.Strategy.Matrix.Shard, []int{1, 2, 3}) {
			t.Fatal("all tooling shards must run on every required architecture")
		}
		if name == "macos-tests" && !reflect.DeepEqual(job.Strategy.Matrix.Scope, []string{"core-1", "core-2", "core-3", "https", "installer"}) {
			t.Fatal("complete core, HTTPS and installer partitions must run independently on every required architecture")
		}
		found := false
		resumeControls := false
		resumeEvidence := false
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "bash native/tests/run-resume-ui-tests.sh ") && step.If == "" {
				resumeControls = true
			}
			if step.If == "${{ !cancelled() && steps.resume-ui.outcome != 'skipped' }}" {
				resumeEvidence = true
			}
			// Evidence upload must run after a failed graphical fixture. Only
			// this pinned, non-validation action may have a condition; every
			// actual validation step remains unconditional and failure-fatal.
			retainsFailedFixture := name == "native-tests" &&
				step.Uses == "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9" &&
				step.Run == "" && (step.If == "${{ !cancelled() && steps.bootstrap-ui.outcome != 'skipped' }}" ||
				step.If == "${{ !cancelled() && steps.resume-ui.outcome != 'skipped' }}")
			// The Go cache is saved only from main, after every validation step passed.
			savesMainCache := name != "native-tests" &&
				step.Uses == "actions/cache/save@55cc8345863c7cc4c66a329aec7e433d2d1c52a9" && step.Run == "" &&
				step.If == "github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-cache.outputs.cache-hit != 'true'"
			if step.ContinueOnError || (step.If != "" && !retainsFailedFixture && !savesMainCache) {
				t.Fatalf("%s may skip or ignore a validation failure", name)
			}
			found = found || strings.TrimSpace(step.Run) == command
			for other, otherCommand := range suites {
				if other != name && strings.Contains(step.Run, otherCommand) {
					t.Fatalf("%s combines unrelated validation phases", name)
				}
			}
		}
		if name == "native-tests" && (!resumeControls || !resumeEvidence) {
			t.Fatal("native Resume interaction and screenshot retention must remain required")
		}
		if !found {
			t.Fatalf("%s omits its complete suite", name)
		}
	}
	gate := workflow.Jobs["ci-required"]
	if gate.If != "always()" || gate.ContinueOnError {
		t.Fatal("aggregate check must always require successful validation")
	}
	for name := range suites {
		if !slices.Contains(gate.Needs, name) {
			t.Fatalf("complete architecture matrix %s must remain required", name)
		}
	}
	if !slices.ContainsFunc(gate.Steps, func(step validationStep) bool {
		return !step.ContinueOnError && step.If == "" && strings.Contains(step.Run, `all(.[]; .result == "success")`)
	}) {
		t.Fatal("aggregate check no longer rejects incomplete validation")
	}
}

// Pull requests must never write Go caches, and a cache save must not be able to
// skip or follow a validation step.
func TestGoCachesAreRestoredPerJobAndSavedOnlyFromMain(t *testing.T) {
	type step struct {
		ID   string            `yaml:"id"`
		Uses string            `yaml:"uses"`
		If   string            `yaml:"if"`
		With map[string]string `yaml:"with"`
	}
	body, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []step `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
	const restore = "actions/cache/restore@55cc8345863c7cc4c66a329aec7e433d2d1c52a9"
	const save = "actions/cache/save@55cc8345863c7cc4c66a329aec7e433d2d1c52a9"
	const mainOnly = "github.event_name == 'push' && github.ref == 'refs/heads/main' && steps.go-cache.outputs.cache-hit != 'true'"
	goJobs := 0
	for name, job := range workflow.Jobs {
		usesGo, restored := false, false
		for index, current := range job.Steps {
			switch {
			case strings.HasPrefix(current.Uses, "actions/setup-go@"):
				usesGo = true
				if current.With["cache"] != "false" {
					t.Fatalf("%s lets setup-go write a shared cache from any branch", name)
				}
			case current.Uses == restore:
				restored = current.ID == "go-cache" && current.If == "" && strings.HasSuffix(current.With["key"], "-${{ github.sha }}")
			case current.Uses == save:
				if current.If != mainOnly || index != len(job.Steps)-1 || current.With["key"] != "${{ steps.go-cache.outputs.cache-primary-key }}" {
					t.Fatalf("%s saves a Go cache outside main or before validation finishes", name)
				}
			}
		}
		if usesGo {
			goJobs++
			last := job.Steps[len(job.Steps)-1]
			if !restored || last.Uses != save {
				t.Fatalf("%s must restore its own Go cache and save it last", name)
			}
		}
	}
	if goJobs == 0 {
		t.Fatal("no Go jobs found")
	}
}

// No setup-go cache holds the race-built installer fixtures, so notarized
// tests reuse CI's installer cache from main, read-only, before running them.
func TestNotarizedTestsRestoreTheInstallerCacheReadOnly(t *testing.T) {
	read := func(name string) []byte {
		body, err := os.ReadFile("../../.github/workflows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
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
	if err := yaml.Unmarshal(read("distribution.yml"), &release); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(read("ci.yml"), &ci); err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	var action string
	for _, step := range ci.Jobs["macos-tests"].Steps {
		if strings.HasPrefix(step.Uses, "actions/cache/restore@") {
			saved, action = step.With, step.Uses
		}
	}
	installer := func(key string) string {
		return strings.ReplaceAll(strings.ReplaceAll(key, "${{ matrix.scope }}", "installer"), "${{ github.sha }}", "${{ needs.source.outputs.automation_sha }}")
	}
	restores, tested := 0, false
	for _, step := range release.Jobs["notarized-tests"].Steps {
		switch {
		case strings.HasPrefix(step.Uses, "actions/setup-go@") && step.With["cache"] != "false":
			t.Fatal("notarized tests must not use setup-go's cache, which holds no installer fixtures")
		case strings.HasPrefix(step.Uses, "actions/cache@"), strings.HasPrefix(step.Uses, "actions/cache/save@"):
			t.Fatal("notarized tests must not write a Go cache")
		case strings.HasPrefix(step.Uses, "actions/cache/restore@"):
			// The cache version hashes the paths and the action's compression, so both must match CI's.
			if tested || saved == nil || step.Uses != action || step.With["path"] != saved["path"] ||
				step.With["key"] != installer(saved["key"]) || step.With["restore-keys"] != installer(saved["restore-keys"]) {
				t.Fatalf("notarized tests must restore CI's installer cache before testing, with CI's action, paths and keys: %v", step.With)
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

func TestWorkflowPreservesDownloadedArtifacts(t *testing.T) {
	// Checkout cleans untracked and ignored workspace files by default. Main
	// publication previously downloaded dist first, then deleted it at checkout.
	body, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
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

func TestNotarizationPersistsReceiptsBeforeWaiting(t *testing.T) {
	// A successful Apple upload must reach durable storage before any wait.
	// Otherwise a timeout or runner loss could turn a retry into a duplicate.
	body, err := os.ReadFile("../../.github/actions/notarization-stage/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	var action struct {
		Runs struct {
			Steps []struct {
				ID              string            `yaml:"id"`
				Run             string            `yaml:"run"`
				Uses            string            `yaml:"uses"`
				If              string            `yaml:"if"`
				ContinueOnError bool              `yaml:"continue-on-error"`
				With            map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(body, &action); err != nil {
		t.Fatal(err)
	}
	var operations []string
	for _, step := range action.Runs.Steps {
		if step.ContinueOnError {
			t.Fatal("notarization must stop after failed signing, persistence or Apple acceptance")
		}
		if strings.Contains(step.Run, "macos-resume.sh prepare ") && step.ID != "prepare" {
			t.Fatal("preparation must expose its outcome for failure checkpointing")
		}
		if step.ID == "finished-snapshot" && step.If != "always() && steps.prepare.outcome != 'skipped'" {
			t.Fatal("the final checkpoint must run after every attempted preparation, including failure before submission")
		}
		for _, operation := range []string{"prepare", "submit", "finish"} {
			if strings.Contains(step.Run, "macos-resume.sh "+operation+" ") {
				if step.If != "" {
					t.Fatalf("%s must require all preceding persistence steps to succeed", operation)
				}
				operations = append(operations, operation)
			}
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			if step.With["overwrite"] == "true" || step.With["retention-days"] != "90" || step.With["if-no-files-found"] != "error" {
				t.Fatalf("checkpoint upload must be immutable, required and retained: %+v", step.With)
			}
			if strings.HasPrefix(step.With["name"], "Apple-notarization-") {
				operations = append(operations, "persist")
			}
			if strings.Contains(step.With["name"], "finished-slot") && !strings.Contains(step.If, "always()") {
				t.Fatal("pending or rejected state must survive a failed wait")
			}
		}
	}
	if expected := []string{"prepare", "persist", "submit", "persist", "finish", "persist"}; !reflect.DeepEqual(operations, expected) {
		t.Fatalf("unsafe notarization ordering: %v, want %v", operations, expected)
	}
}

func TestNotarizationUsesTrustedAttemptScopedArtifacts(t *testing.T) {
	body, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			If          string            `yaml:"if"`
			Environment environmentName   `yaml:"environment"`
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Run  string            `yaml:"run"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
	signing := workflow.Jobs["notarize"]
	if signing.If != "" || signing.Environment != "apple-signing" || signing.Permissions["actions"] != "read" {
		t.Fatal("resumption must preserve the protected validated-source dependency and read-only artifact access")
	}
	var stages, slots []string
	for _, step := range signing.Steps {
		if step.Uses == "./.github/actions/notarization-stage" {
			stages = append(stages, step.With["stage"])
			slots = append(slots, step.With["prepared-slot"], step.With["submitted-slot"], step.With["finished-slot"])
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") && (!strings.Contains(step.With["name"], "github.run_attempt") || step.With["overwrite"] == "true") {
			t.Fatal("reruns must preserve previous final artifacts with unique attempt-scoped names")
		}
	}
	// Slots 04 to 06 belonged to the removed enclosing installer stage.
	if !reflect.DeepEqual(stages, []string{"app", "dmg"}) || !reflect.DeepEqual(slots, []string{"01", "02", "03", "07", "08", "09"}) {
		t.Fatalf("incorrect checkpoint ordering: stages=%v slots=%v", stages, slots)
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

func TestNotarizationPersistsInitialStateBeforeCredentials(t *testing.T) {
	body, err := os.ReadFile("../../.github/workflows/distribution.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Run             string            `yaml:"run"`
				Uses            string            `yaml:"uses"`
				If              string            `yaml:"if"`
				ContinueOnError bool              `yaml:"continue-on-error"`
				With            map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
	verified, snapshotted, persisted, stageSeen := false, false, false, false
	for _, step := range workflow.Jobs["notarize"].Steps {
		if strings.Contains(step.Run, "macos-resume.sh verify-state") {
			verified = true
		}
		if strings.Contains(step.Run, "macos-checkpoint.sh snapshot") {
			if !verified {
				t.Fatal("initial state must be verified before snapshotting")
			}
			snapshotted = true
		}
		if strings.HasSuffix(step.With["name"], "-s00") {
			if !snapshotted || !strings.HasPrefix(step.Uses, "actions/upload-artifact@") || step.With["if-no-files-found"] != "error" || step.With["retention-days"] != "90" || step.With["overwrite"] == "true" || step.If != "" || step.ContinueOnError {
				t.Fatal("a required immutable initial checkpoint must precede credential setup")
			}
			persisted = true
		}
		if step.Uses == "./.github/actions/notarization-stage" {
			if !persisted {
				t.Fatal("signing can fail before any recoverable state is retained")
			}
			stageSeen = true
		}
	}
	if !stageSeen || !persisted {
		t.Fatal("workflow lacks initial checkpoint or signing stages")
	}
}

func TestDistributionWorkflowTrustAndTopology(t *testing.T) {
	type step struct {
		Uses, Run string
		With      map[string]string
	}
	type job struct {
		Needs       []string
		Environment environmentName
		Permissions map[string]string
		Steps       []step
		Env         map[string]string
	}
	type flow struct {
		On          map[string]any
		Permissions map[string]string
		Concurrency struct {
			Group  string
			Cancel any `yaml:"cancel-in-progress"`
		}
		Jobs map[string]job
	}
	read := func(name string) flow {
		t.Helper()
		data, err := os.ReadFile("../../.github/workflows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var f flow
		if err := yaml.Unmarshal(data, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	ci, dist := read("ci.yml"), read("distribution.yml")
	for _, name := range []string{"source", "notarize", "notarized-tests", "publish", "delivery", "homebrew-sync"} {
		if _, ok := ci.Jobs[name]; ok {
			t.Errorf("CI still performs distribution: %s", name)
		}
	}
	if _, ok := ci.Jobs["app"]; !ok {
		t.Fatal("CI lost app validation")
	}
	if _, ok := ci.Jobs["installer"]; ok {
		t.Fatal("CI still builds the removed installer")
	}
	if dist.Permissions["contents"] != "read" || dist.Permissions["actions"] != "read" || dist.Concurrency.Cancel != false || !strings.Contains(dist.Concurrency.Group, "inputs.build_run_id || github.event.workflow_run.id") {
		t.Fatal("distribution lost read-only default or source-build serialization")
	}
	if !strings.HasPrefix(ci.Concurrency.Group, "ci-") || !strings.Contains(ci.Concurrency.Group, "github.run_id") || dist.Concurrency.Group != "ci-${{ inputs.build_run_id || github.event.workflow_run.id }}" {
		t.Fatal("distribution must share the original main CI run's concurrency lock so legacy signing cannot overlap recovery")
	}
	for name, want := range map[string][]string{"notarize": {"source"}, "notarized-tests": {"source", "notarize"}, "publish": {"source", "notarize", "notarized-tests"}, "delivery": {"source", "publish", "notarize"}} {
		if !reflect.DeepEqual(dist.Jobs[name].Needs, want) {
			t.Errorf("%s gate topology: %v", name, dist.Jobs[name].Needs)
		}
	}
	for name, j := range dist.Jobs {
		if name == "notarize" {
			if j.Environment != "apple-signing" {
				t.Error("signing environment missing")
			}
		} else if name == "delivery" {
			if j.Environment != "github-pages" {
				t.Error("delivery must deploy through the github-pages environment")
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
	action, err := os.ReadFile("../../.github/actions/notarization-stage/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(action), "cat VERSION") || !strings.Contains(string(action), "$BUILD_VERSION") || !strings.Contains(string(action), "env.BUILD_RUN_ID") {
		t.Fatal("composite action lost explicit source identity")
	}
}

// Without an explicit bash shell a step has no pipefail, so a failure piped into
// tee reports success. Delivery verification hid a tooling mismatch that way.
func TestWorkflowPipelinesFailWhenAnyCommandFails(t *testing.T) {
	type step struct {
		Name, Run, Shell string
	}
	for _, name := range []string{".github/workflows/ci.yml", ".github/workflows/distribution.yml"} {
		var flow struct {
			Jobs map[string]struct{ Steps []step }
		}
		data, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, &flow); err != nil {
			t.Fatal(err)
		}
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
// App token, and the Sparkle key reaches exactly one step's environment and
// never an argument. CI no longer filters paths because nothing commits to main.
func TestDeliveryJobShapeAndPagesDeployment(t *testing.T) {
	type step struct {
		Name, Uses, Run, Shell, If string
		With                       map[string]string
		Env                        map[string]string
	}
	var dist struct {
		Jobs map[string]struct {
			Name        string
			RunsOn      string `yaml:"runs-on"`
			Permissions map[string]string
			Environment environmentName
			Env         map[string]string
			Steps       []step
		}
	}
	var ci struct {
		On map[string]struct {
			Branches    []string
			PathsIgnore []string `yaml:"paths-ignore"`
		}
	}
	for path, target := range map[string]any{"distribution.yml": &dist, "ci.yml": &ci} {
		data, err := os.ReadFile("../../.github/workflows/" + path)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, target); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "create-github-app-token") || strings.Contains(string(data), "HOMEBREW_SYNC") || strings.Contains(string(data), "createCommitOnBranch") {
			t.Errorf("%s still uses the removed Homebrew-sync App", path)
		}
	}
	if len(ci.On["push"].PathsIgnore) != 0 || len(ci.On["pull_request"].PathsIgnore) != 0 {
		t.Fatal("CI must not filter paths: delivery no longer commits to main")
	}
	if _, ok := dist.Jobs["homebrew-sync"]; ok {
		t.Fatal("the Homebrew delivery job must be gone")
	}
	job := dist.Jobs["delivery"]
	wantPermissions := map[string]string{"contents": "read", "pages": "write", "id-token": "write"}
	if job.Name != "Publish Sparkle feed and homepage" || job.RunsOn != "macos-15" || job.Environment != "github-pages" || !reflect.DeepEqual(job.Permissions, wantPermissions) {
		t.Fatalf("delivery job identity: %+v", job)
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
		if item.Uses != "" && !strings.HasPrefix(item.Uses, "./") && !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(item.Uses) {
			t.Errorf("step %q does not pin its action by full commit SHA: %s", item.Name, item.Uses)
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
	if upload.With["path"] != "${{ runner.temp }}/site" || !strings.Contains(verify.Run, "--output-dir \"$RUNNER_TEMP/site\"") || !strings.Contains(verify.Run, "--artifact-dir dist") || deploy.Name == "" {
		t.Fatalf("assembled site must be uploaded and read back: %+v %+v", upload, verify)
	}
	for _, item := range []*step{deploy, verify} {
		if len(item.Env) != 0 {
			t.Errorf("step %q needs no environment: %v", item.Name, item.Env)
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
