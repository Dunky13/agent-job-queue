//go:build windows

package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The assist command on Windows: the app starts a program, never a script or a shell, so the harness is found by its .exe name, a file is a program because of
// its extension (Windows has no execute bit), and a shell or a script is refused for a person's own command.
func TestAssistCommandsWindows(t *testing.T) {
	f := windowsIntegrationSetup(t)
	// Nothing on PATH is the harness, whatever this machine has installed.
	t.Setenv("PATH", t.TempDir())
	bin := filepath.Join(f.home, ".local", "bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	claude, e := integrationLookup("claude")
	if e != nil {
		t.Fatal(e)
	}
	_, _, e = assistCommandOf(claude)
	if e == nil {
		t.Fatal("a harness that is not installed was found")
	}
	// The sentence says what is looked for on Windows, and names no Unix directory.
	if !strings.Contains(e.Error(), "claude.exe") || strings.Contains(e.Error(), "/usr/local/bin") {
		t.Fatalf("the message names the wrong thing to look for: %v", e)
	}
	// A file named for the harness without its extension, and a script shim, are not the program.
	for _, name := range []string{"claude", "claude.cmd", "claude.bat", "claude.ps1"} {
		if e = os.WriteFile(filepath.Join(bin, name), []byte("x"), 0o700); e != nil {
			t.Fatal(e)
		}
		if _, _, e = assistCommandOf(claude); e == nil {
			t.Fatalf("%s was taken for the harness", name)
		}
	}
	fake := filepath.Join(bin, "claude.exe")
	if e = os.WriteFile(fake, []byte("MZ"), 0o600); e != nil {
		t.Fatal(e)
	}
	command, preset, e := assistCommandOf(claude)
	if e != nil || !preset || command[0] != fake || !slices.Equal(command[1:], claude.assistPreset) {
		t.Fatalf("claude preset: %v %v %v", e, preset, command)
	}
	if i := slices.Index(command, "--tools"); i < 0 || command[i+1] != "" {
		t.Fatalf("the preset lost its empty --tools argument: %v", command)
	}

	// A person's own command is an absolute .exe that is not a shell or launcher, whatever case its name is in.
	harness := filepath.Join(f.home, "harness.exe")
	if e = os.WriteFile(harness, []byte("MZ"), 0o600); e != nil {
		t.Fatal(e)
	}
	for _, shell := range []string{`cmd.exe`, `CMD.EXE`, `powershell.exe`, `PowerShell.exe`, `pwsh.exe`, `wsl.exe`, `bash.exe`, `sh.exe`, `cmd`, `wscript.exe`, `CScript.exe`, `mshta.exe`, `rundll32.exe`, `conhost.exe`, `wt.exe`, `forfiles.exe`, `runas.exe`, `explorer.exe`, `sudo.exe`} {
		if validAssistCommand([]string{`C:\Windows\System32\` + shell}) == nil {
			t.Fatalf("%s was accepted as the harness", shell)
		}
	}
	for _, accepted := range []string{`harness.exe`, `claude.exe`, `Codex.EXE`, `shellcheck.exe`} {
		if e = validAssistCommand([]string{`C:\Tools\` + accepted, "--flag", "$(echo pwned)"}); e != nil {
			t.Fatalf("%s was refused: %v", accepted, e)
		}
	}
	entry, e := json.Marshal([]map[string]any{{"id": "gemini", "name": "Gemini CLI", "instructionFile": filepath.Join(".gemini", "GEMINI.md"), "assistCommand": []string{harness, "--prompt", "$(rm -rf ~); echo pwned"}}})
	if e != nil {
		t.Fatal(e)
	}
	windowsIntegrationWrite(t, filepath.Join(f.home, "AppData", "Local", "agent-heavy", "config", "runners.json"), entry)
	gemini, e := integrationLookup("gemini")
	if e != nil {
		t.Fatal(e)
	}
	command, preset, e = assistCommandOf(gemini)
	if e != nil || preset || command[0] != harness || command[2] != "$(rm -rf ~); echo pwned" {
		t.Fatalf("user command: %v %v %v", e, preset, command)
	}
	// A name Windows would resolve to a launcher by trailing dots or spaces is not a program either: the extension is checked on the name as written.
	for _, tricky := range []string{`C:\Windows\System32\cmd.exe.`, `C:\Windows\System32\cmd.exe `, `C:\Windows\System32\cmd.exe::$DATA`} {
		if assistExecutable(tricky) {
			t.Fatalf("%q was taken for a program", tricky)
		}
	}
	// A path that reaches cmd.exe through a symbolic link is found out by the check that follows links, for the person's own command (a short name is expanded the same way, and is not created here).
	link := filepath.Join(f.home, "innocent.exe")
	if e = os.Symlink(`C:\Windows\System32\cmd.exe`, link); e == nil {
		viaLink, e2 := json.Marshal([]map[string]any{{"id": "linked", "name": "Linked", "instructionFile": filepath.Join(".linked", "LINKED.md"), "assistCommand": []string{link}}})
		if e2 != nil {
			t.Fatal(e2)
		}
		windowsIntegrationWrite(t, filepath.Join(f.home, "AppData", "Local", "agent-heavy", "config", "runners.json"), viaLink)
		linked, e2 := integrationLookup("linked")
		if e2 != nil {
			t.Fatal(e2)
		}
		if _, _, e2 = assistCommandOf(linked); e2 == nil {
			t.Fatal("cmd.exe was taken for the harness through a symbolic link")
		}
	} else {
		t.Logf("the symbolic link case did not run: %v", e)
	}
	// A script is not a program, even where it exists.
	script := filepath.Join(f.home, "harness.cmd")
	if e = os.WriteFile(script, []byte("@echo off"), 0o600); e != nil {
		t.Fatal(e)
	}
	if assistExecutable(script) {
		t.Fatal("a .cmd file was taken for a program")
	}
	if !assistExecutable(harness) {
		t.Fatal("an .exe file was not taken for a program")
	}
}
