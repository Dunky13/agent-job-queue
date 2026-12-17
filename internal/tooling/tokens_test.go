package tooling

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTokens(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../design/tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTokensRejectUnknownKeys(t *testing.T) {
	source := readTokens(t)
	for name, mutated := range map[string]string{
		"top level":    strings.Replace(source, `"version": 1,`, `"version": 1, "extra": true,`, 1),
		"nested":       strings.Replace(source, `"panelWidth": 360,`, `"panelWidth": 360, "sidebar": 1,`, 1),
		"color name":   strings.Replace(source, `"link": {`, `"hyperlink": {`, 1),
		"bad hex":      strings.Replace(source, `"#006B21"`, `"green"`, 1),
		"unknown tone": strings.Replace(source, `"neutral": "secondaryText"`, `"neutral": "nothing"`, 1),
	} {
		if mutated == source {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if _, err := ParseTokens([]byte(mutated)); err == nil {
			t.Errorf("%s: accepted invalid tokens", name)
		}
	}
	if _, err := ParseTokens([]byte(source + "{}")); err == nil {
		t.Error("accepted trailing data")
	}
}

func TestTokensContrastGateRejectsLowContrast(t *testing.T) {
	source := readTokens(t)
	mutated := strings.Replace(source, `"light": "#8F4300"`, `"light": "#FFB34D"`, 1)
	_, err := ParseTokens([]byte(mutated))
	if err == nil || !strings.Contains(err.Error(), "light caution #FFB34D on #FFFFFF") {
		t.Fatalf("low-contrast text color passed the gate: %v", err)
	}
	mutated = strings.Replace(source, `"textOn": "#FFFFFF"`, `"textOn": "#CCCCCC"`, 1)
	if _, err = ParseTokens([]byte(mutated)); err == nil || !strings.Contains(err.Error(), "destructive textOn") {
		t.Fatalf("low-contrast fill passed the gate: %v", err)
	}
	if _, err = ParseTokens([]byte(source)); err != nil {
		t.Fatalf("committed tokens fail their own gate: %v", err)
	}
}

func TestTokensCheckMatchesCommittedFilesAndDetectsDrift(t *testing.T) {
	// The committed generated files are the golden output of design/tokens.json.
	if err := Tokens("../..", true); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "design", "tokens.json"), []byte(readTokens(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err == nil || !strings.Contains(err.Error(), "remote/static/tokens.css") {
		t.Fatalf("missing outputs were not reported: %v", err)
	}
	if err := Tokens(root, false); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err != nil {
		t.Fatalf("fresh output is stale: %v", err)
	}
	path := filepath.Join(root, "remote", "static", "tokens.css")
	if err := os.WriteFile(path, []byte("--red: #ff0000;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Tokens(root, true); err == nil || !strings.Contains(err.Error(), "remote/static/tokens.css") {
		t.Fatalf("hand edit was not reported: %v", err)
	}
}

func TestTokensGoldenOutputs(t *testing.T) {
	tokens, err := ParseTokens([]byte(readTokens(t)))
	if err != nil {
		t.Fatal(err)
	}
	files := tokens.tokenFiles()
	for path, want := range map[string]string{
		"remote/static/tokens.css":                 "    --red: #ffa29b;\n    --red-tint: #452a2a;",
		"native/Components/Tokens.generated.swift": "static let linkDark = color(0x8CC2FF)",
		"linux/data/tokens.css":                    "@define-color aq_caution_light #8F4300;",
		"windows/AgentQueue/Themes/Tokens.xaml":    `<Color x:Key="AqCriticalColor">#FFFFA29B</Color>`,
		"design/mark/attention.svg":                `d="M8 1.6 L14.6 5 L8 8.4 L1.4 5 Z M7.4 3.2 h1.2 v2.2 h-1.2 Z M7.4 6 h1.2 v1 h-1.2 Z" fill="currentColor" fill-rule="evenodd"`,
		"design/mark/draining.svg":                 `stroke-linecap="butt" stroke-linejoin="round" stroke-dasharray="1.5 1.5"`,
	} {
		if !strings.Contains(string(files[path]), want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	if len(files) != 4+len(tokenStates) {
		t.Errorf("generated %d files", len(files))
	}
	decoder := xml.NewDecoder(bytes.NewReader(files["windows/AgentQueue/Themes/Tokens.xaml"]))
	for {
		if _, err := decoder.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("XAML is not well formed: %v", err)
		}
	}
}
