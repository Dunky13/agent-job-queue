package tooling

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fake is an executable on PATH, so the tests exercise the actual shell
// script and its exit behavior. It cannot contact GitHub or use credentials.
const publishFakeGH = `
[ "$1" = api ] && [ "$2" = --hostname ] && [ "$3" = github.com ] || exit 99
shift 3
endpoint=$1; shift
method=GET input= fields= headers= pagination=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --method) method=$2; shift 2;;
    --input) input=$2; shift 2;;
    -F|-f) fields="$fields $2"; shift 2;;
    -H) headers="$headers $2"; shift 2;;
    --paginate|--slurp) pagination="$pagination $1"; shift;;
    *) exit 99;;
  esac
done
cd "$PUBLISH_TEST_ROOT"
printf '%s %s\n' "$method" "$endpoint" >> calls
case "$method $endpoint" in
  'GET repos/owner/project/releases?per_page=100')
    [ "$pagination" = ' --paginate --slurp' ] || exit 99
    [ "${PUBLISH_FAIL:-}" != list ] || exit 91
    if [ "${PUBLISH_FAIL:-}" = 'malformed list' ]; then printf '{}'; exit 0; fi
    if [ -f release.json ]; then jq -s '[.]' release.json; else printf '[[]]\n'; fi;;
  'GET repos/owner/project/git/matching-refs/tags/build-45-1111111')
    [ "${PUBLISH_FAIL:-}" != tag ] || exit 91
    if [ "${PUBLISH_FAIL:-}" = 'tag ambiguous' ]; then cat refs.json; exit 91; fi
    if [ "${PUBLISH_FAIL:-}" = 'tag disappears' ] && [ -f uploaded ]; then printf '[]'; exit 0; fi
    if [ "${PUBLISH_FAIL:-}" = 'tag moves' ] && [ -f uploaded ]; then
      jq 'map(.object.sha="2222222222222222222222222222222222222222")' refs.json
    else cat refs.json; fi;;
  'GET repos/owner/project/git/tags/'*) cat annotated.json;;
  'GET repos/owner/project/commits/1111111111111111111111111111111111111111/branches-where-head')
    [ "${PUBLISH_FAIL:-}" != heads ] || exit 91
    if [ "${PUBLISH_FAIL:-}" = superseded ]; then printf '[]\n'; else printf '[{"name":"main"}]\n'; fi;;
  'POST repos/owner/project/releases')
    [ ! -f release.json ] || exit 99
    jq -e '.draft == true and .prerelease == true' "$input" >/dev/null || exit 99
    jq '. + {id:70}' "$input" > release.json
    cat release.json
    [ "${PUBLISH_FAIL:-}" != 'create after' ] || exit 91;;
  'GET repos/owner/project/releases/70')
    [ "${PUBLISH_FAIL:-}" != read ] || exit 91
    if [ "${PUBLISH_FAIL:-}" = 'target changes' ]; then jq '.target_commitish="2222222222222222222222222222222222222222"' release.json; exit 0; fi
    cat release.json;;
  'GET repos/owner/project/releases/70/assets?per_page=100')
    [ "$pagination" = ' --paginate --slurp' ] || exit 99
    [ "${PUBLISH_FAIL:-}" != inventory ] || exit 91
    count=0
    if [ -f inventories ]; then count=$(cat inventories); fi
    count=$((count + 1)); printf '%s' "$count" > inventories
    if [ "${PUBLISH_FAIL:-}" = 'inventory changes' ] && [ "$count" = 3 ]; then
      jq '.[0].id=9999 | [.]' assets.json; exit 0
    fi
    jq '[.]' assets.json;;
  'POST https://uploads.github.com/repos/owner/project/releases/70/assets?name='*)
    jq -e '.draft == true' release.json >/dev/null || exit 99
    name=${endpoint##*name=}
    [ "$headers" = ' Content-Type: application/octet-stream' ] || exit 99
    jq -e --arg name "$name" 'all(.[]; .name != $name)' assets.json >/dev/null || exit 99
    [ "${PUBLISH_FAIL:-}" != 'upload before' ] || exit 91
    id=$(jq 'length + 100' assets.json)
    cp "$input" "remote/$name"
    size=$(wc -c < "$input" | tr -d ' ')
    jq --arg name "$name" --argjson id "$id" --argjson size "$size" \
      '. + [{id:$id,name:$name,size:$size,state:"uploaded"}]' assets.json > assets.new
    mv assets.new assets.json
    touch uploaded
    if [ "${PUBLISH_FAIL:-}" = 'malformed upload' ]; then printf '{}'; else jq '.[-1]' assets.json; fi
    [ "${PUBLISH_FAIL:-}" != 'upload after' ] || exit 91;;
  'GET repos/owner/project/releases/assets/'*)
    [ "$headers" = ' Accept: application/octet-stream' ] || exit 99
    [ "${PUBLISH_FAIL:-}" != download ] || exit 91
    id=${endpoint##*/}
    name=$(jq -r --argjson id "$id" '.[] | select(.id == $id) | .name' assets.json)
    [ -n "$name" ] || exit 99
    if [ "${PUBLISH_FAIL:-}" = corrupt ]; then tr 'a' 'z' < "remote/$name"; else cat "remote/$name"; fi;;
  'PATCH repos/owner/project/releases/70')
    [ "$fields" = ' draft=false prerelease=true make_latest=false' ] || exit 99
    [ "${PUBLISH_FAIL:-}" != publish ] || exit 91
    [ "$(jq length assets.json)" = "${PUBLISH_ASSETS:-6}" ] || exit 99
    jq '.draft=false | .immutable=true' release.json > release.new
    mv release.new release.json
    if [ "$(jq length refs.json)" = 0 ]; then
      printf '[{"ref":"refs/tags/build-45-1111111","object":{"type":"commit","sha":"1111111111111111111111111111111111111111"}}]\n' > refs.json
    fi
    cat release.json
    [ "${PUBLISH_FAIL:-}" != 'publish after' ] || exit 91;;
  *) exit 99;;
esac
`

func newPublishFixture(t *testing.T) distributionFixture {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("publication fixture requires jq")
	}
	f := distributionFixture{root: t.TempDir()}
	var err error
	f.script, err = filepath.Abs("../../scripts/distribution-publish.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tools", "dist", "remote"} {
		if err := os.Mkdir(filepath.Join(f.root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	testTool(t, filepath.Join(f.root, "tools"), "gh", publishFakeGH)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "PATH" || strings.HasPrefix(name, "GH") || strings.HasPrefix(name, "BUILD_") || strings.HasPrefix(name, "PUBLISH_") {
			continue
		}
		f.env = append(f.env, entry)
	}
	f.env = append(f.env, "PATH="+filepath.Join(f.root, "tools")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REPOSITORY=owner/project", "BUILD_SHA="+sourceSHA, "BUILD_RUN_NUMBER=45",
		"BUILD_TAG=build-45-1111111", "BUILD_RUN_ID=123", "BUILD_RUN_ATTEMPT=1", "BUILD_ARTIFACT_ID=800", "BUILD_ARTIFACT_DIGEST=sha256:"+strings.Repeat("c", 64), "GH_TOKEN=fixture-only", "PUBLISH_TEST_ROOT="+f.root)
	f.writeJSON(t, "assets.json", []any{})
	f.writeJSON(t, "refs.json", []any{})
	for _, extension := range []string{"zip", "dmg"} {
		name := "Agent-Queue-0.1.0-universal." + extension
		data := []byte("accepted " + extension + " bytes")
		f.publishWrite(t, "dist/"+name, data)
		f.publishWrite(t, "dist/"+name+".sha256", []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name)))
	}
	f.writeJSON(t, "dist/agent-job-queue.json", map[string]any{"schemaVersion": 1, "repository": "owner/project", "version": "0.1.0", "commit": sourceSHA, "build": 45, "tag": "build-45-1111111", "asset": "Agent-Queue-0.1.0-universal.zip", "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("accepted zip bytes")))})
	var stages []map[string]any
	for i, name := range []string{"app", "dmg"} {
		extension := "zip"
		if name == "dmg" {
			extension = "dmg"
		}
		completed := fmt.Sprintf("%x", sha256.Sum256([]byte("accepted "+extension+" bytes")))
		stages = append(stages, map[string]any{"stage": name, "status": "Accepted", "submission_id": fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1), "archive_sha256": strings.Repeat("d", 64), "completed_sha256": completed})
	}
	f.writeJSON(t, "dist/apple-notarization.json", map[string]any{"schema": 2, "team": signingTestTeam, "version": "0.1.0", "stages": stages})
	f.canonicalPublishEvidence(t)
	return f
}

func (f distributionFixture) canonicalPublishEvidence(t *testing.T) {
	t.Helper()
	// Match the real producer without bypassing semantic binding checks.
	path := filepath.Join(f.root, "dist/apple-notarization.json")
	data, err := exec.Command("jq", "-S", ".", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	f.publishWrite(t, "dist/apple-notarization.json", data)
}

func (f distributionFixture) publishWrite(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f distributionFixture) publishCalls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func (f distributionFixture) publish(t *testing.T, failure string, success bool, extra ...string) string {
	t.Helper()
	env := append([]string{"PUBLISH_FAIL=" + failure}, extra...)
	output, err := f.run(t, env, "dist")
	if (err == nil) != success {
		t.Fatalf("publication success=%t, error=%v: %s", success, err, output)
	}
	if success && !strings.Contains(output, "Verified immutable prerelease build-45-1111111 at "+sourceSHA) {
		t.Fatalf("missing verification result: %s", output)
	}
	return output
}

func (f distributionFixture) publishDraft(t *testing.T) {
	t.Helper()
	f.publish(t, "publish", false)
	if strings.Contains(f.publishCalls(t), "PATCH") {
		// This request was deliberately rejected before any state change.
		f.changeJSON(t, "release.json", func(v map[string]any) {
			if v["draft"] != true {
				t.Fatal("failed publication exposed a draft")
			}
		})
	}
	f.publishWrite(t, "calls", nil)
}

func TestDistributionPublishDraftReadbackBeforeExposure(t *testing.T) {
	t.Parallel()
	f := newPublishFixture(t)
	f.publish(t, "", true)
	calls := f.publishCalls(t)
	create := strings.Index(calls, "POST repos/owner/project/releases\n")
	upload := strings.Index(calls, "POST https://uploads.github.com/")
	readback := strings.Index(calls, "GET repos/owner/project/releases/assets/")
	publish := strings.Index(calls, "PATCH repos/owner/project/releases/70\n")
	if create < 0 || upload <= create || readback <= upload || publish <= readback {
		t.Fatalf("unsafe publication ordering:\n%s", calls)
	}
	before, after, _ := strings.Cut(calls, "PATCH repos/owner/project/releases/70\n")
	if strings.Count(before, "GET repos/owner/project/releases/assets/") != 6 || strings.Count(after, "GET repos/owner/project/releases/assets/") != 6 {
		t.Fatalf("did not read all seven exact assets before and after publication:\n%s", calls)
	}
}

func TestDistributionPublishResumesInterruptedDraft(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"create after", "upload before", "upload after", "publish after"} {
		t.Run(failure, func(t *testing.T) {
			f := newPublishFixture(t)
			f.publish(t, failure, false)
			f.publish(t, "", true)
			calls := f.publishCalls(t)
			if strings.Count(calls, "POST repos/owner/project/releases\n") != 1 {
				t.Fatalf("recreated an interrupted draft:\n%s", calls)
			}
			// An upload that succeeded with a lost response must be downloaded,
			// rather than overwritten or submitted a second time.
			if failure == "upload after" && strings.Count(calls, "POST https://uploads.github.com/repos/owner/project/releases/70/assets?name=Agent-Queue-0.1.0-universal.dmg\n") != 1 {
				t.Fatalf("re-uploaded retained immutable bytes:\n%s", calls)
			}
		})
	}
}

func TestDistributionPublishRejectsCorruptionAndProviderAmbiguity(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"list", "malformed list", "tag", "tag ambiguous", "inventory", "read", "download", "corrupt", "malformed upload", "target changes", "inventory changes"} {
		t.Run(failure, func(t *testing.T) {
			f := newPublishFixture(t)
			f.publish(t, failure, false)
			calls := f.publishCalls(t)
			if strings.Contains(calls, "PATCH") || ((failure == "list" || strings.HasPrefix(failure, "tag")) && strings.Contains(calls, "POST")) {
				t.Fatalf("ambiguous provider result allowed mutation or publication:\n%s", calls)
			}
		})
	}
}

func TestDistributionPublishRejectsConflictingDraftWithoutMutation(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"target", "tag", "channel", "title", "draft candidate", "remote bytes", "extra asset", "duplicate name", "duplicate ID", "unfinished asset", "source manifest", "candidate changed", "checksum", "symlink", "hidden asset", "missing asset"} {
		t.Run(variant, func(t *testing.T) {
			f := newPublishFixture(t)
			f.publishDraft(t)
			switch variant {
			case "target", "channel", "title", "draft candidate":
				f.changeJSON(t, "release.json", func(v map[string]any) {
					switch variant {
					case "target":
						v["target_commitish"] = strings.Repeat("2", 40)
					case "channel":
						v["prerelease"] = false
					case "title":
						v["name"] = "Main build 46"
					case "draft candidate":
						v["body"] = "different candidate"
					}
				})
			case "tag":
				f.writeJSON(t, "refs.json", []any{map[string]any{"ref": "refs/tags/build-45-1111111", "object": map[string]any{"type": "commit", "sha": strings.Repeat("2", 40)}}})
			case "remote bytes":
				f.publishWrite(t, "remote/"+diskImage, []byte("altered bytes"))
			case "source manifest":
				f.changeJSON(t, "dist/agent-job-queue.json", func(v map[string]any) { v["commit"] = strings.Repeat("2", 40) })
			case "candidate changed":
				f.replaceDiskImage(t, "new candidate")
			case "checksum":
				f.publishWrite(t, "dist/Agent-Queue-0.1.0-universal.zip.sha256", []byte("wrong checksum"))
			case "hidden asset":
				f.publishWrite(t, "dist/.private", []byte("private"))
			case "symlink", "missing asset":
				path := filepath.Join(f.root, "dist/"+diskImage)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if variant == "symlink" {
					if err := os.Symlink(filepath.Join(f.root, "remote/"+diskImage), path); err != nil {
						t.Fatal(err)
					}
				}
			default:
				data, err := os.ReadFile(filepath.Join(f.root, "assets.json"))
				if err != nil {
					t.Fatal(err)
				}
				var assets []map[string]any
				if err := json.Unmarshal(data, &assets); err != nil {
					t.Fatal(err)
				}
				switch variant {
				case "extra asset":
					assets = append(assets, map[string]any{"id": 200, "name": "extra.txt", "size": 1, "state": "uploaded"})
				case "duplicate name":
					assets[1]["name"] = assets[0]["name"]
				case "duplicate ID":
					assets[1]["id"] = assets[0]["id"]
				case "unfinished asset":
					assets[0]["state"] = "starter"
				}
				f.writeJSON(t, "assets.json", assets)
			}
			f.publish(t, "", false)
			if calls := f.publishCalls(t); strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
				t.Fatalf("conflicting state was mutated:\n%s", calls)
			}
		})
	}
}

func TestDistributionPublishExistingPublicReleaseIsReadOnlyAndExact(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"identical", "missing", "different", "extra", "tag missing", "mutable"} {
		t.Run(variant, func(t *testing.T) {
			f := newPublishFixture(t)
			f.publish(t, "", true)
			f.publishWrite(t, "calls", nil)
			switch variant {
			case "missing", "extra":
				data, err := os.ReadFile(filepath.Join(f.root, "assets.json"))
				if err != nil {
					t.Fatal(err)
				}
				var assets []map[string]any
				if err := json.Unmarshal(data, &assets); err != nil {
					t.Fatal(err)
				}
				if variant == "missing" {
					assets = assets[1:]
				} else {
					assets = append(assets, map[string]any{"id": 200, "name": "extra", "size": 1, "state": "uploaded"})
				}
				f.writeJSON(t, "assets.json", assets)
			case "different":
				f.publishWrite(t, "remote/"+diskImage, []byte("different bytes"))
			case "tag missing":
				f.writeJSON(t, "refs.json", []any{})
			case "mutable":
				f.changeJSON(t, "release.json", func(v map[string]any) { v["immutable"] = false })
			}
			// Public releases from the preceding publisher have no draft marker.
			f.changeJSON(t, "release.json", func(v map[string]any) { v["body"] = "Original release notes" })
			f.publish(t, "", variant == "identical")
			if calls := f.publishCalls(t); strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
				t.Fatalf("public release was mutated:\n%s", calls)
			}
		})
	}
}

func TestDistributionPublishRejectsUnboundAppleEvidenceBeforeProviderAccess(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"version", "schema", "extra", "order", "uuid", "hash", "status", "completed"} {
		t.Run(variant, func(t *testing.T) {
			f := newPublishFixture(t)
			f.changeJSON(t, "dist/apple-notarization.json", func(v map[string]any) {
				stages := v["stages"].([]any)
				switch variant {
				case "version":
					v["version"] = "0.1.1"
				case "schema":
					v["schema"] = 1
				case "extra":
					stages[0].(map[string]any)["private"] = "must not publish"
				case "order":
					v["stages"] = []any{stages[1], stages[0]}
				case "uuid":
					stages[1].(map[string]any)["submission_id"] = "not-a-uuid"
				case "hash":
					stages[1].(map[string]any)["archive_sha256"] = strings.Repeat("E", 64)
				case "status":
					stages[1].(map[string]any)["status"] = "Invalid"
				case "completed":
					stages[0].(map[string]any)["completed_sha256"] = strings.Repeat("e", 64)
				}
			})
			f.canonicalPublishEvidence(t)
			output := f.publish(t, "", false)
			if !strings.Contains(output, "Public Apple evidence does not bind Accepted stages to this final candidate.") {
				t.Fatalf("semantic binding refusal was masked by another gate: %s", output)
			}
			if calls := f.publishCalls(t); calls != "" {
				t.Fatalf("unbound Apple evidence reached GitHub: %s", calls)
			}
		})
	}
}

func TestDistributionPublishBindsPartialDraftToWholeCandidate(t *testing.T) {
	t.Parallel()
	f := newPublishFixture(t)
	f.publish(t, "upload after", false)
	// This disk image was not uploaded before the interruption. The draft's immutable
	// inventory must still reject it before uploading any new bytes.
	f.replaceDiskImage(t, "changed unuploaded asset")
	f.publishWrite(t, "calls", nil)
	f.publish(t, "", false)
	if calls := f.publishCalls(t); strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
		t.Fatalf("partial draft accepted a replacement candidate:\n%s", calls)
	}
}

func TestDistributionPublishVerifiesExistingTagIdentity(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"lightweight", "annotated", "annotated wrong commit", "tag moves", "tag disappears"} {
		t.Run(variant, func(t *testing.T) {
			f := newPublishFixture(t)
			object := map[string]any{"type": "commit", "sha": sourceSHA}
			if strings.HasPrefix(variant, "annotated") {
				object = map[string]any{"type": "tag", "sha": strings.Repeat("3", 40)}
				commit := sourceSHA
				if variant == "annotated wrong commit" {
					commit = strings.Repeat("2", 40)
				}
				f.writeJSON(t, "annotated.json", map[string]any{"sha": strings.Repeat("3", 40), "object": map[string]any{"type": "commit", "sha": commit}})
			}
			f.writeJSON(t, "refs.json", []any{
				map[string]any{"ref": "refs/tags/build-45-1111111", "object": object},
				// The endpoint also returns prefix matches. They must never be
				// mistaken for the exact release ref or treated as duplicates.
				map[string]any{"ref": "refs/tags/build-45-1111111-extra", "object": map[string]any{"type": "commit", "sha": strings.Repeat("4", 40)}},
			})
			success := variant == "lightweight" || variant == "annotated"
			failure := ""
			if variant == "tag moves" || variant == "tag disappears" {
				failure = variant
			}
			f.publish(t, failure, success)
			if !success && strings.Contains(f.publishCalls(t), "PATCH") {
				t.Fatalf("changed tag permitted publication:\n%s", f.publishCalls(t))
			}
		})
	}
}

func TestDistributionPublishRejectsJSONStreamsBeforeProviderAccess(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"agent-job-queue.json", "apple-notarization.json"} {
		t.Run(name, func(t *testing.T) {
			f := newPublishFixture(t)
			path := filepath.Join(f.root, "dist", name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			stream := append(append(append([]byte{}, data...), '\n'), data...)
			if err := os.WriteFile(path, stream, 0600); err != nil {
				t.Fatal(err)
			}
			f.publish(t, "", false)
			if calls := f.publishCalls(t); calls != "" {
				t.Fatalf("JSON stream reached GitHub: %s", calls)
			}
		})
	}
}

func TestDistributionPublishRejectsDuplicateEvidenceKeysBeforeProviderAccess(t *testing.T) {
	t.Parallel()
	f := newPublishFixture(t)
	path := filepath.Join(f.root, "dist/apple-notarization.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := append([]byte(`{"team":"PRIVATE123",`), data[1:]...)
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	f.publish(t, "", false)
	if calls := f.publishCalls(t); calls != "" {
		t.Fatalf("duplicate JSON keys reached GitHub: %s", calls)
	}
}

const diskImage = "Agent-Queue-0.1.0-universal.dmg"

// replaceDiskImage swaps the candidate disk image and keeps its checksum file consistent.
func (f distributionFixture) replaceDiskImage(t *testing.T, body string) {
	t.Helper()
	f.publishWrite(t, "dist/"+diskImage, []byte(body))
	f.publishWrite(t, "dist/"+diskImage+".sha256", []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(body)), diskImage)))
}

func TestDistributionPublishLeavesASupersededBuildToTheNewerBuild(t *testing.T) {
	t.Parallel()
	f := newPublishFixture(t)
	outputs := filepath.Join(f.root, "outputs")
	output, err := f.run(t, []string{"PUBLISH_FAIL=superseded", "GITHUB_OUTPUT=" + outputs}, "dist")
	if err != nil || !strings.Contains(output, "no longer the head of main") {
		t.Fatalf("a superseded build must be skipped successfully: %v: %s", err, output)
	}
	calls := f.publishCalls(t)
	if strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
		t.Fatalf("a superseded build reached a write:\n%s", calls)
	}
	if data, _ := os.ReadFile(outputs); string(data) != "published=false\n" {
		t.Fatalf("delivery must be told nothing was published: %q", data)
	}
	// A failed head lookup proves nothing, so it fails closed before any write.
	f = newPublishFixture(t)
	f.publish(t, "heads", false)
	if calls := f.publishCalls(t); strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
		t.Fatalf("an unknown head reached a write:\n%s", calls)
	}
	f = newPublishFixture(t)
	f.publish(t, "", true, "GITHUB_OUTPUT="+outputs)
	if data, _ := os.ReadFile(outputs); string(data) != "published=false\npublished=true\nwindows=false\n" {
		t.Fatalf("a published build must enable delivery: %q", data)
	}
}

// windowsInstaller makes the directory a windows job's installer comes in, and returns its directory and hash.
func (f distributionFixture) windowsInstaller(t *testing.T, name string, body string) (string, string) {
	t.Helper()
	directory := filepath.Join(f.root, "windows")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	f.publishWrite(t, "windows/"+name, []byte(body))
	return directory, fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

func TestDistributionPublishCarriesTheWindowsInstallerIntoTheDraftOnlyWhenGivenItsHash(t *testing.T) {
	t.Parallel()
	const name = "Agent-Queue-Setup-0.1.0-x64.exe"
	f := newPublishFixture(t)
	directory, hash := f.windowsInstaller(t, name, "the signed installer")
	outputs := filepath.Join(f.root, "outputs")
	output, err := f.run(t, []string{"PUBLISH_ASSETS=7", "WINDOWS_INSTALLER_SHA256=" + hash, "GITHUB_OUTPUT=" + outputs}, "dist", directory)
	if err != nil {
		t.Fatalf("publishing with the installer failed: %v: %s", err, output)
	}
	calls := f.publishCalls(t)
	if strings.Count(calls, "POST https://uploads.github.com/") != 7 || !strings.Contains(calls, "name="+name+"\n") {
		t.Fatalf("the installer was not uploaded into the draft with the six assets:\n%s", calls)
	}
	before, _, _ := strings.Cut(calls, "PATCH repos/owner/project/releases/70\n")
	if !strings.Contains(before, "name="+name+"\n") {
		t.Fatalf("the installer was not in the draft before publication:\n%s", calls)
	}
	if data, _ := os.ReadFile(outputs); string(data) != "published=true\nwindows=true\n" {
		t.Fatalf("delivery must be told the installer is in the release: %q", data)
	}
	if data, err := os.ReadFile(filepath.Join(f.root, "remote", name)); err != nil || string(data) != "the signed installer" {
		t.Fatalf("the release holds other bytes than the windows job's: %v %q", err, data)
	}
	// The notes name the six macOS assets only, so a draft made without the installer is the same candidate.
	var release map[string]any
	data, _ := os.ReadFile(filepath.Join(f.root, "release.json"))
	if err := json.Unmarshal(data, &release); err != nil || strings.Contains(release["body"].(string), "Setup") {
		t.Fatalf("the notes changed with the installer: %v", err)
	}
}

func TestDistributionPublishRefusesAnInstallerThatIsNotTheWindowsJobsBeforeAnyProviderAccess(t *testing.T) {
	t.Parallel()
	const name = "Agent-Queue-Setup-0.1.0-x64.exe"
	for label, prepare := range map[string]func(f distributionFixture) (string, string){
		"another hash": func(f distributionFixture) (string, string) {
			d, _ := f.windowsInstaller(t, name, "an installer")
			return d, strings.Repeat("a", 64)
		},
		"no hash": func(f distributionFixture) (string, string) {
			d, _ := f.windowsInstaller(t, name, "an installer")
			return d, ""
		},
		"a capital hash": func(f distributionFixture) (string, string) {
			d, h := f.windowsInstaller(t, name, "an installer")
			return d, strings.ToUpper(h)
		},
		"an unsigned name": func(f distributionFixture) (string, string) {
			return f.windowsInstaller(t, "Agent-Queue-Setup-0.1.0-x64-unsigned.exe", "an installer")
		},
		"another version": func(f distributionFixture) (string, string) {
			return f.windowsInstaller(t, "Agent-Queue-Setup-0.2.0-x64.exe", "an installer")
		},
		"an empty file": func(f distributionFixture) (string, string) { return f.windowsInstaller(t, name, "") },
	} {
		t.Run(label, func(t *testing.T) {
			f := newPublishFixture(t)
			directory, hash := prepare(f)
			if _, err := f.run(t, []string{"PUBLISH_ASSETS=7", "WINDOWS_INSTALLER_SHA256=" + hash}, "dist", directory); err == nil {
				t.Fatal("published an installer that is not the windows job's")
			}
			if calls := f.publishCalls(t); calls != "" {
				t.Fatalf("a refused installer reached the provider:\n%s", calls)
			}
		})
	}
	// A second file beside it is refused too.
	f := newPublishFixture(t)
	directory, hash := f.windowsInstaller(t, name, "an installer")
	f.publishWrite(t, "windows/extra.exe", []byte("x"))
	if _, err := f.run(t, []string{"WINDOWS_INSTALLER_SHA256=" + hash}, "dist", directory); err == nil || f.publishCalls(t) != "" {
		t.Fatal("published with a second file in the Windows directory", err)
	}
}

func TestDistributionPublishLeavesAnImmutableReleaseAsItWasPublished(t *testing.T) {
	t.Parallel()
	const name = "Agent-Queue-Setup-0.1.0-x64.exe"
	f := newPublishFixture(t)
	f.publish(t, "", true)
	// Published without the installer, it stays without: the run succeeds, uploads nothing and says no Windows asset is in the release.
	directory, hash := f.windowsInstaller(t, name, "the signed installer")
	outputs := filepath.Join(f.root, "outputs")
	f.publishWrite(t, "calls", nil)
	if output, err := f.run(t, []string{"WINDOWS_INSTALLER_SHA256=" + hash, "GITHUB_OUTPUT=" + outputs}, "dist", directory); err != nil {
		t.Fatalf("a rerun over a release without the installer failed: %v: %s", err, output)
	}
	if calls := f.publishCalls(t); strings.Contains(calls, "POST") || strings.Contains(calls, "PATCH") {
		t.Fatalf("an immutable release was written to:\n%s", calls)
	}
	if data, _ := os.ReadFile(outputs); string(data) != "published=true\nwindows=false\n" {
		t.Fatalf("delivery must be told there is no Windows asset: %q", data)
	}
	// And one that carries the installer is not accepted by a run that was not given it.
	g := newPublishFixture(t)
	directory, hash = g.windowsInstaller(t, name, "the signed installer")
	if output, err := g.run(t, []string{"PUBLISH_ASSETS=7", "WINDOWS_INSTALLER_SHA256=" + hash}, "dist", directory); err != nil {
		t.Fatalf("publication failed: %v: %s", err, output)
	}
	if output, err := g.run(t, []string{"PUBLISH_ASSETS=7"}, "dist"); err == nil || !strings.Contains(output, "was not given") {
		t.Fatalf("a run without the installer accepted a release that has one: %v: %s", err, output)
	}
}
