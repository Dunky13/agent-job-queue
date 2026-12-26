//go:build windows

package backend

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
)

type windowsIntegrationFixture struct{ root, home, codex, claude string }

// windowsIntegrationSetup is a temporary profile the Windows integration reads in place of the real one: the home and
// the configuration directory come from the test overrides, and the agents' own variables name its two directories.
func windowsIntegrationSetup(t *testing.T) windowsIntegrationFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home with 'quote")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HEAVY_TEST_HOME", home)
	t.Setenv("AGENT_HEAVY_TEST_CONFIG", filepath.Join(home, "AppData", "Local", "agent-heavy", "config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("EXAMPLE_HARNESS_HOME", "")
	os.Unsetenv("EXAMPLE_HARNESS_HOME")
	return windowsIntegrationFixture{root, home, filepath.Join(home, ".codex", "AGENTS.md"), filepath.Join(home, ".claude", "CLAUDE.md")}
}

func windowsIntegrationWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func windowsIntegrationRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func windowsIntegrationRow(t *testing.T, id string) Object {
	t.Helper()
	for _, row := range IntegrationSnapshot()["runners"].([]Object) {
		if row["id"] == id {
			return row
		}
	}
	t.Fatalf("no row for %s", id)
	return nil
}

// windowsIntegrationRefused fails unless the row and an install both say message, and reports nothing changed.
func windowsIntegrationRefused(t *testing.T, runner, message string) {
	t.Helper()
	if row := windowsIntegrationRow(t, runner); row["configured"] != false || row["error"] != message {
		t.Fatalf("status row: %v, want the refusal %q", row, message)
	}
	if err := IntegrationChange(runner, "install"); err == nil || err.Error() != message {
		t.Fatalf("install = %v, want the refusal %q", err, message)
	}
}

func windowsIntegrationEntries(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestWindowsIntegrationInstallAndRemoveRoundTrip(t *testing.T) {
	bom := []byte{0xEF, 0xBB, 0xBF}
	for _, test := range []struct {
		name    string
		content []byte // nil is a missing file, and so a missing directory
	}{
		{"missing", nil},
		{"lf", []byte("# mine\n")},
		{"crlf", []byte("# mine\r\nsecond line\r\n")},
		{"bom and no final newline", append(append([]byte{}, bom...), "# mine\r\nlast line"...)},
		{"empty", []byte{}},
	} {
		for _, runner := range []string{"claude", "codex"} {
			t.Run(runner+"/"+test.name, func(t *testing.T) {
				f := windowsIntegrationSetup(t)
				path := map[string]string{"claude": f.claude, "codex": f.codex}[runner]
				if test.content != nil {
					windowsIntegrationWrite(t, path, test.content)
				}
				if row := windowsIntegrationRow(t, runner); row["path"] != path || row["configured"] != false || row["error"] != nil {
					t.Fatalf("before: %v", row)
				}
				if err := IntegrationChange(runner, "install"); err != nil {
					t.Fatal(err)
				}
				if row := windowsIntegrationRow(t, runner); row["configured"] != true || row["error"] != nil {
					t.Fatalf("after install: %v", row)
				}
				installed := windowsIntegrationRead(t, path)
				if !bytes.HasPrefix(installed, test.content) || !bytes.Contains(installed, []byte(integrationPrefix+"begin")) {
					t.Fatalf("install did not keep the existing bytes first: %q", installed)
				}
				// The section is LF text even in a CRLF file, and no byte order mark is added.
				if bytes.IndexByte(installed[len(test.content):], '\r') >= 0 || bytes.Count(installed, bom) != bytes.Count(test.content, bom) {
					t.Fatalf("the section is not plain LF text without a new byte order mark: %q", installed)
				}
				backups, _ := filepath.Glob(filepath.Join(filepath.Dir(path), filepath.Base(path)+".agent-job-queue-backup-*"))
				if want := map[bool]int{true: 1, false: 0}[test.content != nil]; len(backups) != want {
					t.Fatalf("backups = %v, want %d", backups, want)
				}
				for _, backup := range backups {
					if !bytes.Equal(windowsIntegrationRead(t, backup), test.content) {
						t.Fatal("the backup is not the original file")
					}
				}
				if err := IntegrationChange(runner, "install"); err != nil || !bytes.Equal(windowsIntegrationRead(t, path), installed) {
					t.Fatalf("a second install changed the file (%v)", err)
				}
				if err := IntegrationChange(runner, "remove"); err != nil {
					t.Fatal(err)
				}
				if got := windowsIntegrationRead(t, path); !bytes.Equal(got, test.content) {
					t.Fatalf("remove did not restore the bytes: %q, want %q", got, test.content)
				}
				if row := windowsIntegrationRow(t, runner); row["configured"] != false || row["error"] != nil {
					t.Fatalf("after remove: %v", row)
				}
				if temporaries, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.tmp")); len(temporaries) != 0 {
					t.Fatalf("temporary files left: %v", temporaries)
				}
			})
		}
	}
}

func TestWindowsIntegrationCodexOverrideTakesPrecedence(t *testing.T) {
	f := windowsIntegrationSetup(t)
	windowsIntegrationWrite(t, f.codex, []byte("base\n"))
	override := filepath.Join(filepath.Dir(f.codex), "AGENTS.override.md")
	windowsIntegrationWrite(t, override, []byte("higher priority\n"))
	if row := windowsIntegrationRow(t, "codex"); row["path"] != override {
		t.Fatalf("path = %v, want the override %s", row["path"], override)
	}
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	if got := windowsIntegrationRead(t, f.codex); string(got) != "base\n" {
		t.Fatalf("AGENTS.md changed: %q", got)
	}
	if !bytes.Contains(windowsIntegrationRead(t, override), []byte(integrationPrefix+"begin")) {
		t.Fatal("the override did not take the section")
	}
}

func TestWindowsIntegrationPreservesTheFileAccess(t *testing.T) {
	f := windowsIntegrationSetup(t)
	windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
	// A file readable by others on purpose: a plain replacement would make it owner-only.
	if err := wintest.SetMode(f.claude, 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := lstat(f.claude)
	if err != nil {
		t.Fatal(err)
	}
	if err := IntegrationChange("claude", "install"); err != nil {
		t.Fatal(err)
	}
	after, err := lstat(f.claude)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode() != after.Mode() || !ownedByCurrentUser(after) || before.Mode().Perm() == 0o600 {
		t.Fatalf("access %v, owned %v after; was %v", after.Mode(), ownedByCurrentUser(after), before.Mode())
	}
	if sameFile(before, after) {
		t.Fatal("the file was rewritten in place, not replaced")
	}
}

func TestWindowsIntegrationRefusesLinksAndOtherObjects(t *testing.T) {
	junction := func(t *testing.T, link, target string) {
		t.Helper()
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v: %s", err, output)
		}
	}
	symlink := func(t *testing.T, link, target string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("this account cannot create symbolic links: %v", err)
		}
	}
	elsewhere := func(t *testing.T, f windowsIntegrationFixture) (directory, file string) {
		directory = filepath.Join(f.root, "elsewhere")
		file = filepath.Join(directory, "CLAUDE.md")
		windowsIntegrationWrite(t, file, []byte("# elsewhere\n"))
		return directory, file
	}
	for _, kind := range []string{"junction parent", "symlink parent", "symlink file", "junction file name", "hard link", "directory", "junction grandparent"} {
		t.Run(kind, func(t *testing.T) {
			f := windowsIntegrationSetup(t)
			directory, file := elsewhere(t, f)
			message := integrationReparseMessage
			switch kind {
			case "junction parent":
				junction(t, filepath.Join(f.home, ".claude"), directory)
			case "symlink parent":
				symlink(t, filepath.Join(f.home, ".claude"), directory)
			case "symlink file":
				windowsIntegrationWrite(t, filepath.Join(f.home, ".claude", "keep.txt"), nil)
				symlink(t, f.claude, file)
			case "junction file name":
				if err := os.MkdirAll(filepath.Dir(f.claude), 0o700); err != nil {
					t.Fatal(err)
				}
				junction(t, f.claude, directory)
			case "hard link":
				windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
				if err := os.Link(f.claude, filepath.Join(f.home, ".claude", "second")); err != nil {
					t.Fatal(err)
				}
				message = "Instructions must be a regular, single-link file owned by you"
			case "directory":
				if err := os.MkdirAll(f.claude, 0o700); err != nil {
					t.Fatal(err)
				}
				message = "Instructions must be a regular, single-link file owned by you"
			case "junction grandparent":
				junction(t, filepath.Join(f.home, "link"), directory)
				t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(f.home, "link", "inner"))
			}
			if kind == "junction grandparent" {
				if err := os.Mkdir(filepath.Join(directory, "inner"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			before := windowsIntegrationEntries(t, directory)
			windowsIntegrationRefused(t, "claude", message)
			if after := windowsIntegrationEntries(t, directory); strings.Join(before, ",") != strings.Join(after, ",") {
				t.Fatalf("the link target changed: %v, was %v", after, before)
			}
			if got := windowsIntegrationRead(t, file); string(got) != "# elsewhere\n" {
				t.Fatalf("the link target was written: %q", got)
			}
		})
	}
}

func TestWindowsIntegrationRefusesAccessOthersHold(t *testing.T) {
	t.Run("file others can write", func(t *testing.T) {
		f := windowsIntegrationSetup(t)
		windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
		if err := wintest.SetMode(f.claude, 0o666); err != nil {
			t.Fatal(err)
		}
		windowsIntegrationRefused(t, "claude", "Instructions must not be group/world-writable")
		if got := windowsIntegrationRead(t, f.claude); string(got) != "# mine\n" {
			t.Fatalf("the file was written: %q", got)
		}
	})
	t.Run("directory others can write", func(t *testing.T) {
		f := windowsIntegrationSetup(t)
		windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
		if err := wintest.SetMode(filepath.Dir(f.claude), 0o777); err != nil {
			t.Fatal(err)
		}
		windowsIntegrationRefused(t, "claude", "Instructions directory must be owned by you and not group/world-writable")
		if names := windowsIntegrationEntries(t, filepath.Dir(f.claude)); len(names) != 1 {
			t.Fatalf("the directory changed: %v", names)
		}
	})
	t.Run("ancestor others can write", func(t *testing.T) {
		f := windowsIntegrationSetup(t)
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(f.home, "outer", "inner"))
		windowsIntegrationWrite(t, filepath.Join(f.home, "outer", "inner", "CLAUDE.md"), []byte("# mine\n"))
		if err := wintest.SetMode(filepath.Join(f.home, "outer"), 0o777); err != nil {
			t.Fatal(err)
		}
		windowsIntegrationRefused(t, "claude", "Instructions have a group/world-writable parent")
	})
	t.Run("lock others can write", func(t *testing.T) {
		f := windowsIntegrationSetup(t)
		windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
		lock := filepath.Join(filepath.Dir(f.claude), ".agent-job-queue.lock")
		windowsIntegrationWrite(t, lock, nil)
		if err := wintest.SetMode(lock, 0o666); err != nil {
			t.Fatal(err)
		}
		if err := IntegrationChange("claude", "install"); err == nil || err.Error() != "Unsafe agent integration lock" {
			t.Fatalf("install = %v", err)
		}
		if got := windowsIntegrationRead(t, f.claude); string(got) != "# mine\n" {
			t.Fatalf("the file was written: %q", got)
		}
	})
}

func TestWindowsIntegrationLockIsExclusive(t *testing.T) {
	f := windowsIntegrationSetup(t)
	windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
	held, err := winsec.Open(filepath.Join(filepath.Dir(f.claude), ".agent-job-queue.lock"), windows.GENERIC_READ|windows.GENERIC_WRITE, true)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	unlock, busy, err := winsec.TryLock(held)
	if err != nil || busy {
		t.Fatalf("lock: %v busy %v", err, busy)
	}
	if err := IntegrationChange("claude", "install"); err == nil || !strings.Contains(err.Error(), "Another agent integration update is running") {
		t.Fatalf("install while locked = %v", err)
	}
	if got := windowsIntegrationRead(t, f.claude); string(got) != "# mine\n" {
		t.Fatalf("the file was written while locked: %q", got)
	}
	unlock()
	if err := IntegrationChange("claude", "install"); err != nil {
		t.Fatal(err)
	}
}

// The file changes after it was read and before the replacement: a human edit in place, the same bytes in another
// file (only the file index differs), a higher-priority file for Codex, or a backup that cannot be written.
func TestWindowsIntegrationDetectsChangesBetweenReadAndWrite(t *testing.T) {
	for _, kind := range []string{"edited", "swapped", "override", "backup failure"} {
		t.Run(kind, func(t *testing.T) {
			f := windowsIntegrationSetup(t)
			runner, path := "claude", f.claude
			if kind == "override" {
				runner, path = "codex", f.codex
			}
			windowsIntegrationWrite(t, path, []byte("Original"))
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			hooks := integrationHooks{write: func(parent *integrationDirectory, name string, data []byte) error {
				if kind == "backup failure" {
					return errors.New("backup unavailable")
				}
				if err := integrationPrivateWrite(parent, name, data); err != nil || !strings.HasSuffix(name, ".tmp") {
					return err
				}
				switch kind {
				case "edited":
					windowsIntegrationWrite(t, path, []byte("Concurrent human edit"))
				case "swapped":
					other := filepath.Join(filepath.Dir(path), "swapped.src")
					windowsIntegrationWrite(t, other, []byte("Original"))
					if err := os.Chtimes(other, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
					if err := winsec.Replace(other, path); err != nil {
						t.Fatal(err)
					}
				case "override":
					windowsIntegrationWrite(t, filepath.Join(filepath.Dir(path), "AGENTS.override.md"), []byte("New higher-priority rules"))
				}
				return nil
			}}
			if err := integrationChange(runner, "install", hooks); err == nil {
				t.Fatal("a concurrent change was overwritten")
			}
			want := map[string]string{"edited": "Concurrent human edit"}[kind]
			if want == "" {
				want = "Original"
			}
			if got := windowsIntegrationRead(t, path); string(got) != want {
				t.Fatalf("the file holds %q, want %q", got, want)
			}
			if temporaries, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.tmp")); len(temporaries) != 0 {
				t.Fatalf("temporary files left: %v", temporaries)
			}
		})
	}
}

// The directories of the path stay put while the operation holds them: that is what replaces the Unix descriptors.
func TestWindowsIntegrationPinsTheDirectories(t *testing.T) {
	f := windowsIntegrationSetup(t)
	windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
	parent, err := integrationParent(f.claude, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Dir(f.claude), filepath.Join(f.home, "moved")); err == nil {
		t.Fatal("the pinned directory was renamed")
	}
	if err := os.Rename(f.home, f.home+"-moved"); err == nil {
		t.Fatal("an ancestor of the pinned directory was renamed")
	}
	if err := parent.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Dir(f.claude), filepath.Join(f.home, "moved")); err != nil {
		t.Fatalf("the directory stays pinned after Close: %v", err)
	}
}

// The profile is the known folder, never HOME or USERPROFILE, which another process can point anywhere.
func TestWindowsIntegrationIgnoresHomeVariables(t *testing.T) {
	f := windowsIntegrationSetup(t)
	decoy := filepath.Join(f.root, "decoy")
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", decoy)
	t.Setenv("USERPROFILE", decoy)
	os.Unsetenv("CODEX_HOME")
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	if row := windowsIntegrationRow(t, "claude"); row["path"] != f.claude {
		t.Fatalf("path = %v, want %s", row["path"], f.claude)
	}
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	if names := windowsIntegrationEntries(t, decoy); len(names) != 0 {
		t.Fatalf("the decoy profile was written: %v", names)
	}
	windowsIntegrationRead(t, f.codex)
}

func TestWindowsIntegrationAgentDirectoryOutsideTheProfile(t *testing.T) {
	f := windowsIntegrationSetup(t)
	elsewhere := filepath.Join(f.root, "agents", "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", elsewhere)
	windowsIntegrationWrite(t, filepath.Join(elsewhere, "CLAUDE.md"), []byte("# mine\r\n"))
	if err := IntegrationChange("claude", "install"); err != nil {
		t.Fatal(err)
	}
	if row := windowsIntegrationRow(t, "claude"); row["configured"] != true || row["path"] != filepath.Join(elsewhere, "CLAUDE.md") {
		t.Fatalf("row: %v", row)
	}
	if err := IntegrationChange("claude", "remove"); err != nil {
		t.Fatal(err)
	}
	if got := windowsIntegrationRead(t, filepath.Join(elsewhere, "CLAUDE.md")); string(got) != "# mine\r\n" {
		t.Fatalf("remove: %q", got)
	}
}

func TestWindowsIntegrationRefusesPathsItCannotVerify(t *testing.T) {
	f := windowsIntegrationSetup(t)
	for name, directory := range map[string]string{
		"network path":    `\\localhost\c$\agents`,
		"extended path":   `\\?\` + filepath.Join(f.home, "agents"),
		"relative":        `agents`,
		"drive relative":  `C:agents`,
		"parent segment":  filepath.Join(f.home, "agents") + `\..\other`,
		"slash parent":    strings.ReplaceAll(filepath.Join(f.home, "agents"), `\`, `/`) + `/../other`,
		"stream":          filepath.Join(f.home, "agents:stream"),
		"device name":     filepath.Join(f.home, "NUL"),
		"trailing dot":    filepath.Join(f.home, "agents."),
		"wildcard":        filepath.Join(f.home, "agent*"),
		"empty directory": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", directory)
			if row := windowsIntegrationRow(t, "claude"); row["error"] == nil || row["configured"] != false {
				t.Fatalf("row: %v", row)
			}
			if err := IntegrationChange("claude", "install"); err == nil {
				t.Fatal("install accepted the path")
			}
			if names := windowsIntegrationEntries(t, f.home); len(names) != 0 {
				t.Fatalf("something was created: %v", names)
			}
		})
	}
}

func TestWindowsIntegrationRefusesWhatIsNotUTF8Text(t *testing.T) {
	for name, data := range map[string][]byte{
		"UTF-16 little endian": {0xFF, 0xFE, '#', 0, ' ', 0, 'x', 0},
		"UTF-16 big endian":    {0xFE, 0xFF, 0, '#', 0, ' ', 0, 'x'},
		"a NUL byte":           []byte("# mine\x00\n"),
	} {
		t.Run(name, func(t *testing.T) {
			f := windowsIntegrationSetup(t)
			windowsIntegrationWrite(t, f.claude, data)
			windowsIntegrationRefused(t, "claude", integrationNotTextMessage)
			if got := windowsIntegrationRead(t, f.claude); !bytes.Equal(got, data) {
				t.Fatalf("the file was written: %q", got)
			}
		})
	}
}

func TestWindowsIntegrationRegistry(t *testing.T) {
	f := windowsIntegrationSetup(t)
	registry := filepath.Join(f.home, "AppData", "Local", "agent-heavy", "config", "runners.json")
	if got := IntegrationSnapshot()["registry"]; got != registry {
		t.Fatalf("registry = %v, want %s", got, registry)
	}
	entry := `[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini\\GEMINI.md","homeVariable":"EXAMPLE_HARNESS_HOME"}]`
	// A UTF-8 byte order mark, which PowerShell and Notepad write, is not part of the JSON.
	windowsIntegrationWrite(t, registry, append([]byte{0xEF, 0xBB, 0xBF}, entry...))
	gemini := filepath.Join(f.home, ".gemini", "GEMINI.md")
	if row := windowsIntegrationRow(t, "gemini"); row["path"] != gemini || row["error"] != nil {
		t.Fatalf("row: %v", row)
	}
	if err := IntegrationChange("gemini", "install"); err != nil {
		t.Fatal(err)
	}
	if err := IntegrationChange("gemini", "remove"); err != nil {
		t.Fatal(err)
	}
	if got := windowsIntegrationRead(t, gemini); len(got) != 0 {
		t.Fatalf("remove left %q", got)
	}
	// UTF-16, the PowerShell 5 redirection default, is named as such.
	windowsIntegrationWrite(t, registry, []byte{0xFF, 0xFE, '[', 0, ']', 0})
	rows := IntegrationSnapshot()["runners"].([]Object)
	if message, _ := rows[len(rows)-1]["error"].(string); !strings.Contains(message, "runners.json must be UTF-8 text") {
		t.Fatalf("UTF-16 registry: %q", message)
	}
	// A link in the registry's directory path is told in the registry's words.
	if err := os.RemoveAll(filepath.Join(f.home, "AppData")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.root, "otherAppData")
	windowsIntegrationWrite(t, filepath.Join(other, "Local", "agent-heavy", "config", "runners.json"), []byte("[]"))
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(f.home, "AppData"), other).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, output)
	}
	rows = IntegrationSnapshot()["runners"].([]Object)
	if message, _ := rows[len(rows)-1]["error"].(string); !strings.Contains(message, "runners.json cannot be read") || strings.Contains(message, "Instructions") {
		t.Fatalf("linked registry directory: %q", message)
	}
}

// The checks take plain values, so the cases a test account cannot create, such as a file another account owns, run too.
func TestWindowsIntegrationChecks(t *testing.T) {
	file := integrationIdentity{regular: true, owned: true, links: 1, size: 10}
	for name, test := range map[string]struct {
		change  func(*integrationIdentity)
		message string
	}{
		"fine":           {func(*integrationIdentity) {}, ""},
		"another owner":  {func(i *integrationIdentity) { i.owned = false }, "Instructions must be a regular, single-link file owned by you"},
		"two links":      {func(i *integrationIdentity) { i.links = 2 }, "Instructions must be a regular, single-link file owned by you"},
		"not regular":    {func(i *integrationIdentity) { i.regular = false }, "Instructions must be a regular, single-link file owned by you"},
		"others write":   {func(i *integrationIdentity) { i.writable = true }, "Instructions must not be group/world-writable"},
		"too large":      {func(i *integrationIdentity) { i.size = integrationMaxBytes + 1 }, "Instructions exceed the 1 MiB safety limit"},
		"exactly at max": {func(i *integrationIdentity) { i.size = integrationMaxBytes }, ""},
	} {
		changed := file
		test.change(&changed)
		if err := integrationFileSafe(changed); (err == nil) != (test.message == "") || (err != nil && err.Error() != test.message) {
			t.Errorf("file, %s: %v, want %q", name, err, test.message)
		}
	}
	const notOwned = "Instructions have a non-owned or non-directory parent"
	const final = "Instructions directory must be owned by you and not group/world-writable"
	directory := integrationIdentity{directory: true, owned: true}
	for name, test := range map[string]struct {
		change       func(*integrationIdentity)
		strict, last bool
		message      string
	}{
		"above the anchor, anyone's": {func(i *integrationIdentity) { i.owned, i.writable = false, true }, false, false, ""},
		"above the anchor, a file":   {func(i *integrationIdentity) { i.directory = false }, false, false, notOwned},
		"below, yours":               {func(*integrationIdentity) {}, true, false, ""},
		"below, another owner":       {func(i *integrationIdentity) { i.owned = false }, true, false, notOwned},
		"below, others write":        {func(i *integrationIdentity) { i.writable = true }, true, false, "Instructions have a group/world-writable parent"},
		"final, yours":               {func(*integrationIdentity) {}, true, true, ""},
		"final, another owner":       {func(i *integrationIdentity) { i.owned = false }, true, true, final},
		"final, others write":        {func(i *integrationIdentity) { i.writable = true }, true, true, final},
		"final, above the anchor":    {func(*integrationIdentity) {}, false, true, final},
		"final, not a directory":     {func(i *integrationIdentity) { i.directory = false }, true, true, notOwned},
	} {
		changed := directory
		test.change(&changed)
		if err := integrationDirectorySafe(changed, test.strict, test.last); (err == nil) != (test.message == "") || (err != nil && err.Error() != test.message) {
			t.Errorf("directory, %s: %v, want %q", name, err, test.message)
		}
	}
	for name, safe := range map[string]bool{"CLAUDE.md": true, ".claude": true, "home with 'quote": true, "a.b.c": true, "console": true,
		"CON": false, "con.txt": false, "Nul": false, "COM1": false, "lpt9.md": false, "a:b": false, "a*": false, "a?": false, `a"b`: false,
		"a<b": false, "a|b": false, "x.": false, "x ": false, "": false, "a\tb": false} {
		if integrationNameSafe(name) != safe {
			t.Errorf("name %q: safe = %v, want %v", name, !safe, safe)
		}
	}
	for path, ok := range map[string]bool{`C:\Users\x\.claude\CLAUDE.md`: true, `c:\a.md`: true, `C:\a\..\b.md`: false, `\\host\share\a.md`: false,
		`\\?\C:\a.md`: false, `C:a.md`: false, `\a.md`: false, `C:\a:b\c.md`: false, `C:\a\NUL\c.md`: false} {
		if _, _, err := integrationPathParts(path); (err == nil) != ok {
			t.Errorf("path %s: %v, want ok = %v", path, err, ok)
		}
	}
	if err := integrationText([]byte("# plain\r\n\xEF\xBB\xBFmid")); err != nil {
		t.Fatal(err)
	}
}

// The status the Windows shell reads strictly. The paths in it are those of a fixed account, never the machine's.
func TestWindowsIntegrationContractGolden(t *testing.T) {
	f := windowsIntegrationSetup(t)
	registry := filepath.Join(f.home, "AppData", "Local", "agent-heavy", "config", "runners.json")
	windowsIntegrationWrite(t, registry, []byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini\\GEMINI.md","homeVariable":"EXAMPLE_HARNESS_HOME"}]`))
	if err := IntegrationChange("codex", "install"); err != nil {
		t.Fatal(err)
	}
	// An instruction file others can write is refused, in Go's words, on its row.
	windowsIntegrationWrite(t, f.claude, []byte("# mine\n"))
	if err := wintest.SetMode(f.claude, 0o666); err != nil {
		t.Fatal(err)
	}
	integrationGolden(t, "agents-status-windows.json", f.home, `C:\Users\queue-account`, "Regenerate it on Windows with")

	// A registry Go cannot load keeps the built-in rows and adds its error row.
	windowsIntegrationWrite(t, registry, []byte(`[{"id":"Bad Id","name":"Bad","instructionFile":"a.md"}]`))
	integrationGolden(t, "agents-status-registry-error-windows.json", f.home, `C:\Users\queue-account`, "Regenerate it on Windows with")
}
