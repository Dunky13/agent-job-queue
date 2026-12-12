package tooling

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testTool(t *testing.T, directory, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\nset -eu\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
}
func TestPrePushPreservesFullRangeAndFailsClosed(t *testing.T) {
	hook, err := filepath.Abs("../../.githooks/pre-push")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, local, remote, reference, lookup, resolve, check, base string
		code                                                         int
	}{{"new branch", strings.Repeat("1", 40), strings.Repeat("0", 40), "refs/heads/feature", "0", "0", "0", strings.Repeat("2", 40), 0}, {"existing branch", strings.Repeat("1", 40), strings.Repeat("3", 40), "refs/heads/feature", "0", "0", "0", strings.Repeat("2", 40), 0}, {"bootstrap", strings.Repeat("1", 40), strings.Repeat("0", 40), "refs/heads/feature", "1", "0", "0", strings.Repeat("0", 40), 0}, {"lookup failure", strings.Repeat("1", 40), strings.Repeat("3", 40), "refs/heads/feature", "128", "0", "0", "", 128}, {"resolve failure", strings.Repeat("1", 40), strings.Repeat("3", 40), "refs/heads/feature", "0", "128", "0", "", 128}, {"checker failure", strings.Repeat("1", 40), strings.Repeat("3", 40), "refs/heads/feature", "0", "0", "17", strings.Repeat("2", 40), 17}, {"deletion", strings.Repeat("0", 40), strings.Repeat("3", 40), "refs/heads/feature", "0", "0", "0", "", 0}, {"tag", strings.Repeat("1", 40), strings.Repeat("3", 40), "refs/tags/version", "0", "0", "0", "", 0}} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			calls := filepath.Join(root, "calls")
			testTool(t, root, "git", `case "$1" in
show-ref) exit "$HOOK_LOOKUP";;
rev-parse) printf '%s\n' "$HOOK_MAIN"; exit "$HOOK_RESOLVE";;
*) exit 99;;
esac
`)
			testTool(t, root, "go", `printf '%s\n' "$*" > "$HOOK_CALLS"
exit "$HOOK_CHECK"
`)
			cmd := exec.Command("/bin/sh", hook, "origin", "unused")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "HOOK_CALLS="+calls, "HOOK_MAIN="+strings.Repeat("2", 40), "HOOK_LOOKUP="+test.lookup, "HOOK_RESOLVE="+test.resolve, "HOOK_CHECK="+test.check)
			cmd.Stdin = strings.NewReader("refs/heads/feature " + test.local + " " + test.reference + " " + test.remote + "\n")
			output, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				code = cmd.ProcessState.ExitCode()
			}
			if code != test.code {
				t.Fatalf("code%d want%d: %s", code, test.code, output)
			}
			body, err := os.ReadFile(calls)
			if test.base == "" {
				if !os.IsNotExist(err) {
					t.Fatal("checker invoked after refusal or irrelevant ref")
				}
			} else {
				expected := "run -p 2 ./cmd/queue-tool check-commits --base " + test.base + " --head " + test.local + " --verify-local"
				if err != nil || strings.TrimSpace(string(body)) != expected {
					t.Fatalf("range mismatch %q %v", body, err)
				}
			}
		})
	}
}
func TestRenderReleaseWritesOnlyTheManifest(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "Agent-Queue-0.1.0-universal.zip")
	if err := os.WriteFile(archive, []byte("immutable archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "out")
	if err := RenderRelease(archive, "0.1.0", "build-123-aaaaaaa", strings.Repeat("a", 40), 123, output); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 1 || entries[0].Name() != "agent-job-queue.json" {
		t.Fatalf("expected only the manifest: %v %v", entries, err)
	}
}
func TestManifestRejectsUntrustedInputs(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "unexpected.zip")
	os.WriteFile(archive, nil, 0o600)
	if _, err := CreateManifest(archive, "0.1.0", "build-1-aaaaaaa", strings.Repeat("a", 40), 1); err == nil {
		t.Fatal("accepted wrong asset name")
	}
}
func TestSourceBoundaryFindsPrivatePathsAndSymlinks(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("git", "init", "--quiet", root)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	file := filepath.Join(root, "public.txt")
	os.WriteFile(file, []byte("portable source"), 0o600)
	if err := CheckSource(root); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(file, []byte("/"+"Users/fictional/checkout"), 0o600)
	if err := CheckSource(root); err == nil {
		t.Fatal("accepted a machine home path")
	}
	os.Remove(file)
	os.Symlink("missing", file)
	if err := CheckSource(root); err == nil {
		t.Fatal("accepted source symlink")
	}
}

func TestSourceBoundaryRejectsEmDashes(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("git", "init", "--quiet", root)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	for _, test := range []struct {
		name, body string
		rejected   bool
	}{
		{"public.txt", "a \u2014 b", true},
		{"asset.bin", "\x00\u2014", false},
	} {
		file := filepath.Join(root, test.name)
		if err := os.WriteFile(file, []byte(test.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckSource(root); (err != nil) != test.rejected {
			t.Fatalf("%s %q: %v", test.name, test.body, err)
		}
		os.Remove(file)
	}
}

// commitFixture starts an empty private repository and returns a git runner that
// commits as the given identity.
func commitFixture(t *testing.T, name, email string) func(...string) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A hook or shell can export these; they would redirect git to another repository or identity.
	for _, variable := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(variable, "")
		os.Unsetenv(variable)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "user.name=" + name, "-c", "user.email=" + email}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	return git
}

func TestCheckCommitsMapsTheMaintainerNoreplyAlias(t *testing.T) {
	git := commitFixture(t, "Marc Went", "Dunky13@users.noreply.github.com")
	git("commit", "-q", "--allow-empty", "-m", "web squash\n\nSigned-off-by: Marc Went <marc@went.io>")
	if err := CheckCommits("", "HEAD", false, ""); err == nil || !strings.Contains(err.Error(), "missing author-matching DCO sign-off") {
		t.Fatalf("Unmapped noreply author passed: %v", err)
	}
	if err := os.WriteFile(".mailmap", []byte("Marc Went <marc@went.io> <Dunky13@users.noreply.github.com>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckCommits("", "HEAD", false, ""); err != nil {
		t.Fatalf("Mapped noreply author rejected: %v", err)
	}
}

// The repository's .mailmap is the only thing that accepts Dependabot: its
// commits are authored by the bot noreply address and signed off by support@.
func TestCheckCommitsAcceptsOnlyTheDependabotBotSignOff(t *testing.T) {
	mailmap, err := os.ReadFile("../../.mailmap")
	if err != nil {
		t.Fatal(err)
	}
	const bot = "49699333+dependabot[bot]@users.noreply.github.com"
	const trailer = "Signed-off-by: dependabot[bot] <support@github.com>"
	for _, test := range []struct {
		name, author, email, message string
		accepted                     bool
	}{
		{"bot squash", "dependabot[bot]", bot, "bump\n\n" + trailer, true},
		{"bot without sign-off", "dependabot[bot]", bot, "bump", false},
		{"person using the bot sign-off", "Contributor", "contributor@example.com", "bump\n\n" + trailer, false},
		{"other bot id", "dependabot[bot]", "1+dependabot[bot]@users.noreply.github.com", "bump\n\n" + trailer, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			git := commitFixture(t, test.author, test.email)
			if err := os.WriteFile(".mailmap", mailmap, 0o600); err != nil {
				t.Fatal(err)
			}
			git("commit", "-q", "--allow-empty", "-m", test.message)
			if err := CheckCommits("", "HEAD", false, ""); (err == nil) != test.accepted {
				t.Fatalf("accepted=%v: %v", test.accepted, err)
			}
		})
	}
}
