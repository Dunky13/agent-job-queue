//go:build unix

package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func TestAssistCommands(t *testing.T) {
	f := integrationTestFixture(t)
	bin := filepath.Join(f.home, ".local/bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	fake := filepath.Join(bin, "claude")
	if e := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	claude, _ := integrationLookup("claude")
	command, preset, e := assistCommandOf(claude)
	if e != nil || !preset || command[0] != fake || !slices.Equal(command[1:], claude.assistPreset) || !slices.Contains(command, "--tools") || command[slices.Index(command, "--tools")+1] != "" {
		t.Fatalf("claude preset: %v %v %v", e, preset, command)
	}
	if !slices.Contains(command, "--safe-mode") {
		t.Fatalf("claude preset loads customizations: %v", command)
	}
	codex, _ := integrationLookup("codex")
	for _, feature := range []string{"shell_tool", "unified_exec", "code_mode_host", "view_image", "image_generation", "apps", "plugins", "multi_agent", "memories", "hooks", "skill_search", "tool_suggest", "remote_plugin", "in_app_local_automation", "workspace_dependencies", "browser_use_external"} {
		if i := slices.Index(codex.assistPreset, feature); i < 1 || codex.assistPreset[i-1] != "--disable" {
			t.Fatalf("codex preset leaves %s on: %v", feature, codex.assistPreset)
		}
	}
	if !slices.Contains(codex.assistPreset, "read-only") || codex.assistPreset[len(codex.assistPreset)-1] != "-" {
		t.Fatalf("codex preset: %v", codex.assistPreset)
	}
	// A user command is argv: shell syntax in an argument stays a literal argument.
	harness := filepath.Join(f.home, "harness")
	if e := os.WriteFile(harness, []byte("#!/bin/sh\nexit 0\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	entry := `[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","assistCommand":["` + harness + `","--prompt","$(rm -rf ~); echo pwned"]}]`
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(entry))
	gemini, e := integrationLookup("gemini")
	if e != nil {
		t.Fatal(e)
	}
	if command, preset, e = assistCommandOf(gemini); e != nil || preset || !slices.Equal(command, []string{harness, "--prompt", "$(rm -rf ~); echo pwned"}) {
		t.Fatalf("user command: %v %v %v", e, preset, command)
	}
	if e = setTestMode(harness, 0o600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = assistCommandOf(gemini); e == nil {
		t.Fatal("a non-executable assist command was accepted")
	}
	// A symlink to a shell is still a shell.
	disguised := filepath.Join(f.home, "my-harness")
	if e = os.Symlink("/bin/bash", disguised); e != nil {
		t.Fatal(e)
	}
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(`[{"id":"gemini","name":"Gemini CLI","instructionFile":".gemini/GEMINI.md","assistCommand":["`+disguised+`","-c","x"]}]`))
	if gemini, e = integrationLookup("gemini"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = assistCommandOf(gemini); e == nil || !strings.Contains(e.Error(), "shell") {
		t.Fatalf("a symlinked shell was accepted: %v", e)
	}
}

func TestAssistAndSystemReadTheQueue(t *testing.T) {
	f := integrationTestFixture(t)
	g := testGate(t)
	fakeQueue(t, g, testSnapshot(Object{"3": Object{"status": Object{"Queued": Object{}}, "priority": 0, "path": g.State}}))
	var out bytes.Buffer
	if e := SystemMain(g, []string{"--json"}, &out); e != nil {
		t.Fatal(e)
	}
	decoder := json.NewDecoder(&out)
	decoder.DisallowUnknownFields()
	var system wire.System
	if e := decoder.Decode(&system); e != nil || system.Queue.Waiting != 1 || system.Settings.HeadroomMemory == 0 || system.Advice.Action == "" {
		t.Fatalf("system: %v %+v", e, system)
	}
	if e := SystemMain(g, nil, &out); e == nil {
		t.Fatal("system without --json was accepted")
	}
	out.Reset()
	if e := AssistMain(g, []string{"report", "--json"}, &out); e != nil || !strings.Contains(out.String(), `"version":1`) {
		t.Fatalf("report: %v %s", e, out.String())
	}
	out.Reset()
	if e := AssistMain(g, []string{"report"}, &out); e != nil || !strings.HasPrefix(out.String(), "Machine: ") {
		t.Fatalf("text report: %v %s", e, out.String())
	}
	// Prepare offers only runners whose harness exists, and refuses a runner without one.
	bin := filepath.Join(f.home, ".local/bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	prepared, e := assistPrepare(g, "claude", true)
	if e != nil || prepared.Runner != "claude" || !prepared.Preset || !strings.Contains(prepared.Prompt, `"names": true`) || prepared.Command[0] != filepath.Join(bin, "claude") {
		t.Fatalf("prepare: %v %+v", e, prepared)
	}
	integrationTestWrite(t, filepath.Join(f.home, ".config/agent-heavy/runners.json"), []byte(`[{"id":"plain","name":"Plain","instructionFile":".plain/PLAIN.md"}]`))
	if _, e = assistPrepare(g, "plain", false); e == nil || !strings.Contains(e.Error(), "no assistCommand") {
		t.Fatalf("a runner without a command: %v", e)
	}
}
