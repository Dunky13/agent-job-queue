package tooling

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Segoe Fluent Icons is a Windows 11 font; Windows 10 22H2, which the app supports, draws empty boxes for it. Icons take WinUI's
// SymbolThemeFontFamily (`Ui.Symbols`), which falls back to Segoe MDL2 Assets, and every code point is one both fonts have.
// symbolCodePoints is that list, checked against Microsoft's Segoe MDL2 Assets table; a new glyph is added here once it is.
var symbolCodePoints = map[string]string{
	"E710": "Add", "E711": "Cancel", "E713": "Setting", "E72C": "Refresh", "E72E": "Lock", "E73E": "CheckMark", "E74A": "Up", "E756": "CommandPrompt",
	"E768": "Play", "E769": "Pause", "E76B": "ChevronLeft", "E76C": "ChevronRight", "E783": "Error", "E7BA": "Warning", "E7F4": "TVMonitor", "E838": "FolderOpen",
	"E896": "Download", "E8A5": "Document", "E8A7": "OpenInNewWindow", "E8C8": "Copy", "E8EA": "CellPhone", "E8FD": "BulletedList", "E916": "Stopwatch",
	"E930": "Completed", "E946": "Info", "E9D9": "Diagnostic", "E9E9": "Equalizer",
}

func TestWindowsIconsNeedNoWindows11Font(t *testing.T) {
	font := regexp.MustCompile(`FontFamily\s*(=|\()\s*(new\s+(Microsoft\.UI\.Xaml\.Media\.)?FontFamily\()?\s*"Segoe (Fluent Icons|MDL2 Assets)`)
	glyph := regexp.MustCompile(`\\u([eE][0-9A-Fa-f]{3})|&#x([eE][0-9A-Fa-f]{3});`)
	checked := 0
	err := filepath.WalkDir("../../windows", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == "obj" || entry.Name() == "bin") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !(strings.HasSuffix(path, ".cs") || strings.HasSuffix(path, ".xaml")) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		text := string(data)
		if font.MatchString(text) {
			t.Errorf("%s names an icon font itself; use Ui.Symbols (the system's SymbolThemeFontFamily)", path)
		}
		for _, found := range glyph.FindAllStringSubmatch(text, -1) {
			code := strings.ToUpper(found[1] + found[2])
			if _, known := symbolCodePoints[code]; !known {
				t.Errorf("%s uses U+%s, which is not a checked Segoe MDL2 Assets glyph (add it to symbolCodePoints once it is)", path, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Fatalf("only %d Windows sources were checked", checked)
	}
}
