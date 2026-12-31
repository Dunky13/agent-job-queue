package tooling

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// stripInterpolations replaces each `\(...)` of Swift source, with its nested parentheses, by `{}`, as the copy writes it.
func stripInterpolations(source string) string {
	var out strings.Builder
	for i := 0; i < len(source); {
		if !strings.HasPrefix(source[i:], `\(`) {
			out.WriteByte(source[i])
			i++
			continue
		}
		depth, j := 1, i+2
		for ; j < len(source) && depth > 0; j++ {
			switch source[j] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}
		out.WriteString("{}")
		i = j
	}
	return out.String()
}

// Every Queue and System string in ui-copy.json is a literal in the Mac's source, so the file is the Mac's words and the
// other ports, which read it, cannot drift from them. `\(...)` interpolations in Swift stand for `{}` in the copy.
func TestQueueCopyIsTheMacsWords(t *testing.T) {
	raw, err := os.ReadFile("../../native/tests/fixtures/ui-copy.json")
	if err != nil {
		t.Fatal(err)
	}
	var copy map[string]json.RawMessage
	if err := json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"queueRows", "systemPage", "queueControls", "schedulingPage", "loginPage", "commands", "agentsPage", "aboutPage", "phonePage", "permissionsPage", "backgroundNotifications", "learningPage"} {
		if len(copy[key]) == 0 {
			t.Fatalf("ui-copy.json has no %s", key)
		}
	}
	var source strings.Builder
	err = filepath.WalkDir("../../native", func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".swift") || strings.Contains(path, "/tests/") {
			return err
		}
		data, readErr := os.ReadFile(path)
		source.Write(data)
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	// A literal inside an interpolation (" · collecting rates") is found in the source as it is, the rest after the strip.
	rawSwift, swift := source.String(), stripInterpolations(source.String())
	var strs []string
	var walk func(value any)
	walk = func(value any) {
		switch v := value.(type) {
		case string:
			strs = append(strs, v)
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	counts := map[string]int{}
	for _, key := range []string{"queueRows", "systemPage", "queueControls", "schedulingPage", "loginPage", "commands", "agentsPage", "aboutPage", "phonePage", "permissionsPage", "backgroundNotifications", "learningPage"} {
		before := len(strs)
		var tree any
		if err := json.Unmarshal(copy[key], &tree); err != nil {
			t.Fatal(err)
		}
		walk(tree)
		counts[key] = len(strs) - before
	}
	// Command names and the empty second halves of a section are not Mac copy.
	skip := map[string]bool{"": true, "next": true, "start": true, "cancel": true, "pause-job": true, "resume-job": true}
	for _, text := range strs {
		if skip[text] {
			continue
		}
		// A literal that opens with the text and ends there or at an escape ("[Showing the latest 64 KB]\n\n" is one).
		literal := regexp.MustCompile(`"` + regexp.QuoteMeta(text) + `(["\\]|$)`)
		if !literal.MatchString(swift) && !literal.MatchString(rawSwift) {
			t.Errorf("%q is in ui-copy.json but not as a literal in the Mac's source", text)
		}
	}
	if counts["queueRows"] < 40 || counts["systemPage"] < 30 || counts["queueControls"] < 30 || counts["schedulingPage"] < 25 || counts["loginPage"] < 8 || counts["commands"] < 7 || counts["agentsPage"] < 14 || counts["aboutPage"] < 12 || counts["phonePage"] < 36 || counts["permissionsPage"] < 1 || counts["learningPage"] < 45 {
		t.Errorf("too few strings checked: %v", counts)
	}
}
