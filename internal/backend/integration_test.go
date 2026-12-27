//go:build unix

package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

type integrationFixture struct{ home, codex, claude string }

func integrationTestFixture(t *testing.T) integrationFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home with 'quote")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	return integrationFixture{home, filepath.Join(home, ".codex/AGENTS.md"), filepath.Join(home, ".claude/CLAUDE.md")}
}

func integrationTestWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func integrationTestRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func integrationTestRow(t *testing.T, runner string) Object {
	t.Helper()
	for _, row := range IntegrationSnapshot()["runners"].([]Object) {
		if row["id"] == runner {
			return row
		}
	}
	t.Fatal("missing runner")
	return nil
}

func TestIntegrationStatusAndRemovalAreReadOnly(t *testing.T) {
	f := integrationTestFixture(t)
	for _, runner := range []string{"codex", "claude"} {
		row := integrationTestRow(t, runner)
		if row["configured"] != false || row["error"] != nil {
			t.Fatalf("initial state: %v", row)
		}
		if err := IntegrationChange(runner, "remove"); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(f.home)
	if len(entries) != 0 {
		t.Fatalf("read-only call created %v", entries)
	}
	command := strings.Split(strings.Split(IntegrationInstruction(), "```sh\n")[1], " run --label ")[0]
	output, err := exec.Command("/bin/sh", "-c", "printf '%s' "+command).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != installedCLIPath() {
		t.Fatalf("unsafe quoting: %q", output)
	}
	for _, text := range []string{"stdin receives EOF", "do not nest", "Do not change the operator's parallel job limit"} {
		if !strings.Contains(IntegrationInstruction(), text) {
			t.Errorf("missing instruction %q", text)
		}
	}
}

func TestIntegrationInstallIsExplicitAndIdempotent(t *testing.T) {
	f := integrationTestFixture(t)
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(f.codex)
	if err != nil {
		t.Fatal(err)
	}
	content := integrationTestRead(t, f.codex)
	if before.Mode().Perm() != 0600 || integrationTestRow(t, "codex")["configured"] != true {
		t.Fatal("not privately configured")
	}
	if _, err := os.Stat(f.claude); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("sibling integration created")
	}
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(f.codex)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || !bytes.Equal(content, integrationTestRead(t, f.codex)) {
		t.Fatal("idempotent call changed file")
	}
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(f.codex), "*.agent-job-queue-backup-*"))
	if len(backups) != 0 {
		t.Fatal("idempotent call created backups")
	}
}

// A section with the first instruction text is still this app's: status reads
// it as configured, install replaces it in place with the current text and
// keeps the text before it, and remove removes it.
func TestIntegrationUpgradesAnEarlierInstructionInPlace(t *testing.T) {
	f := integrationTestFixture(t)
	old := append([]byte("# Mine\n\n"), integrationBlockOf(integrationInstructionV1(), 2)...)
	integrationTestWrite(t, f.claude, old)
	if integrationTestRow(t, "claude")["configured"] != true {
		t.Fatal("an earlier section must read as configured")
	}
	if err := IntegrationChange("claude", "install"); err != nil {
		t.Fatal(err)
	}
	want := append([]byte("# Mine\n\n"), integrationBlock(2)...)
	if got := integrationTestRead(t, f.claude); !bytes.Equal(got, want) {
		t.Fatalf("install did not replace the earlier section in place:\n%s", got)
	}
	if got := string(integrationTestRead(t, f.claude)); !strings.Contains(got, " wait JOB_ID") || strings.Contains(got, "progress with agent-heavy status") {
		t.Fatalf("the current instruction must name wait and the full status command:\n%s", got)
	}
	integrationTestWrite(t, f.claude, old)
	if err := IntegrationChange("claude", "remove"); err != nil {
		t.Fatal(err)
	}
	if got := string(integrationTestRead(t, f.claude)); got != "# Mine" {
		t.Fatalf("remove left %q", got)
	}
}

func TestIntegrationPreservesBytesModesAndBackups(t *testing.T) {
	for _, original := range [][]byte{nil, []byte("no final newline"), []byte("import shared.md\n"), []byte("# Heading\r\n\r\nPrivate text\r\n"), {0xff, 0xfe, 0}} {
		t.Run(string(original), func(t *testing.T) {
			f := integrationTestFixture(t)
			integrationTestWrite(t, f.claude, original)
			if err := os.Chmod(f.claude, 0640); err != nil {
				t.Fatal(err)
			}
			var backupSeen bool
			hooks := integrationHooks{write: func(parent *os.File, name string, data []byte) error {
				if strings.HasSuffix(name, ".tmp") {
					backups, _ := filepath.Glob(filepath.Join(filepath.Dir(f.claude), "*.agent-job-queue-backup-*"))
					if len(backups) != 1 || !bytes.Equal(integrationTestRead(t, backups[0]), original) {
						t.Fatal("backup must precede replacement")
					}
					info, _ := os.Stat(backups[0])
					if info.Mode().Perm() != 0600 {
						t.Fatal("backup permissions")
					}
					backupSeen = true
				}
				return integrationPrivateWrite(parent, name, data)
			}}
			if err := integrationChange("claude", "install", hooks); err != nil {
				t.Fatal(err)
			}
			if !backupSeen {
				t.Fatal("backup missing")
			}
			info, _ := os.Stat(f.claude)
			if info.Mode().Perm() != 0640 || !bytes.HasPrefix(integrationTestRead(t, f.claude), original) {
				t.Fatal("lost bytes or permissions")
			}
			if err := IntegrationChange("claude", "remove"); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(integrationTestRead(t, f.claude), original) {
				t.Fatal("round trip changed unrelated bytes")
			}
		})
	}
}

func TestIntegrationPreservesEditsOutsideBlockAndRefusesManagedEdits(t *testing.T) {
	f := integrationTestFixture(t)
	integrationTestWrite(t, f.claude, []byte("Original"))
	if err := IntegrationChange("claude", "install"); err != nil {
		t.Fatal(err)
	}
	valid := integrationTestRead(t, f.claude)
	data := append(append([]byte("New prefix\r\n"), valid...), []byte("\r\nNew suffix")...)
	integrationTestWrite(t, f.claude, data)
	if err := IntegrationChange("claude", "remove"); err != nil {
		t.Fatal(err)
	}
	if string(integrationTestRead(t, f.claude)) != "New prefix\r\nOriginal\r\nNew suffix" {
		t.Fatal("unrelated edits lost")
	}
	for _, damaged := range [][]byte{bytes.Replace(valid, []byte("conservatively"), []byte("SECRET"), 1), append(append([]byte{}, valid...), valid...), bytes.Replace(valid, []byte(integrationEnd), nil, 1), []byte(integrationEnd), []byte("<!-- agent-job-queue:begin v9 -->\nSECRET\n"), bytes.Replace(valid, []byte("Original\n\n"), []byte("Original\n"), 1)} {
		integrationTestWrite(t, f.claude, damaged)
		row := integrationTestRow(t, "claude")
		if row["configured"] != false || row["error"] == nil || strings.Contains(row["error"].(string), "SECRET") {
			t.Fatalf("unsafe snapshot: %v", row)
		}
		for _, action := range []string{"install", "remove"} {
			err := IntegrationChange("claude", action)
			if err == nil || !strings.Contains(err.Error(), "edited") {
				t.Fatalf("accepted managed modification: %v", err)
			}
			if !bytes.Equal(integrationTestRead(t, f.claude), damaged) {
				t.Fatal("damaged block overwritten")
			}
		}
	}
}

func TestIntegrationOverrideSelectionMatchesRustWhitespace(t *testing.T) {
	for _, content := range [][]byte{nil, []byte(" \n"), []byte("\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"), []byte("Actual override"), {0x1c}, {0x1d}, {0x1e}, {0x1f}, {0xff}, {0}, []byte("\u200b"), []byte("\ufeff")} {
		t.Run(string(content), func(t *testing.T) {
			f := integrationTestFixture(t)
			original := []byte("Base instructions")
			integrationTestWrite(t, f.codex, original)
			override := filepath.Join(filepath.Dir(f.codex), "AGENTS.override.md")
			integrationTestWrite(t, override, content)
			active := strings.TrimSpace(string(content)) != ""
			expected := f.codex
			if active {
				expected = override
			}
			if integrationTestRow(t, "codex")["path"] != expected {
				t.Fatal("wrong precedence")
			}
			if err := IntegrationChange("codex", "install"); err != nil {
				t.Fatal(err)
			}
			if err := IntegrationChange("codex", "remove"); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(integrationTestRead(t, f.codex), original) || !bytes.Equal(integrationTestRead(t, override), content) {
				t.Fatal("override round trip lost content")
			}
		})
	}
}

func TestIntegrationRejectsUnsafePathsAndInstructionBudget(t *testing.T) {
	f := integrationTestFixture(t)
	for _, value := range []string{"relative", "", f.home + "/nested/../elsewhere"} {
		t.Setenv("CODEX_HOME", value)
		if integrationTestRow(t, "codex")["error"] == nil {
			t.Fatal("unsafe path accepted")
		}
		if err := IntegrationChange("codex", "install"); err == nil {
			t.Fatal("unsafe path changed")
		}
	}
	t.Setenv("CODEX_HOME", filepath.Dir(f.codex))
	integrationTestWrite(t, f.codex, bytes.Repeat([]byte{'x'}, integrationCodexMaxBytes))
	if err := IntegrationChange("codex", "install"); err == nil || !strings.Contains(err.Error(), "32 KiB") {
		t.Fatalf("budget not enforced: %v", err)
	}
	integrationTestWrite(t, f.codex, nil)
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	integrationTestWrite(t, f.codex, append(integrationTestRead(t, f.codex), bytes.Repeat([]byte{'x'}, integrationCodexMaxBytes)...))
	if integrationTestRow(t, "codex")["configured"] != false {
		t.Fatal("oversized instruction claimed active")
	}
	if err := IntegrationChange("codex", "remove"); err != nil {
		t.Fatal(err)
	}
	if len(integrationTestRead(t, f.codex)) != integrationCodexMaxBytes {
		t.Fatal("budget cleanup lost data")
	}
}

func TestIntegrationRejectsSymlinksHardlinksFIFOAndWritableFiles(t *testing.T) {
	for _, kind := range []string{"symlink-file", "symlink-parent", "symlink-override", "hardlink", "fifo", "writable-file", "writable-parent"} {
		t.Run(kind, func(t *testing.T) {
			f := integrationTestFixture(t)
			outside := filepath.Join(f.home, "outside")
			integrationTestWrite(t, outside, []byte("Do not edit"))
			if err := os.Mkdir(filepath.Dir(f.claude), 0700); err != nil {
				t.Fatal(err)
			}
			runner := "claude"
			switch kind {
			case "symlink-file":
				if err := os.Symlink(outside, f.claude); err != nil {
					t.Fatal(err)
				}
			case "symlink-parent":
				if err := os.Remove(filepath.Dir(f.claude)); err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(f.home, "other")
				if err := os.Mkdir(other, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, filepath.Dir(f.claude)); err != nil {
					t.Fatal(err)
				}
			case "symlink-override":
				runner = "codex"
				if err := os.Mkdir(filepath.Dir(f.codex), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(filepath.Dir(f.codex), "AGENTS.override.md")); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(outside, f.claude); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := unix.Mkfifo(f.claude, 0600); err != nil {
					t.Fatal(err)
				}
			case "writable-file":
				integrationTestWrite(t, f.claude, nil)
				if err := os.Chmod(f.claude, 0666); err != nil {
					t.Fatal(err)
				}
			case "writable-parent":
				if err := os.Chmod(filepath.Dir(f.claude), 0770); err != nil {
					t.Fatal(err)
				}
			}
			if integrationTestRow(t, runner)["error"] == nil {
				t.Fatal("unsafe instruction accepted")
			}
			if err := IntegrationChange(runner, "install"); err == nil {
				t.Fatal("unsafe instruction changed")
			}
			if string(integrationTestRead(t, outside)) != "Do not edit" {
				t.Fatal("symlink target changed")
			}
		})
	}
}

func TestIntegrationLockAndConcurrentMutationProtection(t *testing.T) {
	for _, kind := range []string{"locked", "unsafe-lock", "file", "parent", "override", "backup-failure"} {
		t.Run(kind, func(t *testing.T) {
			f := integrationTestFixture(t)
			runner, path := "claude", f.claude
			if kind == "override" {
				runner, path = "codex", f.codex
			}
			integrationTestWrite(t, path, []byte("Original"))
			if kind == "locked" || kind == "unsafe-lock" {
				lock, err := os.OpenFile(filepath.Join(filepath.Dir(path), ".agent-job-queue.lock"), os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if kind == "locked" {
					if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := lock.Chmod(0644); err != nil {
						t.Fatal(err)
					}
				}
				if err := IntegrationChange(runner, "install"); err == nil {
					t.Fatal("unsafe lock accepted")
				}
				return
			}
			hooks := integrationHooks{write: func(parent *os.File, name string, data []byte) error {
				if kind == "backup-failure" {
					return errors.New("backup unavailable")
				}
				if err := integrationPrivateWrite(parent, name, data); err != nil {
					return err
				}
				if strings.HasSuffix(name, ".tmp") {
					switch kind {
					case "file":
						integrationTestWrite(t, path, []byte("Concurrent human edit"))
					case "parent":
						if err := os.Rename(filepath.Dir(path), filepath.Join(f.home, "old-dir")); err != nil {
							t.Fatal(err)
						}
						integrationTestWrite(t, path, []byte("New directory contents"))
					case "override":
						integrationTestWrite(t, filepath.Join(filepath.Dir(path), "AGENTS.override.md"), []byte("New higher-priority rules"))
					}
				}
				return nil
			}}
			err := integrationChange(runner, "install", hooks)
			if err == nil {
				t.Fatal("concurrent edit overwritten")
			}
			expected := "Original"
			if kind == "file" {
				expected = "Concurrent human edit"
			}
			if kind == "parent" {
				expected = "New directory contents"
			}
			if string(integrationTestRead(t, path)) != expected {
				t.Fatalf("lost concurrent contents: %q", integrationTestRead(t, path))
			}
			temporaries, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.tmp"))
			if len(temporaries) != 0 {
				t.Fatal("temporary leaked")
			}
		})
	}
}

func TestIntegrationUserRegistryRunnerRoundTrip(t *testing.T) {
	f := integrationTestFixture(t)
	t.Setenv("EXAMPLE_HARNESS_HOME", "")
	os.Unsetenv("EXAMPLE_HARNESS_HOME")
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"),
		[]byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","homeVariable":"EXAMPLE_HARNESS_HOME","processPatterns":["*/bin/gemini"]}]`))
	if runners, err := integrationRunners(); err != nil || len(runners) != 3 || !slices.Equal(runners[2].ProcessPatterns, []string{"*/bin/gemini"}) {
		t.Fatalf("user process patterns were not loaded: %v %+v", err, runners)
	}
	row := integrationTestRow(t, "gemini")
	want := filepath.Join(f.home, ".gemini/GEMINI.md")
	if row["path"] != want || row["configured"] != false || row["error"] != nil {
		t.Fatalf("user runner row: %v", row)
	}
	if err := IntegrationChange("gemini", "install"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(integrationTestRead(t, want), []byte("<!-- agent-job-queue:begin v1")) || integrationTestRow(t, "gemini")["configured"] != true {
		t.Fatal("install did not add the marked block")
	}
	custom := filepath.Join(f.home, "gemini-home")
	t.Setenv("EXAMPLE_HARNESS_HOME", custom)
	if integrationTestRow(t, "gemini")["path"] != filepath.Join(custom, "GEMINI.md") {
		t.Fatal("home variable ignored")
	}
	t.Setenv("EXAMPLE_HARNESS_HOME", filepath.Dir(want))
	if err := IntegrationChange("gemini", "remove"); err != nil || integrationTestRow(t, "gemini")["configured"] != false {
		t.Fatalf("remove failed: %v", err)
	}
	if err := IntegrationChange("unknown", "install"); err == nil {
		t.Fatal("unknown runner accepted")
	}
}

func TestIntegrationRejectsInvalidRegistry(t *testing.T) {
	f := integrationTestFixture(t)
	path := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	good := `{"id":"ok","name":"Ok","instructionFile":"a.md"}`
	entry := func(field, value string) string {
		fields := map[string]string{"id": `"x"`, "name": `"X"`, "instructionFile": `"a.md"`}
		fields[field] = value
		out := `[{"id":` + fields["id"] + `,"name":` + fields["name"] + `,"instructionFile":` + fields["instructionFile"]
		if field == "homeVariable" || field == "processPatterns" || field == "assistCommand" {
			out += `,"` + field + `":` + value
		}
		return out + `}]`
	}
	for name, content := range map[string]string{
		"object":                `{"id":"x"}`,
		"null":                  `null`,
		"trailing":              `[] []`,
		"trailing junk":         `[]x`,
		"unknown field":         `[{"id":"x","name":"X","instructionFile":"a.md","extra":1}]`,
		"patterns empty":        entry("processPatterns", `[]`),
		"patterns string":       entry("processPatterns", `"x"`),
		"pattern empty":         entry("processPatterns", `[""]`),
		"pattern null":          entry("processPatterns", `[null]`),
		"pattern all":           entry("processPatterns", `["*/*"]`),
		"pattern control":       entry("processPatterns", `["abc\u0007"]`),
		"pattern short":         entry("processPatterns", `["*/a*b/*"]`),
		"pattern long":          entry("processPatterns", `["`+strings.Repeat("a", 257)+`"]`),
		"pattern count":         entry("processPatterns", `[`+strings.Repeat(`"abc",`, 16)+`"abc"]`),
		"assist relative":       entry("assistCommand", `["x"]`),
		"assist empty":          entry("assistCommand", `[]`),
		"assist string":         entry("assistCommand", `"/bin/harness -p"`),
		"assist null entry":     entry("assistCommand", `["/bin/harness",null]`),
		"assist uncleaned":      entry("assistCommand", `["/opt/../bin/harness"]`),
		"assist dot path":       entry("assistCommand", `["./harness"]`),
		"assist tilde":          entry("assistCommand", `["~/bin/harness"]`),
		"assist directory":      entry("assistCommand", `["/usr/bin/"]`),
		"assist shell":          entry("assistCommand", `["/bin/sh","-c","harness; rm -rf ~"]`),
		"assist zsh":            entry("assistCommand", `["/bin/zsh","-c","harness"]`),
		"assist env":            entry("assistCommand", `["/usr/bin/env","harness"]`),
		"assist sudo":           entry("assistCommand", `["/usr/bin/sudo","harness"]`),
		"assist newline":        entry("assistCommand", `["/bin/harness","-p\nrm -rf ~"]`),
		"assist nul":            entry("assistCommand", `["/bin/harness\u0000x"]`),
		"assist escape":         entry("assistCommand", `["/bin/harness","\u001b[2J"]`),
		"assist long argument":  entry("assistCommand", `["/bin/harness","`+strings.Repeat("a", 1025)+`"]`),
		"assist many arguments": entry("assistCommand", `["/bin/harness"`+strings.Repeat(`,"a"`, 32)+`]`),
		"built-in id":           `[{"id":"codex","name":"X","instructionFile":"a.md"}]`,
		"duplicate":             `[` + good + `,` + good + `]`,
		"bad id":                entry("id", `"Bad Id"`),
		"digit id":              entry("id", `"1x"`),
		"long id":               entry("id", `"`+strings.Repeat("a", 33)+`"`),
		"empty name":            entry("name", `""`),
		"control name":          entry("name", `"a\u0007b"`),
		"long name":             entry("name", `"`+strings.Repeat("n", 65)+`"`),
		"lowercase var":         entry("homeVariable", `"home_x"`),
		"HOME":                  entry("homeVariable", `"HOME"`),
		"codex var":             entry("homeVariable", `"CODEX_HOME"`),
		"claude var":            entry("homeVariable", `"CLAUDE_CONFIG_DIR"`),
		"dotdot":                entry("instructionFile", `"../a.md"`),
		"embedded dotdot":       entry("instructionFile", `"a/../b.md"`),
		"tilde":                 entry("instructionFile", `"~/a.md"`),
		"uncleaned":             entry("instructionFile", `"a//b.md"`),
		"not markdown":          entry("instructionFile", `"a.txt"`),
		"empty file":            entry("instructionFile", `""`),
		"codex file":            entry("instructionFile", `".codex/AGENTS.md"`),
		"codex override":        entry("instructionFile", `".codex/AGENTS.override.md"`),
		"claude file":           entry("instructionFile", `".claude/CLAUDE.md"`),
	} {
		t.Run(name, func(t *testing.T) {
			// A valid first entry must not be exposed when a later one is invalid.
			if name != "object" && name != "null" && name != "trailing" && name != "trailing junk" && name != "duplicate" {
				content = `[` + good + `,` + content[1:]
			}
			integrationTestWrite(t, path, []byte(content))
			if err := IntegrationChange("claude", "remove"); err != nil {
				t.Fatalf("built-ins must still work: %v", err)
			}
			rows := IntegrationSnapshot()["runners"].([]Object)
			if len(rows) != 3 || rows[2]["id"] != integrationRegistryErrorID || rows[2]["error"] == nil || integrationRunnerID.MatchString(integrationRegistryErrorID) {
				t.Fatalf("accepted %s: %v", content, rows)
			}
			if err := IntegrationChange("ok", "install"); err == nil {
				t.Fatal("partially loaded entry is usable")
			}
		})
	}
}

func TestIntegrationRegistryReadIsPrivate(t *testing.T) {
	f := integrationTestFixture(t)
	path := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	body := []byte(`[{"id":"ok","name":"Ok","instructionFile":"a.md"}]`)
	assertRejected := func(label string) {
		t.Helper()
		rows := IntegrationSnapshot()["runners"].([]Object)
		if len(rows) != 3 || rows[2]["id"] != integrationRegistryErrorID {
			t.Fatalf("%s accepted: %v", label, rows)
		}
	}
	integrationTestWrite(t, path, body)
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	assertRejected("world-writable file")
	for _, mode := range []os.FileMode{0620, 0660} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		assertRejected("group-writable file")
		if err := IntegrationSnapshot()["runners"].([]Object)[2]["error"].(string); !strings.Contains(err, "runners.json must not be group/world-writable") || strings.Contains(err, "Instructions") {
			t.Fatalf("unclear message: %s", err)
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if len(IntegrationSnapshot()["runners"].([]Object)) != 3 || integrationTestRow(t, "ok")["error"] != nil {
		t.Fatal("private file rejected")
	}
	target := filepath.Join(f.home, "real.json")
	integrationTestWrite(t, target, body)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	assertRejected("symlink")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	integrationTestWrite(t, path, append([]byte("["), bytes.Repeat([]byte(" "), integrationMaxBytes)...))
	assertRejected("oversized file")
}

func TestIntegrationRegistryClearErrors(t *testing.T) {
	f := integrationTestFixture(t)
	// "claude by base" needs the variable to point at the built-in's directory.
	t.Setenv("X_HOME", filepath.Join(f.home, ".claude"))
	registry := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	integrationTestWrite(t, registry, []byte(`[{"id":"x","name":"X","instructionFile":"elsewhere/CLAUDE.md","homeVariable":"X_HOME"}]`))
	if row := IntegrationSnapshot()["runners"].([]Object); len(row) != 3 || !strings.Contains(row[2]["error"].(string), "already manages") {
		t.Fatalf("shared target accepted: %v", row)
	}

	// A broken registry only fails the exit code of its own row or a full status.
	if err := os.Chmod(registry, 0666); err != nil {
		t.Fatal(err)
	}
	if code := IntegrationMain([]string{"remove", "--runner", "codex"}); code != 0 {
		t.Fatalf("targeted remove exit %d", code)
	}
	if code := IntegrationMain([]string{"status"}); code != 1 {
		t.Fatalf("status exit %d", code)
	}
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}

	// A symlinked registry directory names the link, even when runners.json does not exist.
	real := filepath.Join(f.home, "real-agent-heavy")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.home, ".config/agent-heavy")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	rows := IntegrationSnapshot()["runners"].([]Object)
	message, _ := rows[len(rows)-1]["error"].(string)
	if !strings.Contains(message, link+" is a symlink") || strings.Contains(message, "runners.json runners.json") {
		t.Fatalf("symlink message: %q", message)
	}
}

func TestIntegrationRegistryCaseFoldedCollisionsAndMessages(t *testing.T) {
	f := integrationTestFixture(t)
	registry := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	rejected := func(content, want string) {
		t.Helper()
		integrationTestWrite(t, registry, []byte(content))
		rows := IntegrationSnapshot()["runners"].([]Object)
		message, _ := rows[len(rows)-1]["error"].(string)
		if len(rows) != 3 || !strings.Contains(message, want) || strings.Contains(message, "Instructions") {
			t.Fatalf("%s: %v", content, rows)
		}
	}
	rejected(`[{"id":"x","name":"X","instructionFile":".claude/claude.md"}]`, "already manages")
	rejected(`[{"id":"x","name":"X","instructionFile":".Codex/AGENTS.md"}]`, "already manages")
	rejected(`[{"id":"x","name":"X","instructionFile":"a/B.md"},{"id":"y","name":"Y","instructionFile":"A/b.md"}]`, "already manages")

	// A targeted runner that itself errors keeps exit 1 even for status --runner.
	if err := os.WriteFile(registry, []byte(`[]`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", "relative")
	if code := IntegrationMain([]string{"status", "--runner", "codex"}); code != 1 {
		t.Fatalf("targeted runner error exit %d", code)
	}
	t.Setenv("CODEX_HOME", filepath.Join(f.home, ".codex"))

	// The shared reader's directory message is reworded for the registry.
	if err := os.Chmod(filepath.Dir(registry), 0777); err != nil {
		t.Fatal(err)
	}
	rows := IntegrationSnapshot()["runners"].([]Object)
	message, _ := rows[len(rows)-1]["error"].(string)
	if !strings.Contains(message, "runners.json directory path has a group/world-writable parent") || strings.Contains(message, "Instructions") {
		t.Fatalf("directory message: %q", message)
	}
}

func TestIntegrationSnapshotNamesTheRegistry(t *testing.T) {
	f := integrationTestFixture(t)
	want := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	if got := IntegrationSnapshot()["registry"]; got != want {
		t.Fatalf("registry = %v, want %s", got, want)
	}
	// The path is named whether or not the file exists, and a bad file does not hide it.
	integrationTestWrite(t, want, []byte("{"))
	if got := IntegrationSnapshot()["registry"]; got != want {
		t.Fatalf("registry with a bad file = %v, want %s", got, want)
	}
}

// integrationGolden writes or checks one status the Linux shell reads strictly. The paths in it are those of a fixed
// account, never the machine's: the temporary home the scenario used is replaced before the comparison.
func integrationGolden(t *testing.T, name, home string) {
	t.Helper()
	body, err := json.Marshal(IntegrationSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	body = bytes.ReplaceAll(body, []byte(home), []byte("/srv/queue-account"))
	var indented bytes.Buffer
	if err := json.Indent(&indented, body, "", "  "); err != nil {
		t.Fatal(err)
	}
	indented.WriteByte('\n')
	path := filepath.Join("../../native/tests/fixtures", name)
	if *updateStatusContract {
		if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
		t.Errorf("%s is stale (%v). Regenerate it on Linux with: go test -p 2 ./internal/backend -run '^TestIntegrationContractGolden$' -update", path, err)
	}
}

// The instruction names the packaged command, which differs on macOS, so the golden is Linux's.
func TestIntegrationContractGolden(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the Linux shell's contract: the instruction text names the packaged command")
	}
	f := integrationTestFixture(t)
	t.Setenv("EXAMPLE_HARNESS_HOME", "")
	os.Unsetenv("EXAMPLE_HARNESS_HOME")
	registry := filepath.Join(f.home, ".config/agent-heavy/runners.json")
	integrationTestWrite(t, registry, []byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","homeVariable":"EXAMPLE_HARNESS_HOME"}]`))
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	// An instruction file others can write is refused, in Go's words, on its row.
	integrationTestWrite(t, f.claude, []byte("# mine\n"))
	if err := os.Chmod(f.claude, 0666); err != nil {
		t.Fatal(err)
	}
	integrationGolden(t, "agents-status-linux.json", f.home)

	// A registry Go cannot load keeps the built-in rows and adds its error row.
	integrationTestWrite(t, registry, []byte(`[{"id":"Bad Id","name":"Bad","instructionFile":"a.md"}]`))
	integrationGolden(t, "agents-status-registry-error-linux.json", f.home)
}

// On Linux the registry lives in the configuration directory the paths record holds, which XDG_CONFIG_HOME sets when setup
// writes it: Go names that file, and reads the harnesses listed in it, wherever it is.
func TestIntegrationRegistryFollowsTheConfigurationDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS has no paths record: its configuration directory is fixed")
	}
	f := integrationTestFixture(t)
	config := filepath.Join(f.home, "elsewhere with 'quote")
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", filepath.Join(f.home, ".local/state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(f.home, ".local/share"))
	t.Setenv("EXAMPLE_HARNESS_HOME", "")
	os.Unsetenv("EXAMPLE_HARNESS_HOME")
	if _, err := paths.EnsureRecord(); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(config, "agent-heavy", "runners.json")
	if got := IntegrationSnapshot()["registry"]; got != want || got == filepath.Join(f.home, ".config/agent-heavy/runners.json") {
		t.Fatalf("registry = %v, want %s", got, want)
	}
	integrationTestWrite(t, want, []byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","homeVariable":"EXAMPLE_HARNESS_HOME"}]`))
	if row := integrationTestRow(t, "gemini"); row["path"] != filepath.Join(f.home, ".gemini/GEMINI.md") || row["error"] != nil {
		t.Fatalf("a harness listed in the moved registry: %v", row)
	}
}
